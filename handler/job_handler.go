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
	Run        int32  // 0 stop, 1 run
	Gen        uint64 // generation bumped on cancel so old goroutines cannot clear a new Run
	Queue      *queue.Queue
	Callback   func(int64, int64, error)
	seenMu     sync.Mutex
	seen       map[int64]struct{}
	currentMu  sync.Mutex
	currentJob *JobRunParam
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
	CurrentCancelFunc     context.CancelFunc
	ExecutorBlockStrategy string

	cancelMu     sync.Mutex
	callbackDone int32 // 0 未回调，1 已回调（正常/取消回调二选一）
}

// SetCancelFunc 由 Execute 在创建 context 后登记取消函数。
func (rp *JobRunParam) SetCancelFunc(fn context.CancelFunc) {
	rp.cancelMu.Lock()
	rp.CurrentCancelFunc = fn
	rp.cancelMu.Unlock()
}

// CancelCurrent 取消正在运行的任务，返回是否登记了取消函数。
func (rp *JobRunParam) CancelCurrent() bool {
	rp.cancelMu.Lock()
	fn := rp.CurrentCancelFunc
	rp.cancelMu.Unlock()
	if fn == nil {
		return false
	}
	fn()
	return true
}

func (jq *JobQueue) StartJob() {
	if atomic.CompareAndSwapInt32(&jq.Run, 0, 1) {
		gen := atomic.AddUint64(&jq.Gen, 1)
		jq.asyRunJob(gen)
	}
}

func (jq *JobQueue) StopJob() bool {
	return atomic.CompareAndSwapInt32(&jq.Run, 1, 0)
}

func (jq *JobQueue) isRunningOrHasQueue() bool {
	return atomic.LoadInt32(&jq.Run) > 0 || (jq.Queue != nil && jq.Queue.HasNext())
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
		// StopJob must run last, even if Destroy panics.
		defer func() {
			// Only the goroutine of the current generation may clear Run.
			if atomic.LoadUint64(&jq.Gen) == gen {
				jq.StopJob()
			}
		}()
		defer func() {
			if lh, ok := jq.ExecuteHandler.(LifecycleHandler); ok {
				safeLifecycle(lh.Destroy, "destroy")
			}
		}()
		if lh, ok := jq.ExecuteHandler.(LifecycleHandler); ok {
			safeLifecycle(lh.Init, "init")
		}
		for atomic.LoadInt32(&jq.Run) == 1 && atomic.LoadUint64(&jq.Gen) == gen {
			has, node := jq.Queue.Poll()
			if !has {
				return
			}
			rp := node.(*JobRunParam)
			jq.unmarkSeen(rp.LogId)
			jq.setCurrentJob(rp)
			runErr := jq.Execute(jq.JobId, jq.GlueType, rp)
			// cancelJob may have already reported the kill callback.
			if atomic.CompareAndSwapInt32(&rp.callbackDone, 0, 1) {
				jq.Callback(rp.LogId, rp.LogDateTime, runErr)
			}
		}
	}()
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

func (j *JobHandler) PutJobToQueue(trigger *transport.TriggerParam) error {
	j.Lock()
	defer j.Unlock()

	qu, has := j.QueueMap[trigger.JobId]
	if has && qu.isStale(trigger) {
		j.cancelQueue(qu, trigger.JobId, "change jobhandler or glue type, and terminate the old job thread.")
		delete(j.QueueMap, trigger.JobId)
		has = false
	}
	if !has {
		jobQueue := &JobQueue{
			GlueType:        trigger.GlueType,
			GlueUpdatetime:  trigger.GlueUpdatetime,
			ExecutorHandler: trigger.ExecutorHandler,
			JobId:           trigger.JobId,
			Callback:        j.CallbackFunc,
		}
		if trigger.ExecutorHandler != "" {
			fun, ok := j.jobMap[trigger.ExecutorHandler]
			if !ok {
				return errors.New("bean job handler not found")
			}
			jobQueue.ExecuteHandler = &BeanHandler{
				RunFunc:     fun,
				InitFunc:    j.initFuncs[trigger.ExecutorHandler],
				DestroyFunc: j.destroyFuncs[trigger.ExecutorHandler],
			}
		} else {
			jobQueue.ExecuteHandler = &ScriptHandler{}
		}
		runParam, err := jobQueue.ParseJob(trigger)
		if err != nil {
			return err
		}
		if err := jobQueue.markSeen(runParam.LogId); err != nil {
			return err
		}
		jobQueue.Queue = queue.NewQueue()
		if err := jobQueue.Queue.Put(runParam); err != nil {
			return err
		}
		j.QueueMap[trigger.JobId] = jobQueue
		jobQueue.StartJob()
		return nil
	}

	runParam, err := qu.ParseJob(trigger)
	if err != nil {
		return err
	}
	if err := qu.markSeen(runParam.LogId); err != nil {
		return err
	}
	if err := qu.Queue.Put(runParam); err != nil {
		qu.unmarkSeen(runParam.LogId)
		return err
	}
	qu.StartJob()
	return nil
}

func (j *JobHandler) cancelJob(jobId int32, reason string) {
	j.RLock()
	qu, has := j.QueueMap[jobId]
	j.RUnlock()
	if has {
		j.cancelQueue(qu, jobId, reason)
	}
}

// cancelQueue stops qu and reports failed callbacks for both the running job and
// all queued items, mirroring Java JobThread.run / XxlJobExecutor.removeJobThread.
func (j *JobHandler) cancelQueue(qu *JobQueue, jobId int32, reason string) {
	log.Print("job be canceled, id:", jobId, ", reason:", reason)
	if !qu.StopJob() {
		return
	}
	// Invalidate the old goroutine so it cannot clear a newly started Run.
	atomic.AddUint64(&qu.Gen, 1)

	cur := qu.getCurrentJob()
	if cur != nil {
		if cur.CancelCurrent() {
			go func() {
				jobParam := make(map[string]map[string]interface{})
				logParam := make(map[string]interface{})
				logParam["logId"] = cur.LogId
				logParam["logDateTime"] = cur.LogDateTime
				logParam["jobId"] = jobId
				logParam["jobName"] = cur.JobName
				logParam["jobFunc"] = cur.JobTag
				jobParam["logParam"] = logParam
				ctx := context.WithValue(context.Background(), "jobParam", jobParam)
				logger.Info(ctx, "job canceled by admin!", reason)
			}()
		}
		if j.CancelCallbackFunc != nil && atomic.CompareAndSwapInt32(&cur.callbackDone, 0, 1) {
			j.CancelCallbackFunc([]*transport.HandleCallbackParam{{
				LogId:       cur.LogId,
				LogDateTime: cur.LogDateTime,
				Code:        http.StatusInternalServerError,
				Msg:         truncateHandleMsg(reason + " [job running, killed]"),
			}})
		}
	}

	items := qu.Queue.Drain()
	qu.clearSeen()
	if len(items) == 0 || j.CancelCallbackFunc == nil {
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
	j.CancelCallbackFunc(cbs)
}

func truncateHandleMsg(msg string) string {
	runes := []rune(msg)
	if len(runes) > maxHandleMsgLen {
		return string(runes[:maxHandleMsgLen]) + "..."
	}
	return msg
}

func (j *JobHandler) clearJob() {
	j.Lock()
	defer j.Unlock()
	for id, qu := range j.QueueMap {
		j.cancelQueue(qu, id, "web container destroy and kill the job.")
		delete(j.QueueMap, id)
	}
	j.jobMap = map[string]JobHandlerFunc{}
	j.initFuncs = map[string]func(){}
	j.destroyFuncs = map[string]func(){}
}
