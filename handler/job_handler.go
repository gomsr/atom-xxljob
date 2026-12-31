package handler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gomsr/atom-xxljob/constants"
	"github.com/gomsr/atom-xxljob/logger"
	"github.com/gomsr/atom-xxljob/queue"
	"github.com/gomsr/atom-xxljob/transport"
)

const maxHandleMsgLen = 50000

type JobHandlerFunc func(ctx context.Context) error

// LifecycleHandler is implemented by handlers that need init/destroy hooks
// around each JobThread lifecycle (mirroring Java IJobHandler.init/destroy).
type LifecycleHandler interface {
	Init()
	Destroy()
}

type JobQueue struct {
	JobId           int32
	GlueType        string
	GlueUpdatetime  int64
	ExecutorHandler string
	ExecuteHandler
	Run            int32  // 0 stop, 1 run
	Gen            uint64 // generation bumped on start/cancel so old goroutines cannot clear a new Run
	Queue          *queue.Queue
	Callback       func(int64, int64, error)
	CancelCallback func([]*transport.HandleCallbackParam)
	seenMu         sync.Mutex
	seen           map[int64]struct{}
	currentMu      sync.Mutex
	currentJob     *JobRunParam
	stateMu        sync.Mutex
	stopReason     string
}

// isStale 判断本次 trigger 是否需要重建 JobQueue（对齐 Java ExecutorBizImpl#trigger：
// BEAN handler 变更、GLUE 类型变更或 GLUE 源码更新时 kill 旧线程并新建）。
func (jq *JobQueue) isStale(t *transport.TriggerParam) bool {
	if jq.GlueType != t.GlueType {
		return true
	}
	if strings.HasPrefix(t.GlueType, constants.GluePrefix) {
		return jq.GlueUpdatetime != t.GlueUpdatetime
	}
	return jq.ExecutorHandler != t.ExecutorHandler
}

type JobRunParam struct {
	LogId                 int64
	LogDateTime           int64
	JobName               string
	JobTag                string
	ExecutorParams        string // 原始 ExecutorParams，对应 Java XxlJobHelper.getJobParam()
	InputParam            map[string]interface{}
	ShardIdx              int32
	ShardTotal            int32
	ExecutorTimeout       int32 // 任务超时时间（秒），大于 0 时生效（协作式取消）
	ExecutorBlockStrategy string

	cancelMu          sync.Mutex
	currentCancelFunc context.CancelFunc
	canceled          bool
	callbackDone      int32 // 0 未回调，1 已回调（正常/取消回调二选一）
}

// SetCancelFunc 由 Execute 在创建 context 后登记取消函数；
// 若任务在执行前已被取消，立即触发取消。
func (rp *JobRunParam) SetCancelFunc(fn context.CancelFunc) {
	rp.cancelMu.Lock()
	if rp.canceled {
		rp.cancelMu.Unlock()
		fn()
		return
	}
	rp.currentCancelFunc = fn
	rp.cancelMu.Unlock()
}

// CancelCurrent 取消正在运行（或即将运行）的任务，返回是否登记了取消函数。
func (rp *JobRunParam) CancelCurrent() bool {
	rp.cancelMu.Lock()
	rp.canceled = true
	fn := rp.currentCancelFunc
	rp.cancelMu.Unlock()
	if fn == nil {
		return false
	}
	fn()
	return true
}

// Canceled 任务是否已被取消。
func (rp *JobRunParam) Canceled() bool {
	rp.cancelMu.Lock()
	defer rp.cancelMu.Unlock()
	return rp.canceled
}

func (jq *JobQueue) StartJob() {
	jq.stateMu.Lock()
	if atomic.LoadInt32(&jq.Run) == 1 {
		jq.stateMu.Unlock()
		return
	}
	atomic.StoreInt32(&jq.Run, 1)
	gen := atomic.AddUint64(&jq.Gen, 1)
	jq.stateMu.Unlock()
	jq.asyRunJob(gen)
}

func (jq *JobQueue) isRunningOrHasQueue() bool {
	return atomic.LoadInt32(&jq.Run) > 0 || (jq.Queue != nil && jq.Queue.HasNext())
}

