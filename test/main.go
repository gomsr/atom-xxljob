package main

// test/main.go 是 atom-xxljob 的可运行示例，展示核心接入方式：
//
//  1. 用 configx.ClientConfig 组装配置；
//  2. xxl.NewRunner 创建执行器，RegisterJob + xxl.WrapJob 注册任务；
//  3. Start() 非阻塞启动（注册 + 内嵌 HTTP 服务），进程退出前 Stop() 反注册。
//
// 运行前先在 xxl-job admin「执行器管理」新建执行器，AppName 必须与下面的 app-name
// 一致（默认 demo-app），并保证 admin 能访问本机 9998 端口。

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	xxl "github.com/gomsr/atom-xxljob"
	"github.com/gomsr/atom-xxljob/configx"
	"github.com/gomsr/atom-xxljob/logger"
)

// 任务 handler 名称，在 admin「任务管理」新建任务时填入 JobHandler 字段。
const (
	HandlerHelloWorld = "helloWorldJobHandler"
	HandlerBizJob     = "bizJobJobHandler"
)

func main() {
	runner := xxl.NewRunner(configx.ClientConfig{
		// 执行器名称，需与 admin「执行器管理」中的 AppName 一致
		AppName: "demo-app",
		// 执行器内嵌 HTTP 服务端口（admin 调度/回调使用），不要与其他服务端口冲突
		Port: 9998,
		// admin 地址列表（需带 /xxl-job-admin 上下文路径），支持多个做容灾
		AdminAddr: []string{"http://127.0.0.1:8080/xxl-job-admin"},
		// 3.5.0 起按执行器分组校验：必须与 admin 控制台「执行器管理」中该 AppName
		// 分组配置的 AccessToken 一致（存 xxl_job_group.access_token），不再是全局配置。
		// 可用环境变量覆盖：XXL_JOB_TOKEN=xxx go run ./test
		AccessToken: envOr("XXL_JOB_TOKEN", "default_token"),
		// 调用 admin 接口的超时时间
		Timeout: 5 * time.Second,
		// 向 admin 心跳续约间隔，需小于 30s（admin 心跳超时为 30s）
		BeatTime: 10 * time.Second,
	})

	// 注册方式一：直接注册 handler，签名固定为 func(ctx context.Context) error。
	// logger.Info 写入的日志在 admin「调度日志 -> 执行日志」中可见。
	runner.RegisterJob(HandlerHelloWorld, HelloWorld)

	// 注册方式二：业务函数不需要 ctx 时，用 WrapJob 包装普通的 func() error，
	// 统一记录执行器日志并把 error 回传给 admin 作为本次调度结果。
	runner.RegisterJob(HandlerBizJob, xxl.WrapJob("示例：业务函数", BizJob))

	// 非阻塞启动，向 admin 注册并持续心跳续约（首次注册失败不退出，由心跳重试），等待调度
	runner.Start()
	defer runner.Stop()

	// 阻塞等待退出信号，收到后执行 defer 的 Stop()（向 admin 反注册）
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
}

// envOr 返回环境变量值，未设置时用 fallback。
func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// HelloWorld 直接作为 handler 注册：返回非 nil error 即视为本次执行失败
// （admin 会标记失败并触发重试/告警）。
func HelloWorld(ctx context.Context) error {
	for i := 0; i < 3; i++ {
		logger.Info(ctx, fmt.Sprintf("hello world:%d", i))
		time.Sleep(time.Second)
	}
	return nil
}

// BizJob 是不依赖 ctx 的业务函数（func() error），由 WrapJob 包装后注册。
func BizJob() error {
	fmt.Println("biz job executed")
	return nil
}
