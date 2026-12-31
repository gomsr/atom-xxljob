# 协议升级（unreleased）

+ **协议升级到 xxl-job 3.5.0（破坏性变更，需与 atom-xxljob-admin 3.5.0 配套使用）**：
  + 执行器服务端端点 `/run` → `/trigger`，并新增 `/beat` 显式分支
  + 双 header 鉴权：`XXL-JOB-ACCESS-TOKEN` + `XXL-JOB-APPNAME`（须与执行器配置的 appname 一致）
  + 响应信封 `ReturnT{code,msg,content}` → `Response{code,msg,data}`（成功 msg="Success"）
  + 回调请求体改为 `{callbackList:[...]}` 包装；`logDateTim` → `logDateTime`（回调/日志/触发全链路统一）
  + `LogData.isEnd` 字段名确认为 `isEnd`

# v0.0.1
+ 兼容xxl-job 2.4.0
+ 支持glue调用