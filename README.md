# atom-xxljob

xxl-job 的 Go 执行器 SDK，兼容 **xxl-job 3.5.0** 协议（原 v2.4.x 协议已随 3.5.0 升级不再兼容）。执行器侧基于 fasthttp 内嵌 HTTP 服务，负责向调度中心（admin）注册、心跳续约、接收调度（`/trigger`，`XXL-JOB-ACCESS-TOKEN` + `XXL-JOB-APPNAME` 双 header 校验）、回调执行结果（`/api/callback`，请求体 `{callbackList:[...]}`）。响应信封为 3.5.0 的 `Response{code,msg,data}`（原 `ReturnT{code,msg,content}` 已废弃）。

## 安装

```bash
go get github.com/gomsr/atom-xxljob
```

## 快速开始

推荐使用 `xxl.NewRunner` + `xxl.WrapJob`：

```go
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	xxl "github.com/gomsr/atom-xxljob"
	"github.com/gomsr/atom-xxljob/configx"
	"github.com/gomsr/atom-xxljob/logger"
)

const HandlerHelloWorld = "helloWorldJobHandler" // admin「任务管理」里填的 JobHandler

func main() {
	runner := xxl.NewRunner(configx.ClientConfig{
		AppName:     "demo-app",                                  // 与 admin 执行器 AppName 一致
		Port:        9998,                                        // 内嵌 HTTP 服务端口
		AdminAddr:   []string{"http://127.0.0.1:8080/xxl-job-admin"},
		AccessToken: "default_token",                             // 与 admin 一致，未开启可留空
		Timeout:     5 * time.Second,
		BeatTime:    10 * time.Second,
	})

	// 直接注册 handler，签名固定为 func(ctx context.Context) error；
	// 也可以用 xxl.WrapJob("任务名", func() error) 包装不依赖 ctx 的业务函数
	runner.RegisterJob(HandlerHelloWorld, HelloWorld)

	runner.Start()      // 非阻塞启动：注册 + 心跳 + 监听调度；端口冲突等启动错误会打印日志
	defer runner.Stop() // 进程退出前反注册

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
}

func HelloWorld(ctx context.Context) error {
	logger.Info(ctx, "hello world") // 在 admin「执行日志」中可见
	return nil                      // 返回 error 即本次调度失败
}
```

完整可运行示例见 [test/main.go](test/main.go)。

## 配置项

| 字段 | 说明 | 环境变量 | 默认值 |
|---|---|---|---|
| `admin-addr` | admin 地址列表，需含 `/xxl-job-admin` 上下文路径；多个地址容灾轮询；仅支持在 YAML 中用 `${XXL_JOB_ADMIN_ADDR}` 展开 | `XXL_JOB_ADMIN_ADDR`（YAML 展开） | `http://xxljob-admin-dev:8080/xxl-job-admin` |
| `access-token` | 通信令牌（3.5.0 按分组校验：须与 admin「执行器管理」中该分组配置的 access_token 一致，请求头 `XXL-JOB-ACCESS-TOKEN`） | `XXL_JOB_ACCESS_TOKEN` | 空 |
| `app-name` | 执行器名称，与 admin「执行器管理」的 AppName 一致（3.5.0 同时作为请求头 `XXL-JOB-APPNAME` 参与鉴权） | `XXL_JOB_APP_NAME` | `go-default-executor` |
| `port` | 执行器内嵌 HTTP 服务端口（admin 调度/回调使用） | `XXL_JOB_PORT` | `9998` |
| `timeout` | 调用 admin 接口的超时时间 | `XXL_JOB_TIMEOUT` | `5s` |
| `beat-time` | 向 admin 心跳续约间隔，必须小于 30s（admin 心跳超时 30s） | `XXL_JOB_BEAT_TIME` | `10s` |
| `log-level` | 日志级别 | `XXL_JOB_LOG_LEVEL` | — |
| `glue-enabled` | 是否允许执行非 BEAN 的 GLUE 任务（对应 3.5.0 `xxl.job.executor.glueenabled`）；关闭后 GLUE 任务在 trigger 阶段直接失败，需显式开启 | `XXL_JOB_GLUE_ENABLED` | `false` |
| `log-retention-days` | 执行器本地日志保留天数（对应 3.5.0 `xxl.job.executor.log-retention-days`）；`0` 或留空使用默认值 30，负数表示永不清理，正数按配置天数清理 | `XXL_JOB_LOG_RETENTION_DAYS` | `30` |
| `ignore-docker-default-ip` | 自动探测本机 IP 时是否忽略 docker 网段（`172.*`）；容器同时挂 docker bridge 与 weave/overlay 网卡时可开启，优先上报非 docker 网段地址，全部命中时才兜底返回 172.x | `XXL_JOB_IGNORE_DOCKER_IP` | `false` |

