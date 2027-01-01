package xxl

import (
	"context"
	"errors"
	"sync"

	"github.com/gomsr/atom-xxljob/admin"
	"github.com/gomsr/atom-xxljob/configx"
	executor2 "github.com/gomsr/atom-xxljob/executor"
	"github.com/gomsr/atom-xxljob/handler"
	"github.com/gomsr/atom-xxljob/logger"
)

type XxlClient struct {
	executor         *executor2.Executor
	requestHandler   *handler.RequestProcess
	logRetentionDays int
	mu               sync.Mutex
	closed           bool
	stopLogClean     func()
}

func NewXxlClient(config configx.ClientConfig) *XxlClient {
	config = config.WithDefaults()
	executor := executor2.NewExecutor(
		config.AppName,
		config.Port,
	)
	executor.SetIgnoreDockerDefaultIP(config.IgnoreDockerDefaultIP)

	adminServer := admin.NewAdminServer(
		config.AdminAddr,
		config.Timeout,
		config.BeatTime,
		executor,
	)

	var requestHandler *handler.RequestProcess
	adminServer.AccessToken = map[string]string{
		"XXL-JOB-ACCESS-TOKEN": config.AccessToken,
	}

	requestHandler = handler.NewRequestProcess(adminServer, &handler.HttpRequestHandler{})
	// GLUE 开关：默认 true；config 显式传 false 时拒绝非 BEAN 任务（3.5.0 glueenabled）
	if config.GlueEnabled != nil {
		requestHandler.GlueEnabled = *config.GlueEnabled
	}
	httpServer := executor2.NewHttpServer(requestHandler.RequestProcess)
	executor.SetServer(httpServer)

	return &XxlClient{
		requestHandler:   requestHandler,
		executor:         executor,
		logRetentionDays: *config.LogRetentionDays,
	}
}

func NewXxlClientOps(opts ...configx.Option) *XxlClient {
	return NewXxlClient(configx.NewClientOptions(opts...))
}

func (c *XxlClient) ExitApplication() {
	c.requestHandler.RemoveRegisterExecutor()
}

func GetParam(ctx context.Context, key string) (val string, has bool) {
	jobMap := ctx.Value("jobParam")
	if jobMap != nil {
		inputParam, ok := jobMap.(map[string]map[string]interface{})["inputParam"]
		if ok {
			val, vok := inputParam[key]
			if vok {
				return val.(string), true
			}
		}
	}
	return "", false
}

func GetSharding(ctx context.Context) (shardingIdx, shardingTotal int32) {
	jobMap := ctx.Value("jobParam")
	if jobMap != nil {
		shardingParam, ok := jobMap.(map[string]map[string]interface{})["sharding"]
		if ok {
			idx, vok := shardingParam["shardingIdx"]
			if vok {
				shardingIdx = idx.(int32)
			}
			total, ok := shardingParam["shardingTotal"]
			if ok {
				shardingTotal = total.(int32)
			}
		}
	}
	return shardingIdx, shardingTotal
}

func (c *XxlClient) Run() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("xxl client already closed")
	}
	c.mu.Unlock()

	_ = logger.InitLogPath()
	// 先监听端口，绑定成功后再注册执行器并启动心跳/日志清理（对齐 Java EmbedServer 启动顺序）
	return c.executor.RunWithReady(func() {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return
		}
		c.stopLogClean = logger.StartLogClean(c.logRetentionDays)
		c.mu.Unlock()
		c.requestHandler.RegisterExecutor()
	})
}

func (c *XxlClient) Close() error {
	c.mu.Lock()
	c.closed = true
	stop := c.stopLogClean
	c.stopLogClean = nil
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
	return c.executor.Close()
}

func (c *XxlClient) RegisterJob(jobName string, function handler.JobHandlerFunc) {
	c.requestHandler.RegisterJob(jobName, function)
}
