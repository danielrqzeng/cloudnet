# UDP 会话传输

UDP 会话复用可靠会话的分片、去重、重排和路径切换逻辑，但保持不可靠语义：
不重传丢失的数据报，也不保证顺序。

## 建立

```go
n, _ := embed.New(embed.Config{
    NodeID:       2,
    ProxyIngress: "127.0.0.1:17000",
})
pc, _ := n.DialPacketMulti(ctx, 2, 9000, []string{"127.0.0.1:17000"})
```

- UDP 数据报走 `FlagUDP` 的 overlay 会话。
- 数据报载荷由节点之间的 mTLS 链路保护。
- 不实现端到端会话加密、X25519、Ed25519 会话签名或 PSK。
- proxy 能看到 UDP 内容；如需代理不可见，应在应用层自行加密。

## 语义

```text
OPEN(FlagUDP)
  → TypeDatagram(seq, timestamp, payload)
网关:
  写本地 UDP 后端
  → TypeDatagram(seq, timestamp, response)
embed:
  按 seq 去重并按时间戳统计抖动
```

- 每个 datagram 带 `Seq`，网关只用于去重和统计，不触发重传。
- 方向 0 上行、1 下行。
- 路径切换时继续使用同一个 `session_id` 和后端 UDP socket。
- 控制面消息很小，频率低；JSON 便于调试。
- 数据面是自定义二进制帧 + QUIC/TLS，不走 JSON。

## 验证

`TestDialPacketThroughOverlay` 使用真实 proxy/网关链路验证 UDP 回显。
