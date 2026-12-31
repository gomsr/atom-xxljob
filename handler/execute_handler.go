package handler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gomsr/atom-xxljob/constants"
	"github.com/gomsr/atom-xxljob/logger"
	"github.com/gomsr/atom-xxljob/transport"
)

var scriptMap = map[string]string{
	"GLUE_SHELL":      ".sh",
	"GLUE_PYTHON":     ".py",
	"GLUE_PHP":        ".php",
	"GLUE_NODEJS":     ".js",
	"GLUE_POWERSHELL": ".ps1",
}

var scriptCmd = map[string]string{
	"GLUE_SHELL":      "bash",
	"GLUE_PYTHON":     "python3",
	"GLUE_PHP":        "php",
	"GLUE_NODEJS":     "node",
	"GLUE_POWERSHELL": "powershell",
}

// validGlueType 校验 glueType 是否合法：BEAN / 已支持的脚本类型，
// 以及 Go 暂不支持但需要返回明确提示的 GLUE_GROOVY、GLUE_PYTHON2。
func validGlueType(glueType string) bool {
	if glueType == "BEAN" || glueType == "GLUE_GROOVY" || glueType == "GLUE_PYTHON2" {
		return true
	}
	_, ok := scriptMap[glueType]
	return ok
}

func unsupportedGlueMsg(glueType string) string {
	desc := glueType
	if strings.HasPrefix(glueType, constants.GluePrefix) && len(glueType) > constants.GluePrefixLen {
		desc = strings.ToLower(glueType[constants.GluePrefixLen:])
	}
	return "暂不支持" + desc + "脚本"
}

type ExecuteHandler interface {
	ParseJob(trigger *transport.TriggerParam) (runParam *JobRunParam, err error)
	Execute(jobId int32, glueType string, runParam *JobRunParam) error
}

type ScriptHandler struct {
	sync.Mutex
}

// ParseJob 根据trigger参数获取JobRun参数
func (s *ScriptHandler) ParseJob(trigger *transport.TriggerParam) (jobParam *JobRunParam, err error) {
	suffix, ok := scriptMap[trigger.GlueType]
	if !ok {
		logParam := make(map[string]interface{})
		logParam["logId"] = trigger.LogId
		logParam["logDateTime"] = trigger.LogDateTime
		logParam["jobId"] = trigger.JobId

		jobParamMap := make(map[string]map[string]interface{})
		jobParamMap["logParam"] = logParam
		ctx := context.WithValue(context.Background(), "jobParam", jobParamMap)

		msg := unsupportedGlueMsg(trigger.GlueType)
		logger.Info(ctx, "job parse error:", msg)
		return jobParam, errors.New(msg)
	}

	path := fmt.Sprintf("%s%d_%d%s", constants.GlueSourcePath, trigger.JobId, trigger.GlueUpdatetime, suffix)
	_, err = os.Stat(path)
	if err != nil && os.IsNotExist(err) {
		log.Printf("script file not exist,need create. jobId:%d,content:%s\n", trigger.JobId, trigger.GlueSource)
		s.Lock()
		defer s.Unlock()
		s.cleanOldScriptFiles(trigger.JobId, filepath.Base(path))
		file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0750)
		if err != nil && os.IsNotExist(err) {
			err = os.MkdirAll(constants.GlueSourcePath, os.ModePerm)
			if err == nil {
				file, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0750)
				if err != nil {
					return jobParam, err
				}
			}
		}

		if file != nil {
			defer file.Close()
			res, err := file.Write([]byte(trigger.GlueSource))
			if err != nil {
				return jobParam, err
			}
			if res <= 0 {
				return jobParam, errors.New("write script file failed")
			}
		}
	}

	inputParam := make(map[string]interface{})
	if trigger.ExecutorParams != "" {
		inputParam["param"] = trigger.ExecutorParams
	}

	jobParam = &JobRunParam{
		LogId:                 trigger.LogId,
		LogDateTime:           trigger.LogDateTime,
		JobName:               trigger.ExecutorHandler,
		JobTag:                path,
		ExecutorParams:        trigger.ExecutorParams,
		InputParam:            inputParam,
		ExecutorTimeout:       trigger.ExecutorTimeout,
		ExecutorBlockStrategy: trigger.ExecutorBlockStrategy,
	}
	if trigger.BroadcastTotal > 0 {
		jobParam.ShardIdx = trigger.BroadcastIndex
		jobParam.ShardTotal = trigger.BroadcastTotal
	}
	return jobParam, nil
}

