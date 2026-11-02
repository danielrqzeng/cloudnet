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

## 当前边界

- 单 active 通道，不是并行多路径；
- 没有心跳，切换依赖读写错误；
- 没有流控/窗口，sendBuf 可能增长；
- 没有 FIN-ACK 和优雅关闭；
- endpoint session 没有空闲回收；
- 没有端到端加密（仅逐跳 mTLS）。

## 验证

`TestReliableSession`：

1. 正常 A→B TCP 回显；
2. 第一个 ingress 只收 OPEN 就关闭；
3. `DialSession` 自动切到第二个 ingress；
4. 重发未确认数据，回显成功。
