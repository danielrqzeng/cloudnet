# TCP 可靠会话层

在 overlay 之上新增 `FlagSession`，把 TCP 表示为 **有 session_id 的可靠字节流**，而不是一条固定的 proxy 链路。

## 帧

```text
OPEN(Flags=FlagSession, Session=id, port)
DATA(Seq=n, payload)
ACK(Seq=highest contiguous)
FIN
```

- 每个方向独立 seq，从 1 开始；
- 发送方缓存未确认 DATA；
- 接收方按 seq 排序、去重、累计 ACK；
- 乱序缓存通过 `TypeSack` 回传范围，发送端精确释放对应 seq 和路径窗口；
- 累计 ACK 与最高 SACK 之间出现空洞时，立即快速重传，200ms 冷却；
- 没有 SACK 时，后台每 100ms 扫描未确认 chunk，超过 RTO 重传；
- RTO = 2 × 主路径 RTT，限制在 200ms–2s；
- 重发按当前 cwnd/带宽权重选路径，不只走 primary；
- 路径统计展示 cwnd 和 RTO。
- 通道断开后，用同一个 session_id 重新 OPEN，并重发未确认数据；
- endpoint 的 backend TCP 连接归 session 所有，不随 overlay stream 关闭。

## embed

```go
conn, _ := node.DialSession(ctx, 2, 9000, []string{
    "proxy-a:17000",
    "proxy-b:17000",
})
```

- 主通道失败自动切下一个 ingress；
- 未确认数据重发；
- 对端重复数据按 seq 丢弃；
- 对 app 暴露标准 `net.Conn`。

## endpoint

- `reliableSession` 按 session_id 维护：
  - backend TCP；
  - `recvNext / recvBuf`；
  - `sendNext / sendBuf`；
  - active stream；
- 新 stream 接入同一 session 时：
  - 回当前 ACK；
  - 重发未确认的下行数据。

## 心跳与流控

- 每 1s 发 PING，3s 无任何帧则重连；
- 发送窗口上限 4MB，未确认数据超限时 Write 等待 ACK；
- endpoint 下行方向同样有 4MB 窗口；
- endpoint 可靠 session 5 分钟空闲回收；
- 切换后重发未确认数据。

## 多路径选路

- `DialSession` 会打开所有可达 ingress；
- 每条路径 1s PING/PONG，测 RTT；
- 每条路径独立 `cwnd`（初始 64KB，慢启动/拥塞避免，上限 1MB）；
- 所有路径共享总窗口 `totalCWND`（初始 128KB，上限 4MB）；
- 每条路径独立 `srtt/rttvar` 估算 RTO，重传只降该路径 `cwnd`；
- 按 ACK 吞吐估算每条路径 `BWKBps`，有带宽样本时按带宽加权，否则按 `1/RTT`；
- DATA 按权重分摊到所有有窗口的路径；
- primary 只决定**下行**返回路径；
- 主路径失效/超时，重选 primary，下行切过去；
- 上行某条路径失效，未确认数据在 primary 重发；
- `PathStats()` 可查每条路径的 RTT、是否 primary；
- 如果配置了 `embed.Config.SessionSink`，路径 RTT / primary / 切换次数 / 发送数 / 重传数 / 失败数会写入 mgr 的 `session_paths`，UI 会话详情可看。

这不是按带宽加权，而是“主备 + RTT 选主”，避免双发翻倍。

## 端到端加密

- 推荐 X25519：endpoint 配置静态私钥，embed 配置对应公钥；
- embed 每会话生成临时 X25519 密钥，HKDF-SHA256 派生 32B 会话密钥；
- PSK 作为兼容回退；
- 只有 DATA payload 用 AES-GCM 加密；
- nonce = 方向 + seq，AAD = session + 方向 + seq；
- `FlagEncrypted` 标记 OPEN；
- 逐跳 mTLS 只保护链路，端到端密钥只存在于两端；
- 生成密钥：`cloudnet-mgr session-key`（输出 X25519 private/public + Ed25519 signing-private/public）；
- endpoint CLI：`--session-private-key <base64>`、`--session-signing-key <base64>`；
- embed：`Config.EndpointPublicKey`、`Config.EndpointSigningKey`；
- `FlagAuth` 要求 endpoint 对 KeyExchange 签名，签名覆盖 session + embed 临时公钥 + endpoint 静态公钥；
- `FlagClientAuth` 要求 embed 对 KeyExchange 签名，endpoint 用预置的 embed 公钥验证；
- endpoint `--embed-public-key` 可重复，embed `Config.EndpointSigningKeys` 支持多把可信公钥；
- 认证时逐个尝试可信公钥，支持新旧密钥并行过渡；
- KeyExchange 签名携带 8 字节 KeyID（SHA-256 公钥前 8 字节），验证端优先按 ID 选公钥；
- mgr 提供 `/api/v1/session-keys` 注册/查询/吊销，`cloudnet-mgr ctl keys` 管理；
- mgr 密钥表落盘到 `--session-key-file`；启用 etcd 时写入 etcd `/cloudnet/keys/`；
- embed `KeyBundleURL`、endpoint `--key-bundle-url` 在建会话时拉取可信公钥，跳过已吊销项；
- mgr 提供 `GET /api/v1/session-keys/watch` SSE；
- 启用 etcd 时由 `WatchPrefix` 事件直接驱动推送，无 KV 时回退 1s 快照；
- embed `KeyWatchURL`、endpoint `--key-watch-url` 订阅 SSE，当前签名 KeyID 消失立即关闭会话；
- 未配置 watch 时回退 30s 轮询。
- 兼容 PSK：endpoint `--session-key`，embed `Config.SessionKey`。

## CloseWrite 半关闭

`conn.(interface{ CloseWrite() error }).CloseWrite()`：

1. 等待发送缓存清空；
2. 发送 `TypeHalfFin`；
3. endpoint 对 backend 调 `CloseWrite`；
4. endpoint 继续把 backend 剩余数据回传；
5. backend EOF 后 endpoint 发 `TypeFin`；
6. source 读完数据后 `Read` 返回 EOF。

## FIN-ACK

`Close()`：

1. 等待发送缓存清空（最多 5s）；
2. 向 primary 发 `TypeFin`；
3. endpoint 收到后回 `TypeFinAck`；
4. 关闭 backend 和会话；
5. 发送端收到 ACK 后关闭所有路径。

超时情况下仍然强制关闭。

## 当前边界

- 多路径是 RTT 选主，不是带宽加权并行；
- FIN 只保证上行数据已清空，不等待下行全部 ACK；
- 没有端到端加密（仅逐跳 mTLS）；
- 已失败入口不会重试，只尝试尚未打开的入口。

## 验证

`TestReliableSession`：

1. 正常 A→B TCP 回显；
2. 第一个 ingress 只收 OPEN 就关闭；
3. `DialSession` 自动切到第二个 ingress；
4. 重发未确认数据，回显成功。
