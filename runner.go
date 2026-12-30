package xxl

import (
	"context"
	"fmt"
	"log"
	"sync"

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
func NewRunner(c configx.XxlJobConfig) *Runner {
	cc := c.ToClientConfig()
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

// Start 在后台启动执行器（注册 + 内嵌 HTTP 服务），不阻塞调用方。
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

// Stop 反注册并向 admin 移除执行器（进程退出时调用），可重复调用。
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
		r.client.ExitApplication()
		_ = r.client.Close()
	})
}

// WrapJob 统一记录执行器日志（admin 日志详情可见）和控制台日志，并把错误回传给 admin。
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
