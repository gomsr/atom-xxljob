# v0.350.5

- **修正 `ignore-docker-default-ip` 判定范围**（`executor/executor.go`）
  - `isDockerIP` 改为按 `172.*`（`172.0.0.0/8`）判定 docker IP，不再只覆盖 `172.16.0.0/12`
  - 同步更新 `configx` 注释与 `README.md` 配置说明

> v0.350.5 发布于 2027-01-01。

# v0.350.4

- **执行器上报 IP 探测支持跳过 docker 网段**（`executor/executor.go`，`configx/config.go`，`configx/options.go`，`xxl_client.go`）
  - 新增配置 `ignore-docker-default-ip`（默认 `false`，可不设置）与 `WithIgnoreDockerDefaultIP`，透传到 `Executor.SetIgnoreDockerDefaultIP`
  - 开启后 `getIp()` 优先返回非 docker 默认网段（`172.16.0.0/12`，覆盖 172.17.x 及自定义 172.18.x/172.20.x 等）的地址，全部命中时才兜底返回 172.x；关闭时保持原行为（返回遍历到的第一个非回环 IPv4）
  - 适用场景：容器同时挂 docker bridge（172.x）与 weave/overlay（10.x）两张网卡时，避免执行器上报 172.x 导致跨机 admin 无法回连

> v0.350.4 发布于 2027-01-01。

# v0.350.3

运行时可靠性补齐与 Java 3.5.0 行为对齐（协议层不变，与 atom-xxljob-admin 3.5.0 配套）：

- **注册容错与错误可见性**（`admin/xxl_admin.go`）
  - `RegisterExecutor()` 首次注册失败不再 `panic`，只打印 `[xxl-job] initial register executor failed, will retry by heartbeat`，由 `AutoRegisterJobGroup()` 心跳持续重试
  - 抽出 `isSuccessResp()` 统一注册/反注册/回调的响应判定，打印 `addr`/`err`/`resp`，移除 `resMap["code"].(float64)` 裸类型断言
- **回调批量队列与失败落盘重试**（新增 `admin/callback.go`，`constants/constants.go`，`handler/request_process.go`）
  - `StartCallback()`/`StopCallback()`/`CallbackAdmin()`：单消费者、批量 50 条、200ms flush；队列满（1024）时退化为同步发送
  - 回调失败按内容 md5 落盘 `xxl-job-callback-{md5}.log` 到 `callbacklogs/` 目录，每 30s 重试；停机时 drain 队列并 flush 后再退出
  - `/kill`、COVER_EARLY 与停机清理时，给当前运行任务上报 `500` + `<reason> [job running, killed]`，给积压未执行任务上报 `500` + `<reason> [job not executed, in the job queue, killed.]`
  - 停机顺序调整为「先取消任务并上报失败回调 → flush 回调队列 → 反注册」
- **`/trigger` 同步阻塞策略与去重**（`handler/job_handler.go`，`handler/request_process.go`）
  - 新增 `CheckBlockStrategy()`：在 `/trigger` 内同步判断 DISCARD_LATER（直接返回 500）和 COVER_EARLY（取消旧队列后入新队列）
  - `/trigger` 由异步 `go pushJob` 改为同步入队，失败直接在 trigger 响应返回；同一 `logId` 重复触发返回 `500` `repeat trigger job, logId:<id>`
- **队列与并发安全**（`queue/queue.go`，`handler/job_handler.go`）
  - 修复 `Queue.Clear()` 局部赋值导致的空操作；`Poll()` 加锁、`Put()` 容量检查移入锁内；新增 `Drain()` FIFO 取出全部积压项
  - `JobHandler` 用 `RWMutex` 保护 `jobMap`/`QueueMap`；`JobQueue` 增加 `Gen` 代际号防止旧 goroutine 清掉新 `Run`；`CurrentCancelFunc` 与回调上报加互斥/CAS 保护，避免重复回调
- **BEAN 生命周期钩子与分片参数**（`handler/execute_handler.go`，`handler/job_handler.go`，`handler/request_process.go`）
  - 新增 `LifecycleHandler` 接口和 `RegisterJobWithLifecycle(name, handler, init, destroy)`，init/destroy 带 panic 恢复并保证 `StopJob()` 一定执行
  - `BeanHandler.ParseJob` 补齐 `ShardIdx/ShardTotal`（来自 `BroadcastIndex/BroadcastTotal`），使 `xxl.GetSharding(ctx)` 对 BEAN 任务生效
- **日志读取、清理与错误文案**（`logger/logger.go`，`configx/config.go`，`configx/options.go`，`xxl_client.go`，`handler/request_handler.go`，`constants/constants.go`）
  - `ReadLog` 修复末行无换行时丢最后一行；`IsEnd` 固定为 `false`
  - `LogRetentionDays` 改为 `*int`：留空默认 30，显式填 `0`/负数可关闭清理；新增 `WithLogRetentionDays` + `logger.StartLogClean()`，`Run()` 启动、`Close()` 停止每日过期日志目录清理
  - `handleMsg` 超长截断到 50000（按 rune）+ `...`
