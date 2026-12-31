package handler

import (
	"bytes"
	"encoding/json"
	"github.com/valyala/fasthttp"
	"log"
	"net/http"
	"strings"
	"sync"

	"github.com/gomsr/atom-xxljob/admin"
	"github.com/gomsr/atom-xxljob/constants"
	"github.com/gomsr/atom-xxljob/transport"
)

type RequestProcess struct {
	sync.RWMutex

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
		QueueMap:     make(map[int32]*JobQueue),
		CallbackFunc: requestHandler.jobRunCallback,
	}
	requestHandler.JobHandler = jobHandler
	return requestHandler
}

func (r *RequestProcess) RegisterJob(jobName string, function JobHandlerFunc) {
	r.JobHandler.RegisterJob(jobName, function)
}

func (r *RequestProcess) pushJob(trigger *transport.TriggerParam) {
	err := r.JobHandler.PutJobToQueue(trigger)
	if err != nil {
		log.Printf("PutJobToQueue err. jobId:%d,err:%v\n", trigger.JobId, err)

		callback := &transport.HandleCallbackParam{
			LogId:       trigger.LogId,
			LogDateTime: trigger.LogDateTime,
			Code:        http.StatusInternalServerError,
			Msg:         err.Error(),
		}
		if ne, ok := err.(interface{ Temporary() bool }); ok && ne.Temporary() {
			callback.Code = http.StatusOK
		}

		r.adminServer.CallbackAdmin([]*transport.HandleCallbackParam{callback})
	}
}

func (r *RequestProcess) jobRunCallback(logId, logDatetime int64, runErr error) {
	callback := &transport.HandleCallbackParam{
		LogId:       logId,
		LogDateTime: logDatetime,
		Code:        http.StatusOK,
		Msg:         "Success",
	}
	if runErr != nil {
		if ne, ok := runErr.(interface{ Temporary() bool }); !ok || !ne.Temporary() {
			callback.Code = http.StatusInternalServerError
			callback.Msg = runErr.Error()
		} else {
			callback.Msg = runErr.Error()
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
		} else {
			if r.JobHandler.HasRunning(jobId) {
				returnt = transport.FailResponse("job thread is running or has trigger queue.")
			}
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
			r.JobHandler.cancelJob(jobId)
		}
	case "/trigger":
		ta, err := r.ReqHandler.Run(ctx.Request.Body())
		if err != nil {
			log.Printf("PushJob. triggerParams: %+v\n", ta)
			returnt = transport.FailResponse(err.Error())
			break
		}
		// 同步前置校验（对齐 Java ExecutorBizImpl#trigger）：失败直接在 trigger 响应返回
		// code=500 且不回调，admin 侧记 trigger 失败，可立即重试/故障转移。
		if msg := r.precheckTrigger(ta); msg != "" {
			returnt = transport.FailResponse(msg)
			break
		}
		go r.pushJob(ta)
	default:
		returnt = transport.FailResponse("invalid request, uri-mapping(" + path + ") not found.")
	}

	bytes, _ := json.Marshal(&returnt)
	ctx.Success("application/json", bytes)
	return
}

// precheckTrigger 同步校验触发请求，返回失败信息（空串表示通过）：
//   - glueEnabled=false 时拒绝所有非 BEAN 任务（3.5.0 安全开关，文案对齐 Java）；
//   - BEAN 任务的 handler 未注册时直接失败（Java 同步校验，避免"调度成功但执行失败"的错账）。
//
// 校验失败时与 Java 一致：仅在 trigger 响应返回 code=500，不发送回调。
func (r *RequestProcess) precheckTrigger(t *transport.TriggerParam) string {
	if t == nil {
		return "invalid request, trigger body empty."
	}
	if strings.HasPrefix(t.GlueType, constants.GluePrefix) && !r.GlueEnabled {
		return "fail, current glue type [" + t.GlueType + "] not supported."
	}
	if t.ExecutorHandler != "" && !r.JobHandler.HasJobHandler(t.ExecutorHandler) {
		return "job handler [" + t.ExecutorHandler + "] not found."
	}
	return ""
}

func (r *RequestProcess) RemoveRegisterExecutor() {
	r.JobHandler.clearJob()
	r.adminServer.RemoveRegisterExecutor()
}

func (r *RequestProcess) RegisterExecutor() {
	r.adminServer.RegisterExecutor()
	go r.adminServer.AutoRegisterJobGroup()
}
