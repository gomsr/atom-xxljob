package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"strings"

	"github.com/valyala/fasthttp"

	"github.com/gomsr/atom-xxljob/admin"
	"github.com/gomsr/atom-xxljob/constants"
	"github.com/gomsr/atom-xxljob/transport"
)

type RequestProcess struct {
	adminServer *admin.XxlAdminServer

	// GlueEnabled 是否允许执行非 BEAN 的 GLUE 任务（3.5.0 xxl.job.executor.glueenabled），默认 true
	GlueEnabled bool

	JobHandler *JobHandler

	ReqHandler *HttpRequestHandler
}

func NewRequestProcess(adminServer *admin.XxlAdminServer, handler *HttpRequestHandler) *RequestProcess {
	requestHandler := &RequestProcess{
		adminServer: adminServer,
		ReqHandler:  handler,
		GlueEnabled: true,
	}
	jobHandler := &JobHandler{
		QueueMap:           make(map[int32]*JobQueue),
		CallbackFunc:       requestHandler.jobRunCallback,
		CancelCallbackFunc: adminServer.CallbackAdmin,
	}
	requestHandler.JobHandler = jobHandler
	return requestHandler
}

func (r *RequestProcess) RegisterJob(jobName string, function JobHandlerFunc) {
	r.JobHandler.RegisterJob(jobName, function)
}

// RegisterJobWithLifecycle registers a BEAN handler with init/destroy hooks.
func (r *RequestProcess) RegisterJobWithLifecycle(jobName string, function JobHandlerFunc, init, destroy func()) {
	r.JobHandler.RegisterJobWithLifecycle(jobName, function, init, destroy)
}

func (r *RequestProcess) jobRunCallback(logId, logDatetime int64, runErr error) {
	callback := &transport.HandleCallbackParam{
		LogId:       logId,
		LogDateTime: logDatetime,
		Code:        200,
		Msg:         "Success",
	}
	if runErr != nil {
		callback.Code = 500
		callback.Msg = truncateHandleMsg(runErr.Error())
		// JobError 携带业务/超时写入的 handleCode/handleMsg（含 200 自定义文案、502 超时）
		var jobErr *JobError
		if errors.As(runErr, &jobErr) {
			callback.Code = jobErr.Code
			callback.Msg = truncateHandleMsg(jobErr.Msg)
		}
	}
	r.adminServer.CallbackAdmin([]*transport.HandleCallbackParam{callback})
}

func (r *RequestProcess) RequestProcess(ctx *fasthttp.RequestCtx) {
	// 3.5.0 EmbedServer#dispatchRequest: POST-only + double header auth.
	returnt := transport.SuccessResponse()
	if !bytes.Equal(ctx.Method(), []byte(fasthttp.MethodPost)) {
		returnt = transport.FailResponse("invalid request, HttpMethod not support.")
		bytes, _ := json.Marshal(&returnt)
		ctx.Success("application/json", bytes)
		return
	}
	accessToken := string(ctx.Request.Header.Peek("XXL-JOB-ACCESS-TOKEN"))
	appname := string(ctx.Request.Header.Peek("XXL-JOB-APPNAME"))
	if accessToken == "" || appname == "" {
		returnt = transport.FailResponse("invalid request, accessToken or appname is empty.")
		bytes, _ := json.Marshal(&returnt)
		ctx.Success("application/json", bytes)
		return
	}
	if accessToken != r.adminServer.GetToken() || appname != r.adminServer.Appname() {
		returnt = transport.FailResponse("invalid request, accessToken or appname invalid.")
		bytes, _ := json.Marshal(&returnt)
		ctx.Success("application/json", bytes)
		return
	}

	path := string(ctx.Request.URI().Path())
	switch path {
	case "/beat":
	case "/idleBeat":
		jobId, err := r.ReqHandler.IdleBeat(ctx.Request.Body())
		if err != nil {
			returnt = transport.FailResponse(err.Error())
		} else if r.JobHandler.HasRunning(jobId) {
			returnt = transport.FailResponse("job thread is running or has trigger queue.")
		}
	case "/log":
		l, err := r.ReqHandler.Log(ctx.Request.Body())
		if err != nil {
			returnt = transport.FailResponse(err.Error())
		} else {
			returnt.Data = l
		}
	case "/kill":
		jobId, err := r.ReqHandler.Kill(ctx.Request.Body())
		if err != nil {
			returnt = transport.FailResponse(err.Error())
		} else {
			r.JobHandler.cancelJob(jobId, "scheduling center kill job.")
		}
	case "/trigger":
		ta, err := r.ReqHandler.Run(ctx.Request.Body())
		if err != nil {
			log.Printf("PushJob. triggerParams: %+v\n", ta)
			returnt = transport.FailResponse(err.Error())
			break
		}
		// 同步前置校验 + 阻塞策略 + 入队（对齐 Java ExecutorBizImpl#trigger）：
		// 失败直接在 trigger 响应返回 code=500 且不回调，admin 侧记 trigger 失败。
		if msg := r.precheckTrigger(ta); msg != "" {
			returnt = transport.FailResponse(msg)
			break
		}
		if msg := r.JobHandler.CheckBlockStrategy(ta); msg != "" {
			returnt = transport.FailResponse(msg)
			break
		}
		if err := r.JobHandler.PutJobToQueue(ta); err != nil {
			log.Printf("PutJobToQueue err. jobId:%d,err:%v\n", ta.JobId, err)
			returnt = transport.FailResponse(err.Error())
		}
	default:
		returnt = transport.FailResponse("invalid request, uri-mapping(" + path + ") not found.")
	}

	bytes, _ := json.Marshal(&returnt)
	ctx.Success("application/json", bytes)
}

// precheckTrigger 同步校验触发请求，返回失败信息（空串表示通过）：
//   - glueEnabled=false 时拒绝所有非 BEAN 任务（3.5.0 安全开关，文案对齐 Java）；
//   - BEAN 任务的 handler 未注册时直接失败（Java 同步校验，避免"调度成功但执行失败"的错账）。
func (r *RequestProcess) precheckTrigger(t *transport.TriggerParam) string {
	if t == nil {
		return "invalid request, trigger body empty."
	}
	if !validGlueType(t.GlueType) {
		return "glueType[" + t.GlueType + "] is not valid."
	}
	if strings.HasPrefix(t.GlueType, constants.GluePrefix) && !r.GlueEnabled {
		return "fail, current glue type [" + t.GlueType + "] not supported."
	}
	if t.GlueType == "BEAN" && !r.JobHandler.HasJobHandler(t.ExecutorHandler) {
		return "job handler [" + t.ExecutorHandler + "] not found."
	}
	return ""
}

func (r *RequestProcess) RemoveRegisterExecutor() {
	// Kill jobs first so their callbacks are flushed by StopCallback,
	// mirroring Java XxlJobExecutor#destroy.
	r.JobHandler.clearJob()
	r.adminServer.StopCallback()
	r.adminServer.RemoveRegisterExecutor()
}

func (r *RequestProcess) RegisterExecutor() {
	r.adminServer.StartCallback()
	r.adminServer.RegisterExecutor()
	r.adminServer.AutoRegisterJobGroup()
}
