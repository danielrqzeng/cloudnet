# 会话级质量统计

数据通道关闭时，入口 proxy 生成一条 `SessionStats`，写入 etcd：

```text
/cloudnet/sessions/{node_id}/{session_id}
```

mgr 读取并聚合，Web UI 和 `ctl sessions` 展示最近会话。

## 字段

```json
{
  "session": 1740000000000000000,
  "node_id": 1,
  "src_node": 1,
  "dst_node": 2,
  "port": 9000,
  "scheme": "tcp",
  "start": "2026-10-31T12:00:00Z",
  "end": "2026-10-31T12:00:05Z",
  "duration_ms": 5000,
  "bytes_in": 123456,
  "bytes_out": 654321,
  "rtt_ms": 12.4,
  "loss": 0.001,
  "close_reason": "eof"
}
```

- `bytes_in`：客户端 → overlay；
- `bytes_out`：overlay → 客户端；
- UDP 当前统计的是帧字节（含 datagram 头），不是纯 payload；
- `rtt_ms/loss` 来自该节点上已有路径探测数据，没有则为 0；
- `close_reason`：`eof` 或 `error`；
- `scope`：入口链路是 `private` 还是 `public`。

## 查询

```bash
cloudnet ctl --mgr https://mgr:8443 sessions --limit 20
curl -k https://mgr:8443/api/v1/sessions?limit=20
```

mgr UI 首页有“会话”表。

## 当前范围

- 只有**入口 proxy**上报，目标 endpoint 不重复上报；
- 不做逐包统计，只在关闭时写一条汇总；
- 没有 TTL/自动清理；mgr 查询默认只看最近 24h；
- 后续可加 endpoint 视角、p50/p95/p99 直方图、UDP 序号丢包统计。
