# 边缘 endpoint 多入口与逐跳转发

目标：endpoint 不再被绑定到某个本地 proxy，而是作为 overlay 的边缘节点，连接多个 proxy 候选。

## endpoint 多 proxy

```bash
cloudnet-endpoint \
  --proxy-ingress "" \
  --proxy-ingresses 10.0.0.11:17000 \
  --proxy-ingresses 10.0.2.11:17000 \
  --proxy-ingresses 10.0.3.11:17000 \
  --listen 0.0.0.0:18080 \
  --forward-node 2 --forward-port 9000
```

- endpoint 并发探测所有候选的 TCP 建连时延；
- 选择当前最快、可达的 proxy 作为第一跳；
- 建连失败自动换下一个；
- 仍保留 `--proxy-ingress` 单地址兼容。

## OPEN 标记

endpoint 发的 OPEN 带 `FlagHopByHop`：

```text
OPEN(Flags=HopByHop, DstNode=2, TTL=MaxHops)
```

- 第一跳 proxy 收到后，不再依赖入口写死的 `hop_list` 作为最终路径；
- 每个中间 proxy 用本地拓扑重新算 `DstNode` 的下一跳；
- `TTL` 每跳递减，防止环路；
- 原有源路由模式仍保留：不带该标记时继续按 `hop_list` 转发；
- 入口路由增加 flow-level 缓存，默认 TTL 10s，可用 `--route-ttl` 调整；
- 节点更新/移除会清空路由缓存。

## 当前边界

- endpoint 的第一跳选择目前按 **TCP 建连 RTT**，不是按目的节点做全局路由；
- 真正“按目的地选第一跳”需要 endpoint 获取拓扑/策略，例如从 mgr 拉取路由表；
- 当前 proxy 的下一跳来自本地图，图过期时靠 TTL 防环；
- 没有显式路径确认/回退通知，失败由 TCP/QUIC 建连或 TTL 触发。

## 验证

`TestThreeProxyRelay` 现在：

- endpoint 使用两个候选 proxy，第一个不可达，自动回退；
- endpoint 发送 `HopByHop` OPEN；
- 数据经中转 proxy 到达目标 endpoint；
- 断言中转节点确实转发过。

```bash
go test ./test/e2e -run TestThreeProxyRelay -v
```
