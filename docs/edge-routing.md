# 边缘节点多入口与当前转发模式

目标：网关不再绑定到某个本地 proxy，而是作为 overlay 的边缘节点，
同时连接多个 proxy；每个业务流选择当前最优的代理作为接入点。当前普通业务
流由第一跳 proxy 计算完整源路由，后续 proxy 按 `HopList` 转发。本文描述
当前代码行为；普通业务 OPEN 的逐跳选路尚未实现。

## 网关常驻 EdgeLink

```yaml
nodeID: ${CLOUDNET_NODE_ID}
mgr: "https://mgr.internal:8443"
controlTokenFile: "/etc/cloudnet/control-token"
stateDB: "/var/lib/cloudnet/node/node-state.db"
meshCert: "${CLOUDNET_MESH_CERT}"
meshKey: "${CLOUDNET_MESH_KEY}"
meshCA: "${CLOUDNET_MESH_CA}"
cloudnet:
  internalTraffic:
    - protocol: "quic"
      direction: "out"
```

- 网关向发现到的每个代理建立一条 mTLS QUIC 常驻链路；
  候选地址由代理的 `internalIP`/`externalIP` 与 `internalTraffic` 端口组合，
  内网优先、公网兜底，并用 HelloAck 校验代理节点 ID；
- 链路是双向的：代理可以在同一条 QUIC 连接上反向打开流，把业务流量送回
  网关，因此网关不需要监听公网端口，也不需要被代理直接拨号；
- 代理在 Hello 中识别 `网关`/`embed`，保存反向流入口，并把该节点作为
  直连叶子加入本地路由图（边权 1，低于绕行代理）；
- 网关每个业务流从当前可用 EdgeLink 中选择 RTT 最低的一条；
- 第一跳代理收到 OPEN 后按本地拓扑图计算到目的节点的完整源路由并写入
  `HopList`；后续代理按 `HopList` 转发。网关/embed 只负责选择接入代理，
  不计算完整路径；
- 网关配置中已删除 `proxyIngress`/`proxyIngresses`；生产入口只走
  EdgeLink，不再维护按需 TCP 首跳。

## 普通 OPEN 与 FlagHopByHop

当前普通业务 OPEN 不带 `FlagHopByHop`：

- 网关入站 TCP/UDP OPEN 使用 `FlagIngress`；
- embed `DialSession` 等可靠流 OPEN 使用 `FlagSession`（部分入口没有额外标记）。

第一跳 proxy 收到 OPEN 后调用 `routeTo`，由本节点根据本地拓扑计算整条源路由，
并写入 `HopList`；中间 proxy 按 `HopList` 继续转发，不会根据本地拓扑重新选路。
即使 OPEN 携带 `FlagHopByHop`，当前 `handleClientOpen` 也只会初始化 TTL，
随后仍走 `routeTo` 的源路由逻辑，不会变成逐跳选路。

`FlagHopByHop` 当前只在 `forwardFrame` 处理控制/Ping 类短帧时生效，每跳按
当前拓扑重新选择下一跳。它尚未用于普通业务 OPEN。

- 入口路由缓存按目的节点保存，默认 TTL 10 秒，可通过 `routeTTLSecond` 调整；
- 节点更新/移除、链路断开或缓存过期后，新建的业务流会重新计算源路由；
- 已建立业务流的路径在传输期间保持不变；中途链路变慢或断开时，当前实现
  不会把现有流迁移到另一条路径，应用需要重连并建立新流；
- `TTL` 每跳递减，防止环路。

## 与 embed 的关系

`embed` 与 网关同属边缘节点：它们主动连接代理，代理通过反向流投递，
是网内流量的目标而不是中转节点。当前代码先实现 网关的 EdgeLink；
embed SDK 的常驻多代理链路是后续工作。

## 链路失效与恢复

- 每条 EdgeLink 的探测周期跟随 `ProbeInterval`（默认 30 秒，可由 mgr 热更新）。
- 网关探测失败时只清理自己持有的那条 EdgeLink。清理按连接对象身份校验：如果同一 peer 已经建立了新的 EdgeLink，旧探测会直接退出，不会删除或关闭新链路。
- proxy 收到同一节点的新 Hello、清理已关闭的会话/入口链路或 drain 时，会取消旧链路的探测 goroutine，避免旧链路持续写 `loss=1` 覆盖新链路的测量。
- embed 的控制调用（`LISTEN`/`RENEW`/`RELEASE` 等）最多等待 5 秒；超时会关闭该控制流并清除当前可疑 EdgeLink，下一次操作或续租会重建链路。
- listener 续租连续失败 3 次或收到 `lease_not_found` 时，embed 会关闭本地 listener；应用重新 `Listen` 即可重新申请 lease。若进程仍在但外部端口不再监听，应优先检查 EdgeLink、控制 token 和 lease 续租。

## 当前边界

- EdgeLink 按 `ProbeInterval`（默认 30 秒，可由 mgr 热更新）发送 PING 并更新 RTT，按 RTT 排序选择接入代理；尚未单独统计丢包率；
- 网关只选择接入代理，不做目的节点级全局路由；
- 代理的下一跳来自本地矩阵图；图未收敛时直接使用到叶子的 EdgeLink；
- 控制探测（PING/PONG）尚未与业务流做独立队列/优先级，仍共用链路；
- 没有显式路径确认/回退通知，失败由 QUIC 流或 TTL 触发。

## 验证

- `TestEdgeLinkReverseDelivery`：网关主动连代理，代理反向开流，经
  网关投递到本地 echo 后端；
- `TestForwardOpenToPeer`：传统按需入口与 peer 转发仍然工作；
- `TestThreeProxyRelay`：网关多候选回退与多代理源路由转发。

```bash
go test ./internal/proxy -run 'TestEdgeLinkReverseDelivery|TestForwardOpenToPeer' -v
go test ./test/e2e -run TestThreeProxyRelay -v
```
