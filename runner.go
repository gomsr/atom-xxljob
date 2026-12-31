package xxl

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/gomsr/atom-xxljob/configx"
	"github.com/gomsr/atom-xxljob/handler"
	"github.com/gomsr/atom-xxljob/logger"
)

// Runner 封装 XxlClient 的启动/停止生命周期，便于在 go-zero 服务的 main 中使用。
type Runner struct {
	client   *XxlClient
	stopOnce sync.Once
}

// NewRunner 根据配置创建执行器 Runner，未配置项使用 configx 默认值。
func NewRunner(c configx.ClientConfig) *Runner {
	cc := c.WithDefaults()
	client := NewXxlClient(cc)
	log.Printf("[xxl-job] executor configured, appname=%s port=%d admin=%v", cc.AppName, cc.Port, cc.AdminAddr)
	return &Runner{client: client}
}

// RegisterJob 注册任务 handler。
func (r *Runner) RegisterJob(name string, fn handler.JobHandlerFunc) {
	if r == nil || r.client == nil {
		return
	}
	r.client.RegisterJob(name, fn)
}

// Start 在后台启动执行器（注册 + 内嵌 HTTP 服务），不阻塞调用方；启动失败打印日志。
func (r *Runner) Start() {
	if r == nil || r.client == nil {
		return
	}
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[xxl-job] executor exited unexpectedly: %v", rec)
			}
		}()
		if err := r.client.Run(); err != nil {
			log.Printf("[xxl-job] executor run failed: %v", err)
		}
	}()
}

// elegantShutdownWait 优雅停机时等待运行中任务的最长时间，
// 对齐 Java 3.3.2+ 的 ELEGANT_SHUTDOWN_WAITING_SECONDS。
const elegantShutdownWait = 5 * time.Second

// Stop 反注册并向 admin 移除执行器（进程退出时调用），可重复调用。
// 停机前先等待运行中/排队的任务完成（最多 5s），避免发布时掐断任务产生假失败。
func (r *Runner) Stop() {
	if r == nil || r.client == nil {
		return
	}
	r.stopOnce.Do(func() {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[xxl-job] executor stop error: %v", rec)
			}
		}()
		if !r.client.requestHandler.JobHandler.WaitIdle(elegantShutdownWait) {
			log.Printf("[xxl-job] executor stop: some jobs still running after %s, force stopping", elegantShutdownWait)
		}
		r.client.ExitApplication()
		_ = r.client.Close()
	})
}

// WrapJob 统一记录执行器日志（admin 日志详情可见）和控制台日志，并把错误回传给 admin。
// 业务函数不需要 ctx 时使用；需要感知 executorTimeout / /kill 取消时用 WrapJobCtx。
func WrapJob(name string, fn func() error) handler.JobHandlerFunc {
	return func(ctx context.Context) error {
		log.Printf("[xxl-job] %s start", name)
		logger.Info(ctx, "xxl-job job start: "+name)
		if err := fn(); err != nil {
			log.Printf("[xxl-job] %s failed: %v", name, err)
			logger.Info(ctx, fmt.Sprintf("xxl-job job failed: %s, err=%v", name, err))
			return err
		}
		log.Printf("[xxl-job] %s success", name)
		logger.Info(ctx, "xxl-job job success: "+name)
		return nil
	}
}

// WrapJobCtx 与 WrapJob 相同，但把 ctx 传给业务函数：
// 配置了 executorTimeout 或收到 /kill（COVER_EARLY/停机）时 ctx 会被取消，
// 业务侧监听 ctx.Done()（如 db.QueryContext(ctx, ...)）即可及时退出。
func WrapJobCtx(name string, fn func(ctx context.Context) error) handler.JobHandlerFunc {
	return func(ctx context.Context) error {
		log.Printf("[xxl-job] %s start", name)
		logger.Info(ctx, "xxl-job job start: "+name)
		if err := fn(ctx); err != nil {
			log.Printf("[xxl-job] %s failed: %v", name, err)
			logger.Info(ctx, fmt.Sprintf("xxl-job job failed: %s, err=%v", name, err))
			return err
		}
		log.Printf("[xxl-job] %s success", name)
		logger.Info(ctx, "xxl-job job success: "+name)
		return nil
	}
}
