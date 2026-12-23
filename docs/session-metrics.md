# 会话统计（网关 5 分钟桶）

逐会话延迟、路径、方向记录与 `SessionID` 语义见
[逐会话遥测](session-telemetry.md)。

## 当前口径：网关 5 分钟会话统计

`/cloudnet/mgr/sessions` 页面和 `POST /cloudnet/mgr/api/v1/sessions/stat` 读取入口网关上报到 mgr 的桶：

```text
{prefix}/stat/{bucket}/{nodeID}/session   {"created":N,"closed":M}
{prefix}/stat/{bucket}/{nodeID}/self      {"packets":N,"bytes":M}
{prefix}/stat/{bucket}/{nodeID}/external  {"packets":N,"bytes":M}
```

- 入口网关（embed 内置 gateway）是写者；proxy 不写该前缀。
- 桶按会话创建时间归入 UTC 5 分钟桶，长会话的流量和关闭继续回写创建桶。
- `self` 是 embed 产生的字节，`external` 是外部网络产生的字节；每个字节只归一次，不按上下行重复。
- `session` 只记录创建/关闭次数，不保存逐会话 ID、起止时间或关闭原因；逐会话明细由 telemetry 记录承担。
- 统计经节点 SQLite outbox 上传，可容忍 mgr/Redis 临时不可用；mgr 保存并按保留策略清理。

查询接口（统一 JSON 信封，参数在 `data` 中）：

```text
POST /cloudnet/mgr/api/v1/sessions/stat
{"request_id":"s1","time":1765620000000,"data":{"day":"2026-12-14","hour":23,"timezone":"Asia/Shanghai","node":"200","type":"session"}}
```

`data` 支持 `day`、`hour`、`from`、`to`、`node`、`type`、`timezone`；`from`/`to` 接受 Unix 秒或 RFC3339，`type` 为 `session`、`self` 或 `external`。返回 `data.rows` 的 `node_label` 是节点注册名（未注册回退数值 ID），时间按请求时区显示。

节点会话柱图使用 `POST /cloudnet/mgr/api/v1/sessions/nodes`（`data` 支持 `day`、`hour`、`tz`），逐会话列表/详情使用 `POST /cloudnet/mgr/api/v1/sessions/list` 与 `sessions/get`。

## 已移除的旧路径

旧的入口 proxy 会话摘要、`session_batches` 批量写入、`/api/v1/sessions` 兼容路由和旧的 `/stat` 写入路径已删除；它们不进入新统计，也没有兼容转发。旧 proxy 的会话采样与可靠路径字段不再提供给 mgr 页面。

## 页面与边界

- `/cloudnet/mgr/sessions` 顶部日期/小时/节点筛选同步刷新桶表与节点柱图；节点下拉只影响桶表；逐会话列表/详情的查询和刷新不改变顶部筛选或其他区域。
- 逐会话详情按 SessionID 合并 `in`/`out` 方向记录，显示产生信息、路径、服务/端口、两个方向的记录和 5 秒采样稳定性图。
- 5 分钟桶适合容量规划；需要定位单个会话时看逐会话 telemetry。
- 统计存放于 mgr 的控制面存储（SQLite + Redis）；跨地域部署时只有 mgr 访问 Redis/SQLite，节点只通过 mgr HTTP 控制面上传。
