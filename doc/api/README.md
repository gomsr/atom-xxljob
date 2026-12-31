# executor ↔ admin 交互 API 文档

本目录存放 xxl-job **3.5.0** 调度协议的 swagger（OpenAPI 3.0.3）定义，是 `atom-xxljob`（Go 执行器库）与 Java admin / Go admin（atom-xxljob-admin）之间通讯的契约文档。协议改动时请先更新这里的定义，再对齐两端的实现。

**文档范围**：只覆盖 executor 参与的 8 个接口（executor 服务端 5 个 + executor 作为客户端调 admin 的 3 个）。admin `/api/{uri}` 下另有 6 个任务管理 OpenAPI（addJob/updateJob/removeJob/startJob/stopJob/triggerJob，供外部系统调用），executor 不参与，不在本文档范围内（见 atom-xxljob-admin 的 `doc/PROTOCOL.md`）。

## 文件清单

| 文件 | 方向 | 角色 | 接口 |
|---|---|---|---|
| `executor-openapi.json` | admin → executor | executor 是**服务端**（内嵌 HTTP，默认 9998） | `/beat` `/idleBeat` `/trigger` `/kill` `/log` |
| `admin-openapi.json` | executor → admin | executor 是**客户端** | `/api/registry` `/api/registryRemove` `/api/callback` |

对应的实现代码：

- **Go 执行器**（本仓库）：`handler/request_process.go`（服务端 5 个接口）、`admin/admin_api.go` + `admin/xxl_admin.go`（客户端 3 个接口）、`transport/struct.go`（DTO）；
- **Java admin**：`xxl-job-admin/.../business/scheduler/openapi/OpenApiController.java`（接收注册/回调）、`xxl-job-core/.../server/EmbedServer.java`（下发调度）；
- **Go admin**：atom-xxljob-admin 的 `internal/core/executor/executor_biz_client.go`（调 executor）、`internal/logic/joblog`（接收 callback）。

## 协议公共约定（两个方向都一样）

1. **仅支持 POST**，Content-Type `application/json;charset=UTF-8`；
2. **双 header 鉴权**（3.5.0 新增 appname）：
   - `XXL-JOB-ACCESS-TOKEN`：调度令牌，两侧必须一致；
   - `XXL-JOB-APPNAME`：执行器 AppName。admin 按它找到 `xxl_job_group` 并校验该分组的 `access_token`（token 已按执行器维度隔离，不再是全局唯一）；executor 校验与本机配置一致；
   - 任一 header 缺失 → `code=500, msg="invalid request, accessToken or appname is empty."`；不匹配 → `"invalid request, accessToken or appname invalid."`；
3. **统一响应体** `Response{code, msg, data}`（`com.xxl.tool.response.Response`）：`code=200` 成功、`500` 失败；Gson/Java 侧省略 null 字段，Go 侧用 `omitempty` 对齐；
4. 非法路径返回 `code=500, msg="invalid request, uri-mapping(<path>) not found."`；
5. **admin 地址需带 `/xxl-job-admin` 上下文路径**（Java 3.5.0 默认 `server.servlet.context-path=/xxl-job-admin`），即 executor 实际请求 `http://<admin>/xxl-job-admin/api/{uri}`，不带该前缀会 404。

## 一次典型调度的时序

```
cron 到点
① (FAILOVER/忙碌转移时) admin → /idleBeat     选一台空闲执行器
② admin → /trigger           下发任务（携带 logId/logDateTime）；executor 同步校验 glue/handler、阻塞策略、logId 去重后入队
③ executor 异步执行，业务日志写本地 {logPath}/yyyy-MM-dd/{logId}.log
④ executor → /api/callback   经批量队列（50 条/批、200ms）上报 handleCode 200/500；失败落盘 callbacklogs/ 每 30s 重试
⑤ (控制台查看执行日志) admin → /log           按行号增量拉取
⑥ executor → /api/registry   心跳保活（Go 默认 10s，Java 默认 30s；90s 无心跳判定死亡并清理）
⑦ executor 优雅停机 → 取消任务并上报失败回调 → flush 回调队列 → /api/registryRemove
```