func (jq *JobQueue) isCurrent(gen uint64) bool {
	return atomic.LoadInt32(&jq.Run) == 1 && atomic.LoadUint64(&jq.Gen) == gen
}

// tryExit 在队列为空时决定是否退出 goroutine；与 StartJob/cancel 共同持 stateMu 串行化，
// 队列非空时继续循环，避免 PutJobToQueue 与退出竞态导致任务滞留在队列。
func (jq *JobQueue) tryExit(gen uint64) bool {
	jq.stateMu.Lock()
	defer jq.stateMu.Unlock()
	if atomic.LoadUint64(&jq.Gen) != gen {
		return true
	}
	if jq.Queue.HasNext() {
		return false
	}
	atomic.CompareAndSwapInt32(&jq.Run, 1, 0)
	return true
}

// finishRun 保证 goroutine 异常退出时不会把 Run 留在 1。
func (jq *JobQueue) finishRun(gen uint64) {
	jq.stateMu.Lock()
	if atomic.LoadUint64(&jq.Gen) == gen && atomic.LoadInt32(&jq.Run) == 1 {
		atomic.StoreInt32(&jq.Run, 0)
	}
	jq.stateMu.Unlock()
}

// markCanceled 置停并递进代际，使旧 goroutine 失效；只做状态切换，不触发回调。
func (jq *JobQueue) markCanceled(reason string) {
	jq.stateMu.Lock()
	jq.stopReason = reason
	atomic.StoreInt32(&jq.Run, 0)
	atomic.AddUint64(&jq.Gen, 1)
	jq.stateMu.Unlock()
}

func (jq *JobQueue) stopReasonValue() string {
	jq.stateMu.Lock()
	defer jq.stateMu.Unlock()
	return jq.stopReason
}

// reportKilled 上报被取消但已被 goroutine 取出的任务（与 finishCancel 通过 callbackDone 去重）。
func (jq *JobQueue) reportKilled(rp *JobRunParam) {
	if jq.CancelCallback == nil || !atomic.CompareAndSwapInt32(&rp.callbackDone, 0, 1) {
		return
	}
	jq.CancelCallback([]*transport.HandleCallbackParam{{
		LogId:       rp.LogId,
		LogDateTime: rp.LogDateTime,
		Code:        http.StatusInternalServerError,
		Msg:         truncateHandleMsg(jq.stopReasonValue() + " [job running, killed]"),
	}})
}

func (jq *JobQueue) getCurrentJob() *JobRunParam {
	jq.currentMu.Lock()
	defer jq.currentMu.Unlock()
	return jq.currentJob
}

func (jq *JobQueue) setCurrentJob(rp *JobRunParam) {
	jq.currentMu.Lock()
	defer jq.currentMu.Unlock()
	jq.currentJob = rp
}

func (jq *JobQueue) markSeen(logId int64) error {
	jq.seenMu.Lock()
	defer jq.seenMu.Unlock()
	if jq.seen == nil {
		jq.seen = make(map[int64]struct{})
	}
	if _, dup := jq.seen[logId]; dup {
		return fmt.Errorf("repeat trigger job, logId:%d", logId)
	}
	jq.seen[logId] = struct{}{}
	return nil
}

func (jq *JobQueue) unmarkSeen(logId int64) {
	jq.seenMu.Lock()
	defer jq.seenMu.Unlock()
	delete(jq.seen, logId)
}

func (jq *JobQueue) clearSeen() {
	jq.seenMu.Lock()
	defer jq.seenMu.Unlock()
	jq.seen = make(map[int64]struct{})
}

func (jq *JobQueue) asyRunJob(gen uint64) {
	go func() {
		// 最外层：兜底 recover 并确保 Run 不会卡在 1
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[xxl-job] job queue goroutine panic: %v", rec)
			}
			jq.finishRun(gen)
		}()
		defer func() {
			if lh, ok := jq.ExecuteHandler.(LifecycleHandler); ok {
				safeLifecycle(lh.Destroy, "destroy")
			}
		}()
		if lh, ok := jq.ExecuteHandler.(LifecycleHandler); ok {
			safeLifecycle(lh.Init, "init")
		}
		for {
			if !jq.isCurrent(gen) {
				return
			}
			has, node := jq.Queue.Poll()
			if !has {
				if jq.tryExit(gen) {
					return
				}
				continue
			}
			rp := node.(*JobRunParam)
			jq.unmarkSeen(rp.LogId)
			if !jq.isCurrent(gen) {
				jq.reportKilled(rp)
				return
			}
			jq.setCurrentJob(rp)
			if !jq.isCurrent(gen) || rp.Canceled() {
				jq.reportKilled(rp)
				return
			}
			jq.executeWithTimeout(rp)
		}
	}()
}

