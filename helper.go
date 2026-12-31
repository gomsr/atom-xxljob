package xxl

import (
	"context"
	"strconv"
	"time"

	"github.com/gomsr/atom-xxljob/handler"
	"github.com/gomsr/atom-xxljob/logger"
)

// handleCode 取值，与 Java XxlJobContext 一致。
const (
	HandleCodeSuccess = handler.HandleCodeSuccess
	HandleCodeFail    = handler.HandleCodeFail
	HandleCodeTimeout = handler.HandleCodeTimeout
)

func jobParamMap(ctx context.Context) map[string]map[string]interface{} {
	if ctx == nil {
		return nil
	}
	m, _ := ctx.Value("jobParam").(map[string]map[string]interface{})
	return m
}

func currentLogParam(ctx context.Context) map[string]interface{} {
	m := jobParamMap(ctx)
	if m == nil {
		return nil
	}
	return m["logParam"]
}

// GetJobId 返回当前任务 jobId，无任务上下文时返回 -1（对齐 Java XxlJobHelper.getJobId）。
func GetJobId(ctx context.Context) int32 {
	if v, ok := currentLogParam(ctx)["jobId"].(int32); ok {
		return v
	}
	return -1
}

// GetLogId 返回当前调度日志 logId，无任务上下文时返回 -1（对齐 Java XxlJobHelper.getLogId）。
func GetLogId(ctx context.Context) int64 {
	if v, ok := currentLogParam(ctx)["logId"].(int64); ok {
		return v
	}
	return -1
}

// GetLogDateTime 返回当前调度时间（毫秒时间戳），无任务上下文时返回 -1。
func GetLogDateTime(ctx context.Context) int64 {
	if v, ok := currentLogParam(ctx)["logDateTime"].(int64); ok {
		return v
	}
	return -1
}

// GetLogFileName 返回当前任务的执行日志文件绝对路径，无任务上下文时返回空串。
func GetLogFileName(ctx context.Context) string {
	logId, logDateTime := GetLogId(ctx), GetLogDateTime(ctx)
	if logId < 0 || logDateTime <= 0 {
		return ""
	}
	return logger.GetLogPath(time.Unix(logDateTime/1000, 0)) + "/" + strconv.FormatInt(logId, 10) + ".log"
}

// GetJobParam 返回任务配置的原始 ExecutorParams 字符串（对齐 Java XxlJobHelper.getJobParam）；
// k=v 形式仍可用 GetParam(ctx, key) 按 key 取。
func GetJobParam(ctx context.Context) string {
	m := jobParamMap(ctx)
	if m == nil {
		return ""
	}
	if v, ok := m["jobContext"]["executorParams"].(string); ok {
		return v
	}
	return ""
}

// GetShardIndex 返回当前分片序号，无分片上下文时返回 -1。
func GetShardIndex(ctx context.Context) int32 {
	m := jobParamMap(ctx)
	if m != nil {
		if v, ok := m["sharding"]["shardingIdx"].(int32); ok {
			return v
		}
	}
	return -1
}

// GetShardTotal 返回当前分片总数，无分片上下文时返回 -1。
func GetShardTotal(ctx context.Context) int32 {
	m := jobParamMap(ctx)
	if m != nil {
		if v, ok := m["sharding"]["shardingTotal"].(int32); ok {
			return v
		}
	}
	return -1
}

// HandleResult 设置本次执行的 handleCode/handleMsg（对齐 Java XxlJobHelper.handleResult）。
// 返回值表示 ctx 是否处于任务执行上下文；设置后可作为 handler 返回值返回的错误来源，
// 例如：xxl.HandleFail(ctx, "余额不足"); return nil。
func HandleResult(ctx context.Context, code int32, msg string) bool {
	return handler.SetHandleResult(ctx, code, msg, true)
}

// HandleSuccess 标记本次执行成功，可选传入自定义 handleMsg。
func HandleSuccess(ctx context.Context, msg ...string) bool {
	if len(msg) > 0 {
		return handler.SetHandleResult(ctx, HandleCodeSuccess, msg[0], true)
	}
	return handler.SetHandleResult(ctx, HandleCodeSuccess, "", false)
}

// HandleFail 标记本次执行失败，可选传入失败原因（对齐 Java XxlJobHelper.handleFail）。
func HandleFail(ctx context.Context, msg ...string) bool {
	if len(msg) > 0 {
		return handler.SetHandleResult(ctx, HandleCodeFail, msg[0], true)
	}
	return handler.SetHandleResult(ctx, HandleCodeFail, "", false)
}

// HandleTimeout 标记本次执行超时（handleCode=502，对齐 Java XxlJobHelper.handleTimeout）。
func HandleTimeout(ctx context.Context, msg ...string) bool {
	if len(msg) > 0 {
		return handler.SetHandleResult(ctx, HandleCodeTimeout, msg[0], true)
	}
	return handler.SetHandleResult(ctx, HandleCodeTimeout, "", false)
}