## 升级 3.5.0 时的对照检查清单

相对 2.4.x 的**不兼容变更**，升级时逐条核对：

1. **`/run` → `/trigger`**：路径改名，旧路径不再存在（default 分支直接 404）；
2. **回调 body 包装**：`[...]` 裸数组 → `{callbackList: [...]}`（`CallbackRequest`）；元素 JSON 字段不变（`logId/logDateTime/handleCode/handleMsg`，Java 类改名 `HandleCallbackParam` → `CallbackData`）；
3. **`logDateTim` 笔误修正**：`HandleCallbackParam.logDateTim`、`LogRequest.logDateTim` → `logDateTime`（涉及 `transport/struct.go`、回调与日志读取两端）；
4. **`ReturnT{content}` → `Response{data}`**：响应结构体替换；
5. **双 header 鉴权**：所有 `/api/*` 和 executor 服务端接口都要求 `XXL-JOB-APPNAME`，token 从全局唯一改为按执行器分组（`xxl_job_group.access_token`）；
6. admin/executor **必须同版本配套升级**：任一侧停留 2.4.x 都会因路径、body 结构、header 校验不匹配而 401/404。

## 与 Java 3.5.0 未对齐的行为（2026-12-31 核对）

以下为当前仍与 Java 3.5.0 不一致的点，排查问题时对照。

### 并发与任务生命周期

- **`executorTimeout` 取消是协作式的**：超时到点会立即上报 `502` + `job execute timeout ` 并取消 ctx，但 BEAN 任务需监听 ctx 才会真正退出（脚本任务由 `CommandContext` 直接 kill 进程）；与 Java 释放线程后可能重叠不同，Go 会**等待旧任务 goroutine 退出后再消费该队列的下一个任务**，避免不可强杀时同名任务并发执行（不监听 ctx 的慢任务会阻塞该队列后续调度直到其返回；迟到结果不再回调）；
- **`/kill`、COVER_EARLY、GLUE/handler 变更不等待旧业务退出**：Go 会取消旧任务 ctx、给运行中/积压任务上报失败回调并移除旧队列，但旧业务若是 `WrapJob`（不监听 ctx）可能仍在后台运行，下一次同名调度会立即启动新队列（Java `toStop` 后同样不 join 旧线程）；使用 `RegisterJobWithLifecycle` 时，旧队列的 `Destroy` 与新队列 `Init` 在极端情况下可能交叠；
- **`JobQueue` 空闲即销毁**：Java `JobThread` 空闲约 90s（30 次 × 3s）才移除；Go 队列一空即退出 goroutine 并调用 `Destroy()`，高频短任务会反复触发 init/destroy 钩子（未使用 lifecycle 钩子时仅多一次 goroutine 创建/退出）；
- **`CheckBlockStrategy` 与 `PutJobToQueue` 间存在并发窗口**：两次分别加锁，并发 COVER_EARLY 时可能出现旧 goroutine 取消新 `Run` 或短暂重复执行的竞态；Java 通过替换整个 `JobThread` 对象避免；
- **停机顺序不同**：Go `Runner.Stop()` 为 `WaitIdle(5s 轮询)` → `clearJob`（取消任务并提交 kill 回调）→ `StopCallback` flush → 反注册（停心跳 + `registryRemove`）→ 关监听/日志清理；Java `destroy()` 为停注册并反注册 → sleep 5s → 批量 kill 并 `join` 旧 `JobThread` → 停回调 → 停日志清理。Go 的 5s 等待实现为轮询而非事件通知（最长多 5s 停机耗时），等待期间仍保持注册在线，且不 join 被 kill 的任务 goroutine。

### 能力与协议行为