// executeWithTimeout 在 executorTimeout 到点时立即上报 502 并取消 ctx；
// 与 Java 不同的是，之后会等待旧任务 goroutine 真正退出再继续消费队列，
// 避免 Go 协作式取消无法强杀时同名任务并发执行造成数据重叠。
func (jq *JobQueue) executeWithTimeout(rp *JobRunParam) {
	if rp.ExecutorTimeout <= 0 {
		runErr := jq.Execute(jq.JobId, jq.GlueType, rp)
		// cancel 可能已上报 kill 回调
		if atomic.CompareAndSwapInt32(&rp.callbackDone, 0, 1) {
			jq.Callback(rp.LogId, rp.LogDateTime, runErr)
		}
		return
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		runErr := jq.Execute(jq.JobId, jq.GlueType, rp)
		if atomic.CompareAndSwapInt32(&rp.callbackDone, 0, 1) {
			jq.Callback(rp.LogId, rp.LogDateTime, runErr)
		}
	}()

	timer := time.NewTimer(time.Duration(rp.ExecutorTimeout) * time.Second)
	defer timer.Stop()
	select {
	case <-done:
		return
	case <-timer.C:
		rp.CancelCurrent()
		if atomic.CompareAndSwapInt32(&rp.callbackDone, 0, 1) {
			logger.Info(jobLogCtx(jq.JobId, rp), "<br>----------- xxl-job job execute timeout")
			jq.Callback(rp.LogId, rp.LogDateTime, &JobError{Code: HandleCodeTimeout, Msg: "job execute timeout "})
		}
		// 已到点上报 502；等待旧 goroutine 退出后再继续消费队列，
		// 避免 Go 无法强杀 goroutine 时下一次调度与旧任务并发执行。
		<-done
	}
}

// jobLogCtx 构造只带日志定位信息的上下文（用于队列侧写执行日志）。
func jobLogCtx(jobId int32, rp *JobRunParam) context.Context {
	logParam := map[string]interface{}{
		"logId":       rp.LogId,
		"logDateTime": rp.LogDateTime,
		"jobId":       jobId,
		"jobName":     rp.JobName,
		"jobFunc":     rp.JobTag,
	}
	jobParam := map[string]map[string]interface{}{"logParam": logParam}
	return context.WithValue(context.Background(), "jobParam", jobParam)
}

// safeLifecycle mirrors Java JobThread's try/catch around handler.init/destroy:
// a broken hook must not crash the executor process.
func safeLifecycle(fn func(), phase string) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[xxl-job] handler %s panic: %v", phase, rec)
		}
	}()
	fn()
}

type JobHandler struct {
	sync.RWMutex

	jobMap       map[string]JobHandlerFunc
	initFuncs    map[string]func()
	destroyFuncs map[string]func()

	QueueMap map[int32]*JobQueue

	CallbackFunc       func(int64, int64, error)
	CancelCallbackFunc func([]*transport.HandleCallbackParam)
}

func (j *JobHandler) BeanJobLength() int {
	j.RLock()
	defer j.RUnlock()
	return len(j.jobMap)
}

func (j *JobHandler) RegisterJob(jobName string, function JobHandlerFunc) {
	j.RegisterJobWithLifecycle(jobName, function, nil, nil)
}

// RegisterJobWithLifecycle registers a BEAN handler with optional init/destroy
// hooks invoked when the job thread starts/stops (mirroring @XxlJob(init/destroy)).
func (j *JobHandler) RegisterJobWithLifecycle(jobName string, function JobHandlerFunc, init, destroy func()) {
	j.Lock()
	defer j.Unlock()
	if j.jobMap == nil {
		j.jobMap = make(map[string]JobHandlerFunc)
		j.initFuncs = make(map[string]func())
		j.destroyFuncs = make(map[string]func())
	} else if _, ok := j.jobMap[jobName]; ok {
		panic("the job had already register, job name can't be repeated:" + jobName)
	}
	j.jobMap[jobName] = function
	j.initFuncs[jobName] = init
	j.destroyFuncs[jobName] = destroy
}

