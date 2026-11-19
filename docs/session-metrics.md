# 会话级质量统计

入口 proxy 把每条数据通道采样成 **1s 桶**，每 **5s** 批量上报 mgr；会话关闭时再补一条汇总和剩余桶。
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
- UDP 上行由 endpoint 每秒回传 `TypeDatagramStats`（received/lost/reordered/jitter），入口 proxy 写入 `up` 桶。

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

`--session-db ""` 可关闭存储（只保留旧版 etcd 汇总）。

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

- 只有入口 proxy 上报；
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