- **执行结果与上下文对齐**（`helper.go` 新增，`handler/error.go`，`handler/execute_handler.go`，`handler/request_process.go`，`logger/logger.go`，`handler/job_handler.go`）
  - 日志目录改按调度时间 `logDateTime` 划分，跨零点任务仍写入调度当天目录（对齐 Java `XxlJobFileAppender.makeLogFileName`）
  - `executorTimeout` 超时统一上报 `502` + `job execute timeout `（Bean 与脚本均生效）；业务可通过 `xxl.HandleSuccess/HandleFail/HandleTimeout/HandleResult` 设置 `handleCode/handleMsg`
  - 根包新增 `xxl.GetJobParam/GetJobId/GetLogId/GetLogDateTime/GetLogFileName/GetShardIndex/GetShardTotal`，保留原始 `ExecutorParams`（不再只支持 `k=v` 形式）
  - 修复脚本日志文件打开失败时 `f.Close()` 空指针 panic
- **其余小范围对齐**（`handler/job_handler.go`，`handler/execute_handler.go`，`logger/logger.go`，`handler/request_handler.go`，`admin/callback.go`，`admin/xxl_admin.go`）
  - `PutJobToQueue` 在 GLUE 类型变化、`glueUpdatetime` 变化或 BEAN handler 变更时取消旧队列并重建（Java `ExecutorBizImpl#trigger` 语义），修复同 jobId 切换脚本类型仍用旧解释器执行的问题
  - 脚本文件写入加 `O_TRUNC`，新建时清理该 jobId 的旧脚本文件（对齐 `ScriptJobHandler`）
  - `ReadLog` 文件不存在返回 `readLog fail, logFile not exists` + `isEnd=true`；`handleMsg` 截断改为按 rune
  - 日志清理与失败回调重试启动时立即执行一次（对齐 `CyclicThread` 首次立即运行）
  - `XxlAdminServer.Address` 状态读写加锁，修复心跳/回调/反注册并发 data race
- **回调与执行日志格式对齐**（`logger/logger.go`，`admin/callback.go`，`handler/execute_handler.go`）
  - 日志清理（24h）与失败回调重试（30s）改为对齐 interval 时间边界，对齐 Java `CyclicThread(alignTime=true)`
  - 回调成功/失败后向对应 joblog 追加 `<br>----------- xxl-job job callback finish.` / `job callback fail.`（新增 `logger.AppendLog`，对应 Java `appendCallbackResult`）
  - 执行日志补齐 `job execute start/end(finish)`、`Param:`、`Result: handleCode=..., handleMsg=...` 行；超时写 `job execute timeout`，panic 记录完整堆栈（`debug.Stack()`）
  - 脚本任务执行日志目录同样按 `logDateTime` 划分（修正跨零点脚本输出路径）
- **并发与锁加固**（`handler/job_handler.go`，`admin/xxl_admin.go`，`admin/callback.go`，`executor/executor.go`，`xxl_client.go`，`handler/request_process.go`）
  - 修复 `StartJob` 与 goroutine 退出竞态导致的丢唤醒：`tryExit` 与 `StartJob` 共用 `stateMu`，退出前在锁内复检队列；goroutine 增加兜底 recover 与 `Run` 复位
  - 取消流程重构：`markCanceled` 只做 `Run=0`/`Gen++`/记录 reason，`finishCancel` 在锁外取消任务、上报 kill 回调并清空积压队列；`/kill` 与 COVER_EARLY 同时从 `QueueMap` 移除队列（对齐 Java `removeJobThread`）
  - 修复 `Poll` 之后、`setCurrentJob`/`SetCancelFunc` 之前被取消漏上报的窗口：`JobRunParam.canceled` 标记 + `SetCancelFunc` 立即取消 + goroutine 侧 `reportKilled`（`callbackDone` CAS 去重）
  - `PutJobToQueue` 的 `ParseJob`（脚本文件 I/O）与取消回调移出全局锁；`clearJob` 锁内仅做状态切换与收集，回调在锁外发送
  - 心跳 goroutine 可停止：新增 `StopRegistry()`，`RemoveRegisterExecutor` 先停心跳再反注册，修复反注册后仍被心跳重新注册和 goroutine 泄漏；`Registry` 读写加锁
  - 移除 Go 专属 admin 地址健康缓存（`XxlAdminServer.Addresses`/`Address`），改为对齐 Java 依次遍历 admin 地址，成功即返回
  - 回调 worker 启停同步：`StartCallback`/`StopCallback`/`CallbackAdmin` 用 `callbackMu` 串行化，停机后回调退化为同步投递，修复停机窗口内回调进入无人消费 channel 丢失
  - `Executor`/`XxlClient` 增加 `closed` 标记，修复 `Close` 早于 `Run` 时端口监听、日志清理线程仍被启动的窗口
  - 清理无用锁与接口：移除 `RequestProcess` 未使用的 `sync.RWMutex`、移除无调用方的 `JobQueue.StopJob()`，`ScriptHandler` 由 `RWMutex` 改为 `Mutex`，`JobRunParam` 取消函数字段改为非导出（统一走 `SetCancelFunc`/`CancelCurrent`），取消日志同步写入
