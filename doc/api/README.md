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

以下为当前仍与 Java 3.5.0 不一致的点，排查问题时对照：

- **`executorTimeout` 是协作式取消**：BEAN 任务到点触发 `context` cancel（超时回调固定上报 `502` + `job execute timeout `，与 Java 一致），但 Go 无法强杀 goroutine，不感知 ctx 的阻塞任务不会被中断（脚本任务除外，`CommandContext` 会直接 kill 进程）；
- **不支持 GLUE_GROOVY**：Java 内置 Groovy 动态编译，Go 仅支持 SHELL/PYTHON/PHP/NODEJS/POWERSHELL 五种脚本；另 Java 3.5.0 支持 `GLUE_PYTHON2`（`python`），PowerShell 命令为 `pwsh` 而 Go 用 `powershell`；
- **停机等待是轮询实现**：`Runner.Stop()` 停机前等待运行中/排队任务完成最多 5s，实现为轮询而非事件通知，最长增加 5s 停机耗时；
- **`JobQueue` 空闲即销毁**：Java `JobThread` 空闲约 90s（30 次 × 3s）才移除；Go 队列一空即退出 goroutine 并调用 `Destroy()`，高频短任务会反复触发 init/destroy 钩子；
- **`CheckBlockStrategy` 与 `PutJobToQueue` 间存在并发窗口**：两次分别加锁，并发 COVER_EARLY 时可能出现旧 goroutine 取消新 `Run` 的竞态；Java 通过替换整个 `JobThread` 对象避免；
- **部分文案与截断细节**：如 `暂不支持glue_groovy脚本`；glueEnabled 拒绝文案用 `GLUE_SHELL` 而非 Java 的 `GLUE(Shell)`；回调失败写入 joblog 的文案为 `job callback fail.`（Java 会带上 admin 返回内容）；`handleMsg` 截断按 rune 计数（Java 按 UTF-16 字符数，emoji 等场景略有差异）；仅展示差异，协议字段不受影响；
- **HTTP 服务端限额**：Go fasthttp 设 `ReadTimeout/WriteTimeout=3s`、默认请求体 4MB；Java 为 5MB 聚合、连接空闲 90s 关闭，超长 GLUE 源码或大日志拉取在 Go 侧可能超时/超限。

