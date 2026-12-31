package admin

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/gomsr/atom-xxljob/constants"
	"github.com/gomsr/atom-xxljob/logger"
	"github.com/gomsr/atom-xxljob/transport"
)

const (
	callbackBatchSize     = 50
	callbackFlushInterval = 200 * time.Millisecond
	callbackRetryInterval = 30 * time.Second
)

var callbackLogPath = constants.CallbackLogPath

// StartCallback starts the batched callback worker and the failed-callback retry
// worker, mirroring Java TriggerCallbackThreadHelper.
func (s *XxlAdminServer) StartCallback() {
	s.callbackOnce.Do(func() {
		s.callbackMu.Lock()
		if s.callbackStopped {
			s.callbackMu.Unlock()
			return
		}
		s.callbackCh = make(chan *transport.HandleCallbackParam, 1024)
		s.callbackStop = make(chan struct{})
		s.callbackWg.Add(2)
		s.callbackMu.Unlock()
		go s.callbackWorker()
		go s.retryCallbackWorker()
	})
}

// StopCallback drains queued callbacks and stops the retry worker.
func (s *XxlAdminServer) StopCallback() {
	s.callbackMu.Lock()
	if !s.callbackStopped {
		s.callbackStopped = true
		if s.callbackStop != nil {
			close(s.callbackStop)
		}
	}
	s.callbackMu.Unlock()
	s.callbackWg.Wait()
}

// CallbackAdmin enqueues one or more callback results for batched delivery.
func (s *XxlAdminServer) CallbackAdmin(callbackParam []*transport.HandleCallbackParam) {
	if len(callbackParam) == 0 {
		return
	}
	s.callbackMu.RLock()
	if s.callbackCh == nil || s.callbackStopped {
		s.callbackMu.RUnlock()
		s.doCallback(callbackParam)
		return
	}
	// Queue full: send synchronously, mirroring Java MessageQueue.produce failure.
	var overflow []*transport.HandleCallbackParam
	for _, cb := range callbackParam {
		select {
		case s.callbackCh <- cb:
		default:
			overflow = append(overflow, cb)
		}
	}
	s.callbackMu.RUnlock()
	if len(overflow) > 0 {
		s.doCallback(overflow)
	}
}

func (s *XxlAdminServer) callbackWorker() {
	defer s.callbackWg.Done()
	ticker := time.NewTicker(callbackFlushInterval)
	defer ticker.Stop()
	batch := make([]*transport.HandleCallbackParam, 0, callbackBatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		s.doCallback(batch)
		batch = batch[:0]
	}
	for {
		select {
		case cb := <-s.callbackCh:
			batch = append(batch, cb)
			if len(batch) >= callbackBatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-s.callbackStop:
			for {
				select {
				case cb := <-s.callbackCh:
					batch = append(batch, cb)
					if len(batch) >= callbackBatchSize {
						flush()
					}
				default:
					flush()
					return
				}
			}
		}
	}
}

func (s *XxlAdminServer) retryCallbackWorker() {
	defer s.callbackWg.Done()
	for {
		// CyclicThread 启动即执行一次，之后对齐 interval 时间边界
		s.retryFailCallbackFiles()
		timer := time.NewTimer(untilIntervalBoundary(callbackRetryInterval))
		select {
		case <-timer.C:
		case <-s.callbackStop:
			timer.Stop()
			return
		}
	}
}

func untilIntervalBoundary(interval time.Duration) time.Duration {
	ms := interval.Milliseconds()
	if ms <= 0 {
		return interval
	}
	return time.Duration(ms-time.Now().UnixMilli()%ms) * time.Millisecond
}

func (s *XxlAdminServer) doCallback(list []*transport.HandleCallbackParam) {
	if s.requestAdminApi(s.apiCallback, list) {
		appendCallbackResult(list, "<br>----------- xxl-job job callback finish.")
		return
	}
	appendCallbackResult(list, "<br>----------- xxl-job job callback fail.")
	writeCallbackLog(list)
}

// appendCallbackResult 将回调结果补写进对应 joblog（对齐 Java appendCallbackResult）。
func appendCallbackResult(list []*transport.HandleCallbackParam, content string) {
	for _, cb := range list {
		logger.AppendLog(cb.LogDateTime, cb.LogId, content)
	}
}

func writeCallbackLog(list []*transport.HandleCallbackParam) {
	if len(list) == 0 {
		return
	}
	data, err := json.Marshal(list)
	if err != nil {
		log.Printf("[xxl-job] marshal fail callbacks failed: %v", err)
		return
	}
	sum := md5.Sum(data)
	name := "xxl-job-callback-" + hex.EncodeToString(sum[:]) + ".log"
	if err := os.MkdirAll(callbackLogPath, 0755); err != nil {
		log.Printf("[xxl-job] create callback log dir failed: %v", err)
		return
	}
	if err := os.WriteFile(filepath.Join(callbackLogPath, name), data, 0644); err != nil {
		log.Printf("[xxl-job] write fail callback file failed: %v", err)
	}
}

func (s *XxlAdminServer) retryFailCallbackFiles() {
	files, err := os.ReadDir(callbackLogPath)
	if err != nil {
		return
	}
	for _, f := range files {
		if f.IsDir() {
			continue
		}
		p := filepath.Join(callbackLogPath, f.Name())
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var list []*transport.HandleCallbackParam
		if err := json.Unmarshal(data, &list); err != nil {
			log.Printf("[xxl-job] parse fail callback file %s failed: %v", p, err)
			continue
		}
		_ = os.Remove(p)
		s.doCallback(list)
	}
}