配置归一化由 `ClientConfig.WithDefaults()` 完成，未配置项自动补默认值。`ClientConfig` 的 yaml tag 为 kebab-case，可直接嵌入 go-zero 的 `Config` 结构由 yaml 加载。

除 `admin-addr`（切片类型，不支持 `env=` 标签）外，其余字段均通过 go-zero 的 `env=` 标签读取环境变量：**环境变量非空时按字段类型解析并覆盖配置；未设置或为空时读 YAML 对应字段，YAML 也没写则保持默认值（或 Go 零值），不会报类型错误**。因此这些字段**不要在 YAML 里写 `${ENV}` 占位符**（env 未设时 `conf.UseEnv()` 会把占位符展开为空，bool / int / duration 字段会报 `type mismatch`），直接设置上表里的环境变量即可；`admin-addr` 仍可配合 `conf.UseEnv()` 在 YAML 中使用 `${XXL_JOB_ADMIN_ADDR}`。

## 注册进阶用法

任务 handler 有两种注册方式：

- **直接注册**：`runner.RegisterJob(name, handler)`，handler 签名固定为 `func(ctx context.Context) error`（`handler.JobHandlerFunc`）；需要 init/destroy 钩子时用 `runner.RegisterJobWithLifecycle(name, handler, init, destroy)`（在 job goroutine 起停时各调一次，钩子 panic 不会崩溃进程）；
- **WrapJob 包装**：业务函数不需要 ctx 时，用 `xxl.WrapJob("任务名", func() error) error` 包装普通函数，统一记录执行器日志并把 error 回传 admin；需要响应 `executorTimeout` 或 `/kill` 取消时用 `xxl.WrapJobCtx("任务名", func(ctx context.Context) error)`，业务侧监听 `ctx.Done()`（如 `db.QueryContext(ctx, ...)`）：

```go
runner.RegisterJob("bizJobJobHandler", xxl.WrapJob("示例任务", func() error {
	if err := doBusiness(); err != nil {
		return err // 返回 error 即本次调度失败
	}
	return nil
}))
```

handler 的行为约定：

- 返回 `nil`：本次调度成功，admin 记录执行成功；
- 返回 `error`：本次调度失败，admin 标记失败，配合任务配置的失败重试次数和告警邮件生效；
- 任务超时（任务配置了 `executorTimeout`）：到点取消 `ctx` 并上报 `502`（admin 显示「失败(超时)」），业务需监听 `ctx.Done()` 才会及时退出；
- 任务参数（admin 任务配置里的 ExecutorParams）：`xxl.GetJobParam(ctx)` 取原始字符串（对齐 `XxlJobHelper.getJobParam`），`k=v` 形式仍可用 `xxl.GetParam(ctx, "key")` 按 key 取；
- 执行结果：除返回 `error` 外，也可在 handler 内调用 `xxl.HandleSuccess(ctx, msg)` / `xxl.HandleFail(ctx, msg)` / `xxl.HandleTimeout(ctx, msg)` / `xxl.HandleResult(ctx, code, msg)` 自定义 `handleCode/handleMsg`；`xxl.GetJobId/GetLogId/GetLogDateTime/GetLogFileName` 对齐 `XxlJobHelper` 的上下文方法；
- `logger.Info(ctx, ...)` 写入的日志可在 admin「调度日志 → 执行日志」中查看，日志目录按调度时间划分（跨零点任务仍写入调度当天目录）。