func (j *JobHandler) HasRunning(jobId int32) bool {
	j.RLock()
	qu, has := j.QueueMap[jobId]
	j.RUnlock()
	return has && qu.isRunningOrHasQueue()
}

// HasJobHandler 判断 BEAN 任务 handler 是否已注册（trigger 同步校验用）。
func (j *JobHandler) HasJobHandler(name string) bool {
	j.RLock()
	defer j.RUnlock()
	_, ok := j.jobMap[name]
	return ok
}

// CheckBlockStrategy synchronously applies DISCARD_LATER / COVER_EARLY in the
// /trigger path, mirroring Java ExecutorBizImpl#trigger. Empty string means pass.
func (j *JobHandler) CheckBlockStrategy(trigger *transport.TriggerParam) string {
	j.RLock()
	qu, has := j.QueueMap[trigger.JobId]
	j.RUnlock()
	if !has || !qu.isRunningOrHasQueue() {
		return ""
	}
	switch trigger.ExecutorBlockStrategy {
	case constants.DiscardLater:
		return "block strategy effect：Discard Later"
	case constants.CoverEarly:
		j.cancelJob(trigger.JobId, "block strategy effect：Cover Early")
	}
	return ""
}

// WaitIdle 等待所有任务队列空闲（无运行中且无积压），最多等待 timeout；
// 返回是否在超时前全部空闲。用于优雅停机（对齐 Java 3.3.2+ 停机等待）。
func (j *JobHandler) WaitIdle(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		j.RLock()
		busy := false
		for _, qu := range j.QueueMap {
			if qu.isRunningOrHasQueue() {
				busy = true
				break
			}
		}
		j.RUnlock()
		if !busy {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (j *JobHandler) resolveHandler(trigger *transport.TriggerParam) (ExecuteHandler, error) {
	if trigger.GlueType == "BEAN" {
		j.RLock()
		fun, ok := j.jobMap[trigger.ExecutorHandler]
		initFn := j.initFuncs[trigger.ExecutorHandler]
		destroyFn := j.destroyFuncs[trigger.ExecutorHandler]
		j.RUnlock()
		if !ok {
			return nil, errors.New("bean job handler not found")
		}
		return &BeanHandler{RunFunc: fun, InitFunc: initFn, DestroyFunc: destroyFn}, nil
	}
	return &ScriptHandler{}, nil
}

func (j *JobHandler) PutJobToQueue(trigger *transport.TriggerParam) error {
	for {
		j.RLock()
		cur := j.QueueMap[trigger.JobId]
		j.RUnlock()

		// stale：先在锁外解析出需重建的旧队列，锁内取消并从 map 移除
		if cur != nil && cur.isStale(trigger) {
			j.Lock()
			if current, ok := j.QueueMap[trigger.JobId]; ok && current == cur && current.isStale(trigger) {
				reason := "change jobhandler or glue type, and terminate the old job thread."
				current.markCanceled(reason)
				delete(j.QueueMap, trigger.JobId)
				j.Unlock()
				j.finishCancel(current, trigger.JobId, reason)
				continue
			}
			j.Unlock()
			continue
		}

		var handler ExecuteHandler
		var err error
		if cur != nil {
			handler = cur.ExecuteHandler
		} else if handler, err = j.resolveHandler(trigger); err != nil {
			return err
		}

		// ParseJob 可能涉及脚本文件 I/O，放在全局锁外执行
		rp, err := handler.ParseJob(trigger)
		if err != nil {
			return err
		}

		j.Lock()
		current, ok := j.QueueMap[trigger.JobId]
		if ok && current.isStale(trigger) {
			reason := "change jobhandler or glue type, and terminate the old job thread."
			current.markCanceled(reason)
			delete(j.QueueMap, trigger.JobId)
			j.Unlock()
			j.finishCancel(current, trigger.JobId, reason)
			continue
		}
		if ok {
			if err := current.markSeen(rp.LogId); err != nil {
				j.Unlock()
				return err
			}
			if err := current.Queue.Put(rp); err != nil {
				current.unmarkSeen(rp.LogId)
				j.Unlock()
				return err
			}
			current.StartJob()
			j.Unlock()
			return nil
		}
		if trigger.ExecutorHandler != "" && trigger.GlueType == "BEAN" {
			if _, exists := j.jobMap[trigger.ExecutorHandler]; !exists {
				j.Unlock()
				return errors.New("bean job handler not found")
			}
		}
		jobQueue := &JobQueue{
			GlueType:        trigger.GlueType,
			GlueUpdatetime:  trigger.GlueUpdatetime,
			ExecutorHandler: trigger.ExecutorHandler,
			JobId:           trigger.JobId,
			ExecuteHandler:  handler,
			Queue:           queue.NewQueue(),
			Callback:        j.CallbackFunc,
			CancelCallback:  j.CancelCallbackFunc,
		}
		if err := jobQueue.markSeen(rp.LogId); err != nil {
			j.Unlock()
			return err
		}
		if err := jobQueue.Queue.Put(rp); err != nil {
			j.Unlock()
			return err
		}
		j.QueueMap[trigger.JobId] = jobQueue
		jobQueue.StartJob()
		j.Unlock()
		return nil
	}
}

func (j *JobHandler) cancelJob(jobId int32, reason string) {
	j.Lock()
	qu, has := j.QueueMap[jobId]
	if has {
		qu.markCanceled(reason)
		delete(j.QueueMap, jobId)
	}
	j.Unlock()
	if !has {
		return
	}
	j.finishCancel(qu, jobId, reason)
}

// finishCancel 取消当前任务并上报 kill 回调、清空积压队列；不持有 JobHandler 锁。
func (j *JobHandler) finishCancel(qu *JobQueue, jobId int32, reason string) {
	log.Print("job be canceled, id:", jobId, ", reason:", reason)
	cur := qu.getCurrentJob()
	if cur != nil && atomic.LoadInt32(&cur.callbackDone) == 0 {
		cur.CancelCurrent()
		if atomic.CompareAndSwapInt32(&cur.callbackDone, 0, 1) {
			logger.Info(jobLogCtx(jobId, cur), "job canceled by admin!", reason)
			if qu.CancelCallback != nil {
				qu.CancelCallback([]*transport.HandleCallbackParam{{
					LogId:       cur.LogId,
					LogDateTime: cur.LogDateTime,
					Code:        http.StatusInternalServerError,
					Msg:         truncateHandleMsg(reason + " [job running, killed]"),
				}})
			}
		}
	}

	items := qu.Queue.Drain()
	qu.clearSeen()
	if len(items) == 0 || qu.CancelCallback == nil {
		return
	}
	cbs := make([]*transport.HandleCallbackParam, 0, len(items))
	for _, item := range items {
		rp := item.(*JobRunParam)
		cbs = append(cbs, &transport.HandleCallbackParam{
			LogId:       rp.LogId,
			LogDateTime: rp.LogDateTime,
			Code:        http.StatusInternalServerError,
			Msg:         truncateHandleMsg(reason + " [job not executed, in the job queue, killed.]"),
		})
	}
	qu.CancelCallback(cbs)
}

func truncateHandleMsg(msg string) string {
	runes := []rune(msg)
	if len(runes) > maxHandleMsgLen {
		return string(runes[:maxHandleMsgLen]) + "..."
	}
	return msg
}

func (j *JobHandler) clearJob() {
	type canceledQueue struct {
		id     int32
		qu     *JobQueue
		reason string
	}
	reason := "web container destroy and kill the job."
	var list []canceledQueue

	j.Lock()
	for id, qu := range j.QueueMap {
		qu.markCanceled(reason)
		list = append(list, canceledQueue{id, qu, reason})
		delete(j.QueueMap, id)
	}
	j.jobMap = map[string]JobHandlerFunc{}
	j.initFuncs = map[string]func(){}
	j.destroyFuncs = map[string]func(){}
	j.Unlock()

	for _, c := range list {
		j.finishCancel(c.qu, c.id, c.reason)
	}
}