// cleanOldScriptFiles 删除该 jobId 的旧脚本文件（保留当前版本），
// 对齐 Java ScriptJobHandler 构造时清理旧脚本文件的行为。
func (s *ScriptHandler) cleanOldScriptFiles(jobId int32, keep string) {
	entries, err := os.ReadDir(constants.GlueSourcePath)
	if err != nil {
		return
	}
	prefix := strconv.Itoa(int(jobId)) + "_"
	for _, e := range entries {
		if e.IsDir() || e.Name() == keep || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		_ = os.Remove(filepath.Join(constants.GlueSourcePath, e.Name()))
	}
}

func (s *ScriptHandler) Execute(jobId int32, glueType string, runParam *JobRunParam) (err error) {
	logParam := make(map[string]interface{})
	logParam["logId"] = runParam.LogId
	logParam["logDateTime"] = runParam.LogDateTime
	logParam["jobId"] = jobId
	logParam["jobName"] = runParam.JobName
	logParam["jobFunc"] = runParam.JobTag

	shardParam := make(map[string]interface{})
	shardParam["shardingIdx"] = runParam.ShardIdx
	shardParam["shardingTotal"] = runParam.ShardTotal

	jobParam := make(map[string]map[string]interface{})
	jobParam["logParam"] = logParam
	jobParam["inputParam"] = runParam.InputParam
	jobParam["sharding"] = shardParam
	jobParam["jobContext"] = map[string]interface{}{"executorParams": runParam.ExecutorParams}
	ctx := context.WithValue(context.Background(), "jobParam", jobParam)
	logJobStart(ctx, runParam.ExecutorParams)
	defer func() { logJobEnd(ctx, err) }()

	basePath := logger.GetLogPath(time.Now())
	if runParam.LogDateTime > 0 {
		basePath = logger.GetLogPath(time.Unix(runParam.LogDateTime/1000, 0))
	}
	if _, err := os.Stat(basePath); os.IsNotExist(err) {
		s.Lock()
		os.MkdirAll(basePath, os.ModePerm)
		s.Unlock()
	}
	logPath := basePath + fmt.Sprintf("/%d", runParam.LogId) + ".log"
	args := make([]string, 0)
	//args = append(args, "-c")
	// 放入脚本位置参数
	args = append(args, runParam.JobTag)
	// 执行参数
	var parameters string
	if len(runParam.InputParam) > 0 {
		ps, ok := runParam.InputParam["param"]
		if ok {
			parameters = ps.(string)
		}
	}
	args = append(args, parameters)
	args = append(args, strconv.Itoa(int(runParam.ShardIdx)))
	args = append(args, strconv.Itoa(int(runParam.ShardTotal)))

	cancelCtx, canFun := context.WithCancel(context.Background())
	defer canFun()
	// 任务超时（协作式）：脚本进程由 CommandContext 直接 kill，对齐 Java executorTimeout
	if runParam.ExecutorTimeout > 0 {
		var cancelTimeout context.CancelFunc
		cancelCtx, cancelTimeout = context.WithTimeout(cancelCtx, time.Duration(runParam.ExecutorTimeout)*time.Second)
		defer cancelTimeout()
	}
	runParam.SetCancelFunc(canFun)
	cmd := exec.CommandContext(cancelCtx, scriptCmd[glueType], args...)
	logger.Info(ctx, fmt.Sprintf("Script Execute. jobId:%d,logPath:%s,cmd:%s", jobId, logPath, strings.Join(args, " ")))
	// 文件需要append属性
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_SYNC|os.O_APPEND, 0755)
	if err != nil {
		logger.Info(ctx, "open script log file err:", err)
		return err
	}
	defer f.Close()
	cmd.Stdout = f
	cmd.Stderr = f
	if err := cmd.Run(); err != nil {
		// 超时回调 502，对齐 Java JobThread 超时分支
		if errors.Is(cancelCtx.Err(), context.DeadlineExceeded) {
			logger.Info(ctx, "<br>----------- xxl-job job execute timeout")
			return &JobError{Code: HandleCodeTimeout, Msg: "job execute timeout "}
		}
		logger.Info(ctx, "run script job err:", err)
		return err
	}
	return nil
}

type BeanHandler struct {
	RunFunc     JobHandlerFunc
	InitFunc    func()
	DestroyFunc func()
}

func (b *BeanHandler) Init() {
	if b.InitFunc != nil {
		b.InitFunc()
	}
}

func (b *BeanHandler) Destroy() {
	if b.DestroyFunc != nil {
		b.DestroyFunc()
	}
}