```go
func MyJob(ctx context.Context) error {
	logger.Info(ctx, fmt.Sprintf("jobId=%d logId=%d", xxl.GetJobId(ctx), xxl.GetLogId(ctx)))
	if err := validate(xxl.GetJobParam(ctx)); err != nil {
		xxl.HandleFail(ctx, "业务校验未通过: "+err.Error()) // handleCode=500, 自定义 handleMsg
		return nil
	}
	return nil
}
```

除了 `NewRunner(configx.ClientConfig{...})`，也支持函数式 Options：

```go
client := xxl.NewXxlClientOps(
	configx.WithAppName("demo-app"),
	configx.WithClientPort(9998),
	configx.WithAdminAddress("http://127.0.0.1:8080/xxl-job-admin"),
	configx.WithAccessToken("default_token"),
	configx.WithAdminTimeout(5 * time.Second),
	configx.WithBeatTime(10 * time.Second),
	configx.WithLogRetentionDays(30),
)
defer func() {
	client.ExitApplication()
	_ = client.Close()
}()
client.RegisterJob("helloWorldJobHandler", HelloWorld)
if err := client.Run(); err != nil { // Run 阻塞运行
	log.Println(err)
}
```

任务 handler 签名统一为 `func(ctx context.Context) error`（`handler.JobHandlerFunc`）：

- 返回 `nil`：本次调度成功，admin 记录执行成功；
- 返回 `error`：本次调度失败，admin 标记失败，配合任务配置的失败重试次数和告警邮件生效；
- 任务参数通过 `xxl.GetJobParam(ctx)`（原始字符串）或 `xxl.GetParam(ctx, key)`（`k=v` 形式）读取，`logger.Info(ctx, ...)` 写入的日志可在 admin「调度日志 → 执行日志」中查看。

### 生命周期钩子与分片

`RegisterJobWithLifecycle` 的 init/destroy 在 job goroutine 起停时各调一次；BEAN 任务通过 `xxl.GetSharding(ctx)` 获取分片序号与总数：

```go
runner.RegisterJobWithLifecycle("shardingJobHandler", func(ctx context.Context) error {
	idx, total := xxl.GetSharding(ctx)
	logger.Info(ctx, fmt.Sprintf("shard %d/%d", idx, total))
	return nil
}, func() { /* job 线程启动 */ }, func() { /* job 线程停止 */ })
```

任务取消（`/kill`、COVER_EARLY 或停机）会取消 `ctx` 并上报失败回调，BEAN 任务需监听 `ctx.Done()` 才能及时退出。

## admin 控制台侧配置

1. **执行器管理**：新增执行器，AppName 填配置里的 `app-name`，注册方式选「自动注册」，**access_token 必须与执行器配置的 `access-token` 一致**（3.5.0 按分组校验双 header）；
2. **任务管理**：新建任务，JobHandler 填 `RegisterJob` 注册的名字（约定以 `JobHandler` 结尾，如 `helloWorldJobHandler`），路由策略、Cron、阻塞策略、失败重试次数按需配置；
3. 启动服务后，执行器会在 10s 内出现在「执行器管理」的 OnLine 机器列表里。

## 注意事项

- **网络连通性**：调度链路是 admin → 执行器的 `POST http://<执行器IP>:9998/trigger`（3.5.0，原 `/run` 已改名），所以 admin 必须能直接访问执行器容器/主机的 `port`。Docker 部署时两者要在同一网络，且注意容器重建后 IP 变化、注册表残留旧地址的问题。端口绑定失败时不会注册执行器，`Runner.Start` 会打印 `executor run failed` 日志。
- **注册 IP**：执行器按网卡遍历取第一个非 loopback IPv4 注册，多网卡/多容器网络的部署要确保 admin 路由可达该 IP。
- **心跳**：`beat-time` 必须小于 admin 的 30s 心跳超时，否则执行器会被判下线。
- **优雅退出**：进程退出前务必调用 `Stop()`（或 `ExitApplication()`），否则 admin 上会残留注册信息直到心跳过期；`Stop()` 会先等待运行中/排队任务最多 5s，再取消未完成任务、flush 回调队列并反注册。
- **失败回调落盘**：回调上报失败时写入 `/data/applogs/xxl-job/jobhandler/callbacklogs/`，每 30s 重试；目录权限不足会导致回调丢失。
- **与 Java 3.5.0 的行为差异**：见 [doc/api/README.md](doc/api/README.md)。
