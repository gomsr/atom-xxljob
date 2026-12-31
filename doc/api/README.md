# executor ↔ admin 交互 API 文档

本目录存放 xxl-job **3.5.0** 调度协议的 swagger（OpenAPI 3.0.3）定义，是 `atom-xxljob`（Go 执行器库）与 Java admin / Go admin（atom-xxljob-admin）之间通讯的契约文档。协议改动时请先更新这里的定义，再对齐两端的实现。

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
4. 非法路径返回 `code=500, msg="invalid request, uri-mapping(<path>) not found."`。

## 一次典型调度的时序

```
cron 到点
① (FAILOVER/忙碌转移时) admin → /idleBeat     选一台空闲执行器
② admin → /trigger           下发任务（携带 logId/logDateTime）
③ executor 入队异步执行，业务日志写本地 {logPath}/yyyy-MM-dd/{logId}.log
④ executor → /api/callback   上报 handleCode 200/500
⑤ (控制台查看执行日志) admin → /log           按行号增量拉取
⑥ executor → /api/registry   每 30s 心跳保活（90s 无心跳判定死亡并清理）
⑦ executor 优雅停机 → /api/registryRemove
```

## 升级 3.5.0 时的对照检查清单

相对 2.4.x 的**不兼容变更**，升级时逐条核对：

1. **`/run` → `/trigger`**：路径改名，旧路径不再存在（default 分支直接 404）；
2. **回调 body 包装**：`[...]` 裸数组 → `{callbackList: [...]}`（`CallbackRequest`）；元素 JSON 字段不变（`logId/logDateTime/handleCode/handleMsg`，Java 类改名 `HandleCallbackParam` → `CallbackData`）；
3. **`logDateTim` 笔误修正**：`HandleCallbackParam.logDateTim`、`LogRequest.logDateTim` → `logDateTime`（涉及 `transport/struct.go`、回调与日志读取两端）；
4. **`ReturnT{content}` → `Response{data}`**：响应结构体替换；
5. **双 header 鉴权**：所有 `/api/*` 和 executor 服务端接口都要求 `XXL-JOB-APPNAME`，token 从全局唯一改为按执行器分组（`xxl_job_group.access_token`）；
6. admin/executor **必须同版本配套升级**：任一侧停留 2.4.x 都会因路径、body 结构、header 校验不匹配而 401/404。

## 已知实现差异（Go 版 atom-xxljob）

升级或排查时注意与 Java 行为的差异（详见对话记录，2026-12-31 核对结论）：

- `/trigger` 为**异步校验**：Java 同步校验 handler 存在 / GLUE 支持 / DISCARD_LATER 阻塞并立即返回 `code=500`；Go 版响应恒为 200，失败经 `/api/callback` 上报（admin 侧表现为 trigger_code=200 + handle_code=500，走执行失败告警而非触发失败）；
- `executorTimeout` 字段接收但未生效（Java 超时会 kill 任务）；
- 未实现 3.5.0 的 `glueEnabled` 开关（按执行器关闭非 BEAN 任务）；
- 阻塞策略/脚本错误的部分文案为中文（如 `job正在执行，丢弃本地调度`），仅展示差异；
- `/api/` 下 admin 还提供 `addJob/updateJob/removeJob/startJob/stopJob/triggerJob` 任务管理 OpenAPI（3.5.0 新增），executor 不调用，本文档未收录。
