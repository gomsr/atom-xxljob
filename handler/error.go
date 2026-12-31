package handler

import (
	"context"
	"sync"
)

const (
	HandleCodeSuccess = 200
	HandleCodeFail    = 500
	HandleCodeTimeout = 502
)

type ExecutorBlockStrategyErr struct {
	msg string
}

func (*ExecutorBlockStrategyErr) Temporary() bool {
	return true
}

func (e *ExecutorBlockStrategyErr) Error() string {
	return e.msg
}

// JobError 携带 handleCode/handleMsg（对齐 Java XxlJobHelper.handleResult）。
// 由 BeanHandler.Execute 根据业务写入的结果或超时状态返回，经 jobRunCallback 上报。
type JobError struct {
	Code int32
	Msg  string
}

func (e *JobError) Error() string {
	return e.Msg
}

type handleResultKeyType struct{}

var handleResultKey = handleResultKeyType{}

type handleResultState struct {
	mu     sync.Mutex
	code   int32
	msg    string
	hasMsg bool
	set    bool
}

func (s *handleResultState) write(code int32, msg string, hasMsg bool) {
	s.mu.Lock()
	s.code = code
	if hasMsg {
		s.msg = msg
		s.hasMsg = true
	}
	s.set = true
	s.mu.Unlock()
}

func (s *handleResultState) read() (code int32, msg string, hasMsg, set bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.code, s.msg, s.hasMsg, s.set
}

// withHandleResult 在 ctx 上挂载结果状态，供业务侧 HandleXxx 写入。
func withHandleResult(ctx context.Context) (context.Context, *handleResultState) {
	state := &handleResultState{}
	return context.WithValue(ctx, handleResultKey, state), state
}

// SetHandleResult 写入本次执行的 handleCode/handleMsg（由根包 xxl.HandleXxx 调用），
// 返回 false 表示 ctx 不在任务执行上下文内。
func SetHandleResult(ctx context.Context, code int32, msg string, hasMsg bool) bool {
	if ctx == nil {
		return false
	}
	state, ok := ctx.Value(handleResultKey).(*handleResultState)
	if !ok || state == nil {
		return false
	}
	state.write(code, msg, hasMsg)
	return true
}