- **GLUE 支持差异**：不支持 `GLUE_GROOVY`（Java 内置 Groovy 动态编译）；缺 `GLUE_PYTHON2`（`python`）；PowerShell 命令用 `powershell` 而非 Java 的 `pwsh`；脚本 `exec.CommandContext` 未设置 `WaitDelay`，脚本派生的孙进程占用 stdout/stderr 时，超时 kill 直接进程后仍可能阻塞等待；
- **脚本相关文案**：脚本失败回调为 Go 的 `exit status N`（Java 为 `script exit value(N) is failed`）；执行日志缺少 Java 的 `----------- script file:... -----------` 行；
- **HTTP 服务端限额与并发模型**：Go fasthttp 设 `ReadTimeout/WriteTimeout=3s`、请求体默认 4MB、`Concurrency=1024`（无显式拒绝策略）；Java 为 `HttpObjectAggregator(5MB)`、连接空闲 90s 关闭、bizThreadPool 200 + 队列 2000（满抛异常），超长 GLUE 源码或慢网络大日志拉取在 Go 侧可能超时/超限；
- **心跳与超时默认值**：Go `beat-time` 默认 10s（Java `Const.BEAT_TIMEOUT=30s`）；调用 admin 的 `timeout` 默认 5s（Java 3s）；均可在配置中调整。

### 配置与 API 差异

- **缺少 Java 配置项**：Go 无 `ip`/`address`（注册地址固定取首个非 loopback IPv4，多网卡/多网络无法覆盖）、`logPath`（硬编码 `/data/applogs/xxl-job/jobhandler/`）、`enabled` 开关；`ClientConfig.LogLevel` 与 `WithLogLevel` 定义了但未生效（死配置）；
- **日志写入失败静默**：`logger.writeLog` 忽略错误（Java `XxlJobFileAppender.appendLog` 失败抛异常），`/data` 不可写或磁盘满时执行日志静默丢失；
- **`ExitApplication` 与 `Close` 拆分**：Go `XxlClient.ExitApplication()` 只反注册，不停 HTTP 监听/日志清理/回调；需配合 `Close()`（`Runner.Stop()` 已组合调用）；Java `XxlJobExecutor.destroy()` 一次全部停止；
- **回调队列容量**：Go 硬编码 1024，满时该批回调退化为同步发送（与 Java `MessageQueue.produce` 失败的降级逻辑一致），Java 容量由 `MessageQueue` 内部队列决定；
- **Go 扩展 API 限制**：`xxl.GetParam(ctx, key)` 仅解析英文逗号分隔的 `k=v`（已支持值内 `=` 与空格 trim），不支持 JSON、值内逗号、纯文本参数——这类请用 `xxl.GetJobParam(ctx)` 取原始串自行解析；Java 只有原始 `getJobParam()`；
- **回调失败 joblog 文案**：Go 写 `job callback fail.`，Java 会带 `callbackResult:<响应>` 或 `errorMsg:<异常>`；
- **部分文案与默认值细节**：如 `暂不支持glue_groovy脚本`；glueEnabled 拒绝文案用 `GLUE_SHELL` 而非 Java 的 `GLUE(Shell)`；成功回调默认 `msg="Success"`（Java 侧 handleMsg 可为 null）；`handleMsg` 截断按 rune 计数（Java 按 UTF-16 字符数，emoji 等场景略有差异）；仅展示差异，协议字段不受影响。

> 已对齐、不再列为差异的点：先 bind 成功再注册执行器、`/trigger` 前置校验与阻塞策略语义、回调批量队列（50/200ms）+ 失败落盘重试（30s 对齐时间边界）+ 回调结果追加 joblog、按 `logDateTime` 划分日志目录、执行日志 start/end/Param/Result 行与 panic 堆栈、`ReadLog` 缺文件返回 `readLog fail, logFile not exists` + `isEnd=true`、`handleMsg` 50000 截断、`HandleSuccess/HandleFail/HandleTimeout/HandleResult` 与 `GetJob*` 上下文 API、`WrapJobCtx`、心跳可停止、先监听后注册等。