func (b *BeanHandler) ParseJob(trigger *transport.TriggerParam) (jobParam *JobRunParam, err error) {
	if b.RunFunc == nil {
		return jobParam, errors.New("job run function not found")
	}

	inputParam := make(map[string]interface{})
	if trigger.ExecutorParams != "" {
		for _, param := range strings.Split(trigger.ExecutorParams, ",") {
			param = strings.TrimSpace(param)
			if param == "" {
				continue
			}
			key, val, ok := strings.Cut(param, "=")
			if !ok {
				continue
			}
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			inputParam[key] = strings.TrimSpace(val)
		}
	}

	funName := getFunctionName(b.RunFunc)
	jobParam = &JobRunParam{
		LogId:                 trigger.LogId,
		LogDateTime:           trigger.LogDateTime,
		JobName:               trigger.ExecutorHandler,
		JobTag:                funName,
		ExecutorParams:        trigger.ExecutorParams,
		InputParam:            inputParam,
		ExecutorTimeout:       trigger.ExecutorTimeout,
		ExecutorBlockStrategy: trigger.ExecutorBlockStrategy,
	}
	if trigger.BroadcastTotal > 0 {
		jobParam.ShardIdx = trigger.BroadcastIndex
		jobParam.ShardTotal = trigger.BroadcastTotal
	}
	return jobParam, err
}

func (b *BeanHandler) Execute(jobId int32, _ string, runParam *JobRunParam) (err error) {
	logParam := make(map[string]interface{})
	logParam["logId"] = runParam.LogId
	logParam["logDateTime"] = runParam.LogDateTime
	logParam["jobId"] = jobId
	logParam["jobName"] = runParam.JobName
	logParam["jobFunc"] = runParam.JobTag

	shardParam := make(map[string]interface{})
	shardParam["shardingIdx"] = runParam.ShardIdx
	shardParam["shardingTotal"] = runParam.ShardTotal

	jobParam := make(map[string]map[string]interface{})
	jobParam["logParam"] = logParam
	jobParam["inputParam"] = runParam.InputParam
	jobParam["sharding"] = shardParam
	jobParam["jobContext"] = map[string]interface{}{"executorParams": runParam.ExecutorParams}

	valueCtx, canFun := context.WithCancel(context.Background())
	defer canFun()
	valueCtx, resultState := withHandleResult(valueCtx)
	// 任务超时（协作式取消）：到点触发 cancel，业务函数需监听 ctx 才会退出；
	// Go 无法强制杀 goroutine，不感知 ctx 的阻塞任务仍需 /kill 或人工干预。
	runCtx := valueCtx
	if runParam.ExecutorTimeout > 0 {
		var cancelTimeout context.CancelFunc
		runCtx, cancelTimeout = context.WithTimeout(runCtx, time.Duration(runParam.ExecutorTimeout)*time.Second)
		defer cancelTimeout()
	}

	runParam.SetCancelFunc(canFun)
	ctx := context.WithValue(runCtx, "jobParam", jobParam)
	logJobStart(ctx, runParam.ExecutorParams)
	defer func() { logJobEnd(ctx, err) }()
	// add recover
	defer func() {
		r := recover()
		if r != nil {
			err = fmt.Errorf("panic:%v\n%s", r, string(debug.Stack()))
			logger.Info(ctx, "job run failed! msg:", err.Error())
		}
	}()

	err = b.RunFunc(ctx)
	// 超时优先，对齐 Java JobThread 的 FutureTask 超时分支（502）
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		logger.Info(ctx, "<br>----------- xxl-job job execute timeout")
		return &JobError{Code: HandleCodeTimeout, Msg: "job execute timeout "}
	}
	if err != nil {
		logger.Info(ctx, "job run failed! msg:", err.Error())
		return
	}
	if code, msg, hasMsg, set := resultState.read(); set {
		if code <= 0 {
			return errors.New("job handle result lost.")
		}
		if !hasMsg && code == HandleCodeSuccess {
			msg = "Success"
		}
		return &JobError{Code: code, Msg: msg}
	}

	return
}

func getFunctionName(i interface{}) string {
	return runtime.FuncForPC(reflect.ValueOf(i).Pointer()).Name()
}

// logJobStart / logJobEnd 对齐 Java JobThread 的执行日志包裹行与结果汇总行。
func logJobStart(ctx context.Context, params string) {
	logger.Info(ctx, "<br>----------- xxl-job job execute start -----------<br>----------- Param:"+params)
}

func logJobEnd(ctx context.Context, err error) {
	code, msg := int32(HandleCodeSuccess), "Success"
	var jobErr *JobError
	if errors.As(err, &jobErr) {
		code, msg = jobErr.Code, jobErr.Msg
	} else if err != nil {
		code, msg = HandleCodeFail, err.Error()
	}
	logger.Info(ctx, fmt.Sprintf("<br>----------- xxl-job job execute end(finish) -----------<br>----------- Result: handleCode=%d, handleMsg = %s", code, msg))
}
