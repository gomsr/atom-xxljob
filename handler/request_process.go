package handler

import (
	"bytes"
	"encoding/json"
	"github.com/valyala/fasthttp"
	"log"
	"net/http"
	"sync"

	"github.com/gomsr/atom-xxljob/admin"
	"github.com/gomsr/atom-xxljob/transport"
)

type RequestProcess struct {
	sync.RWMutex

	adminServer *admin.XxlAdminServer

	JobHandler *JobHandler

	ReqHandler *HttpRequestHandler
}

func NewRequestProcess(adminServer *admin.XxlAdminServer, handler *HttpRequestHandler) *RequestProcess {
	requestHandler := &RequestProcess{
		adminServer: adminServer,
		ReqHandler:  handler,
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
		}
		go r.pushJob(ta)
	default:
		returnt = transport.FailResponse("invalid request, uri-mapping(" + path + ") not found.")
	}

	bytes, _ := json.Marshal(&returnt)
	ctx.Success("application/json", bytes)
	return
}

func (r *RequestProcess) RemoveRegisterExecutor() {
	r.JobHandler.clearJob()
	r.adminServer.RemoveRegisterExecutor()
}

func (r *RequestProcess) RegisterExecutor() {
	r.adminServer.RegisterExecutor()
	go r.adminServer.AutoRegisterJobGroup()
}