- **启动顺序、超时与触发校验健壮性**（`executor/executor.go`，`xxl_client.go`，`handler/job_handler.go`，`handler/execute_handler.go`，`handler/request_process.go`，`runner.go`）
  - 先监听端口成功后再注册执行器并启动心跳/日志清理（`Executor.RunWithReady`）；端口占用返回 `error` 不再 panic，绑定失败时不会虚假注册上线
  - `executorTimeout` 由 queue 侧 watchdog 在到点时立即上报 `502` + `job execute timeout `；到点后取消 ctx，并等待旧 goroutine 退出再继续消费队列（避免 Go 无法强杀时同名任务并发执行）
  - `glueType` 校验：非法/空值返回 `glueType[...] is not valid.`，修复 `GLUE_` 前缀截取越界 panic；触发分发按 `glueType == BEAN` 判定（对齐 Java）
  - 新增 `xxl.WrapJobCtx(name, func(ctx context.Context) error)`，业务函数可监听 ctx 响应超时与 `/kill`
  - `Runner.Start()` 保持无返回值；端口冲突等启动错误会打印 `[xxl-job] executor run failed: ...` 日志（不再 panic），且因先监听后注册不会虚假上线
  - `GetParam` 的 `k=v` 解析改用 `strings.Cut` 并 trim：值内 `=` 不再被截断，空 key/value 正确处理（复杂 JSON 等参数仍建议用 `GetJobParam`）
- **文档**（`README.md`，`doc/api/README.md`，`test/main.go`）

## 与 Java 3.5.0 仍未对齐的行为

完整清单见 [doc/api/README.md](doc/api/README.md)，摘要：

- `executorTimeout` 取消是协作式的（到点立即 502 并等待旧 goroutine 退出再消费该队列）；`/kill`、COVER_EARLY、stale 重建不等旧业务退出；`CheckBlockStrategy` 与 `PutJobToQueue` 间存在并发窗口
- `JobQueue` 空闲即销毁、无 90s 保活（未用 lifecycle 钩子时无实际影响）
- GLUE 差异：不支持 `GLUE_GROOVY`、缺 `GLUE_PYTHON2`、PowerShell 用 `powershell` 而非 `pwsh`、脚本未设 `WaitDelay`
- 停机顺序与 Java `destroy()` 不同（Go 先等待再取消/反注册，且不 join 任务 goroutine）
- 缺配置项 `ip`/`address`/`logPath`/`enabled`，`LogLevel` 为死配置；日志写失败静默；`ExitApplication` 与 `Close` 拆分
- HTTP 服务端 3s 读写超时/4MB 请求体/并发 1024（Java 5MB + 空闲 90s + 线程池 200/队列 2000）；`beat-time` 10s vs Java 30s、`timeout` 5s vs 3s
- 回调队列容量硬编码 1024；`GetParam` 仅支持逗号分隔 `k=v`；部分文案/默认值/`handleMsg` 截断按 rune 等展示差异

> v0.350.3 发布于 2026-12-31。

# 协议升级到 3.5.0（v0.350.1 ~ v0.350.2，已发布）

+ **协议升级到 xxl-job 3.5.0（破坏性变更，需与 atom-xxljob-admin 3.5.0 配套使用）**：
  + 执行器服务端端点 `/run` → `/trigger`，并新增 `/beat` 显式分支
  + 双 header 鉴权：`XXL-JOB-ACCESS-TOKEN` + `XXL-JOB-APPNAME`（须与执行器配置的 appname 一致）
  + 响应信封 `ReturnT{code,msg,content}` → `Response{code,msg,data}`（成功 msg="Success"）
  + 回调请求体改为 `{callbackList:[...]}` 包装；`logDateTim` → `logDateTime`（回调/日志/触发全链路统一）
  + `LogData.isEnd` 字段名确认为 `isEnd`
  + `v0.350.2` 修正 admin 地址必须带 `/xxl-job-admin` 上下文路径的示例与 OpenAPI 文档

# v0.0.1
+ 兼容xxl-job 2.4.0
+ 支持glue调用
