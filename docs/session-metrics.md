# 会话统计（网关5 分钟桶与旧会话诊断）

逐会话延迟/路径/包量明细与 `SessionID` 语义见
[逐会话遥测](session-telemetry.md)。

## 当前口径：网关（网关/embed）5 分钟会话统计

新页面 `/sessions` 和 `GET /api/v1/stat` 读取入口网关/服务节点上报到 mgr 的桶：

```text
{prefix}/stat/{bucket}/{nodeID}/session   {"created":N,"closed":M}
{prefix}/stat/{bucket}/{nodeID}/self      {"packets":N,"bytes":M}
{prefix}/stat/{bucket}/{nodeID}/external  {"packets":N,"bytes":M}
```

- 入口 网关和 embed 内置 gateway 是写者；proxy 不写该前缀；proxy 默认也
  不再创建 `SessionSink` 或向 mgr 发送 `/session-batches`。
- 桶按会话创建时间归入 UTC 5 分钟桶，长会话的流量和关闭继续回写创建桶。
- `self` 是 embed 产生的字节，`external` 是外部网络产生的字节；每个字节只归
  一次，不按上下行重复。
- `session` 只记录创建/关闭次数，不保存逐会话 ID、起止时间或关闭原因。
- 统计经节点 SQLite outbox 上传，可容忍 mgr/Redis 临时不可用；mgr 保存并按保留策略清理。

`GET /api/v1/stat` 支持 `day`、`hour`、`from`、`to`、`node`、`type`，其中
`type` 为 `session`、`self` 或 `external`。时间按请求时区显示（默认
`Asia/Shanghai`）。

## 兼容诊断：旧的入口 proxy 会话质量统计

以下是旧兼容路径：入口 proxy 把每条数据通道采样成 **1s 桶**，每 **5s** 批量上报 mgr；会话关闭时再补一条汇总和剩余桶。默认 proxy 已不再注入 `SessionSink`，需要诊断时可显式注入。
mgr 用 SQLite 保存，默认保留 **7 天**。

```text
proxy: Tracker(1s buckets, 5s flush) --HTTP batch--> mgr: SQLite
                                                   └── Web UI / ctl sessions
```

## 数据模型

汇总：

```json
{
  "session": 1740000000000000000,
  "node_id": 1,
  "src_node": 1,
  "dst_node": 2,
  "port": 9000,
  "scheme": "tcp",
  "scope": "private",
  "start": "2026-11-01T10:00:00Z",
  "end": "2026-11-01T10:05:00Z",
  "duration_ms": 300000,
  "bytes_in": 123456,
  "bytes_out": 654321,
  "rtt_ms": 12.4,
  "loss": 0.001,
  "close_reason": "eof"
}
```

时间桶：

```json
{
  "node_id": 1,
  "session": 1740000000000000000,
  "start": "2026-11-01T10:00:05Z",
  "direction": "up",
  "bytes": 12000,
  "packets": 300,
  "loss": 0.02,
  "rtt_ms": 80,
  "jitter_ms": 12,
  "retransmits": 3,
  "seq_gap": 0
}
```

- `up`：客户端 → 目标；
- `down`：目标 → 客户端；
- TCP 的 `packets/retransmits` 仍为 0，后续接 QUIC 统计；
- UDP 下行已统计 `packets / seq_gap / jitter`（入口 proxy 解析响应 datagram）；
- UDP 上行由 网关每秒回传 `TypeDatagramStats`（received/lost/reordered/jitter），入口 proxy 写入 `up` 桶。

## 存储

默认：

```text
mgr --session-db /var/lib/cloudnet/mgr/sessions.db
```

表：

- `sessions`：汇总；
- `session_buckets`：1s/5s 桶，主键 `(id, bucket_start, direction)`。

7 天清理：

- mgr 每小时执行 `Cleanup(now-7d)`；
- 删除 `session_buckets.bucket_start < now-7d` 和 `sessions.end_at < now-7d`。

当前会话记录以 mgr SQLite 为准；旧的入口 proxy 汇总已不再写入。

## API / UI

```text
POST /api/v1/session-batches      # proxy 批量写入
GET  /api/v1/sessions?limit=20&since=24h&node=1
GET  /api/v1/sessions/{id}        # 汇总 + 桶 + 可靠会话路径
```

`cloudnet-mgr ctl sessions --limit 20` 查最近会话；mgr 首页点击会话行可看时间桶。

## 批量与丢失策略

- 每 5s flush 一次，避免逐秒写库；
- sink 队列满时丢弃，指标不阻塞数据面；
- 会话关闭强制 flush 汇总；
- 允许短时间丢失最后几个桶，不影响主链路。

## 边界

- 旧兼容路径只有入口 proxy 上报；新 `/stat` 只由终端 网关上报；
- TCP 的 RTT/loss 来自路径探测，不是每流测量；
- UDP 的 seq/jitter 要等不可靠模式；
- SQLite 适合单 mgr/中小规模，规模更大切 PostgreSQL/TimescaleDB。


## 可靠会话路径

`SessionSink` 还会接收 `Batch.Paths`：

- `addr`：ingress 地址；
- `rtt_ms`：该路径心跳 RTT；
- `primary`：当前主路径；
- `switches`：选主切换次数；
- `sent`：该路径发送 DATA 数；
- `retransmits`：该路径重发 DATA 数；
- `failures`：该路径失败/被剔除次数；
- `in_flight`：该路径当前未确认字节数；
- `bw_kbps`：根据 ACK 吞吐估算的路径带宽；
- `cwnd`：该路径当前拥塞窗口；
- `coupled_cwnd`：所有路径共享的总窗口；
- `rto_ms`：该路径当前 RTO。

mgr 存在 `session_paths` 表，`/api/v1/sessions/{id}` 和 UI 会话详情展示。
