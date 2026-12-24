# 反向入口与出口能力

本文定义 `cloudnet.externalTraffic` 的统一语义，以及 embed 通过 网关
申请监听端口、使用 网关出口能力的控制面和数据面。

## 实现状态

已落地：

- `cloudnet.externalTraffic` 的 `id`、`direction`、`bindIP` 字段与校验；
- `TypeControl` 帧、`ControlRequest`/`ControlResponse`、`IngressMeta`；
- 网关`leaseManager`：`LISTEN`/`RENEW`/`RELEASE`、TTL、端口绑定与回收；
- 网关接受外部连接后打开 `FlagIngress` 流（`internal/网关/ingress.go`）。

已接线并有 e2e 覆盖：

- embed 的常驻 EdgeLink、`Listen` 与 `DialVia`；
- proxy 对 `TypeControl` 帧的按 `DstNode` 转发；
- 网关的 `LISTEN`/`RENEW`/`RELEASE`、TCP/HTTP `CONNECT`、UDP 出口；
- UDP 入口：网关按客户端维护 overlay 流，embed `ListenPacket` 读取；
- `egressPolicy` 目标白名单/黑名单；
- 测试：`test/e2e/reverse_test.go` 的 `TestEmbedListenThroughGateway`、
  `TestEmbedDialViaThroughGateway`、`TestEmbedDialPacketViaThroughGateway`、
  `TestEmbedListenPacketThroughGateway`、`TestEmbedListenOverMuxTransports`。

TCP/WS 的多流复用已经接入：
- TCP accept 侧用 `CNMUX1` 魔数自动识别 mux 客户端；
- WebSocket 用 `cloudnet-mux` 子协议区分 mux 与普通流；
- embed 通过 `ProxyTransport: tcp|ws` 建立常驻多流 EdgeLink。

`externalTraffic` 的 UDP 入口/出口已经可用；TCP/HTTP 入口/出口走同一条
控制面，UDP 走 `TypeDatagram` 帧。

## 1. 目标与非目标

### 目标

- 网关启动时不监听任何 `externalTraffic` 端口；只有 embed 明确申请后，
  网关才按 `externalTraffic` 的授权绑定端口。`mode: capability` 的条目只做
  服务声明，不会让当前 embed 启动网关；`mode: listen`（省略时默认）才可
  承接 `LISTEN`。
- embed 可以要求 网关监听 TCP/HTTP 端口；外部连接由 网关接受，
  经 overlay 送到 embed。
- embed 可以使用 网关的 TCP/UDP 出口能力，目标地址由 embed 指定。
- `externalTraffic` 只有一份配置，用 `direction` 区分入口和出口，不再维护
  独立的 `egress` 配置段。
- 每条能力有稳定的 `id`，lease、CONNECT、日志和审计都引用 `id`，不靠
  `protocol + ports` 猜测。

### 非目标

- 不做 HTTP 七层解析、TLS 终止、URL 路由；`http` 只是 TCP 端口空间里的
  协议标签，数据始终是字节流。
- 不做公网端口自动映射、UPnP、NAT-PMP。
- 不做无认证的开放代理；所有控制请求都必须来自已注册的 mTLS embed 节点。
- 第一版不实现 网关之间的入口转发；入口 网关接受连接后直接送到
  embed 节点。

## 2. 术语

| 术语 | 含义 |
| --- | --- |
| capability | `externalTraffic` 中的一条网络能力 |
| lease | 一次 `LISTEN` 创建的监听租约 |
| ingress | 网关监听端口，接受外部连接，送到 embed |
| egress | embed 指定目标，网关用本地端口连接目标 |
| EdgeLink | embed/网关到 proxy 的常驻、双向、可承载多流的链路 |
| session | 一条逻辑业务流，由帧头 `Session` 标识 |

## 3. 配置模型

```yaml
cloudnet:
  externalTraffic:
    - id: web-445
      protocol: http
      direction: in
      ports:
        - start: 445
          end: 445
      bindIP: "0.0.0.0"

    - id: udp-egress
      protocol: udp
      direction: out
      ports:
        - start: 30000
          end: 50000
      bindIP: "203.0.113.10"

  egressPolicy:
    allow: []
    deny: []
```

### 3.1 字段

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `id` | 是 | 网关内唯一、不可变；`[a-z0-9][a-z0-9._-]{0,62}` |
| `protocol` | 是 | `tcp`、`udp`、`http` |
| `direction` | 是 | `in`、`out`、`both` |
| `ports` | 是 | `in` 是监听端口，`out` 是本地源端口范围 |
| `bindIP` | 否 | 本地绑定地址；`in` 默认 `0.0.0.0`，`out` 默认由路由选择 |

### 3.2 端口语义

```text
in  : 网关本地监听端口
out : 网关本地源端口范围
both: 同一组端口既可用于监听，也可用于本地源端口
```

`ports` 不描述远端目标端口。远端目标由 embed 在 `CONNECT` 中指定。

`direction: out` 的 `ports` 描述 网关自己的网络资源，例如：

```yaml
- id: udp-egress
  protocol: udp
  direction: out
  ports:
    - start: 30000
      end: 50000
```

表示 网关可以用 30000-50000 中的本地源端口向 embed 指定的远端目标发包。
远端目标可以是 `203.0.113.10:40000`，这个地址不出现在配置里。

### 3.3 校验

- `id` 必填且在同一 网关配置内唯一；重复时启动失败。
- `direction` 只能是 `in`、`out`、`both`。
- `protocol` 只能是 `tcp`、`udp`、`http`。
- `ports` 非空；`start <= end`；不允许 0。
- `bindIP` 必须是合法 IP；`out` 可以不填。
- `direction: in|both` 的端口不能和 `internalTraffic` 的监听地址冲突；
  冲突在启动或 `LISTEN` 时拒绝。
- `externalTraffic` 只上报控制面供发现，不会在启动时绑定端口。

### 3.4 `egressPolicy`

第一版保留字段但不启用：

```yaml
egressPolicy:
  allow: []
  deny: []
```

- 两个列表都为空：不限制目标，只做认证和本地资源校验；
- `deny` 非空：先拒绝匹配目标；
- `allow` 非空：目标必须在 allow 内；
- 将来启用时，`deny` 优先于 `allow`；
- 空列表表示“不启用策略”，不是“拒绝所有”。

## 4. 节点与链路

### 4.1 embed 加入

embed 以独立 `nodeID` 注册到 mgr 控制面，类型为 `embed`，并主动连接一个 proxy。
proxy 在 Hello 中识别 `embed`，保存反向流入口，并把该节点作为叶子加入路由图。

embed 可以是业务节点，也可以是网关节点。普通 embed 不监听公网端口；网关 embed
通过 `externalTraffic[].mode` 区分能力声明（`capability`）和实际监听（`listen`），
只有在收到 `LISTEN` 并取得 lease 后才绑定外部端口。

### 4.2 网关的角色

网关仍然只启动 `internalTraffic` 监听器和 EdgeLink。`externalTraffic`
是服务声明；只有收到 `LISTEN` 后才创建外部监听器。

### 4.3 控制链路

控制请求是 overlay 上的一条短流：

```text
embed --OPEN(TypeControl, DstNode=网关)--> proxy --> 网关
```

网关处理后在同一条流上返回 `TypeControl` 响应，然后关闭控制流。
控制流关闭不代表 lease 立即失效；lease 由 TTL 和 `RENEW` 维护。

- 控制调用在 embed 侧最多等待 5 秒；超时会关闭该控制流并清除当前可疑 EdgeLink，下一次操作或续租会重建链路。
- 控制流打开或读写失败也会触发同样的链路清理，避免续租循环被失效链路永久阻塞。
- `RENEW` 连续失败 3 次或返回 `lease_not_found` 时，embed 会关闭本地 listener，避免保留已经失效的端口租约。

## 5. 控制协议

### 5.1 帧

新增帧类型：

```go
TypeControl uint8 = 17
```

控制帧的 `Payload` 是 JSON。数据流仍然是 `TypeOpen`，用标志区分：

```go
FlagIngress uint16 = 2   // 网关接受外部连接后发给 embed
FlagEgress  uint16 = 8   // embed 发起的出口会话
```

### 5.2 请求

```go
type ControlRequest struct {
    Version      int    `json:"v"`
    Op           string `json:"op"`            // LISTEN / RENEW / RELEASE / CONNECT
    RequestID    string `json:"request_id"`
    CapabilityID string `json:"capability_id,omitempty"`
    Protocol     string `json:"protocol,omitempty"`
    Port         uint16 `json:"port,omitempty"`
    LeaseID      string `json:"lease_id,omitempty"`
    Target       string `json:"target,omitempty"`      // IP:port，仅 CONNECT
    SourcePort   uint16 `json:"source_port,omitempty"` // 0=网关选择
    TTL          int    `json:"ttl,omitempty"`
}
```

### 5.3 响应

```go
type ControlResponse struct {
    Version    int    `json:"v"`
    RequestID  string `json:"request_id"`
    OK         bool   `json:"ok"`
    Code       string `json:"code,omitempty"`
    Error      string `json:"error,omitempty"`
    LeaseID    string `json:"lease_id,omitempty"`
    Port       uint16 `json:"port,omitempty"`
    BoundAddr  string `json:"bound_addr,omitempty"`
    ExpiresIn  int    `json:"expires_in,omitempty"`
    RenewAfter int    `json:"renew_after,omitempty"`
}
```

错误码：

```text
invalid_request
capability_not_found
direction_not_allowed
protocol_mismatch
port_not_allowed
port_in_use
lease_not_found
permission_denied
target_invalid
resource_exhausted
```

### 5.4 LISTEN

```json
{
  "v": 1,
  "op": "LISTEN",
  "request_id": "req-1",
  "capability_id": "web-445",
  "port": 445
}
```

网关校验：

1. `capability_id` 存在；
2. `direction` 是 `in` 或 `both`；
3. `protocol` 与能力一致；
4. `port` 在 `ports` 内；`port=0` 时从范围中选择空闲端口；
5. 同一 `capability_id` 没有重复 lease；
6. 地址可绑定。

成功响应：

```json
{
  "v": 1,
  "request_id": "req-1",
  "ok": true,
  "lease_id": "ls-...",
  "port": 445,
  "bound_addr": "0.0.0.0:445",
  "expires_in": 60,
  "renew_after": 20
}
```

### 5.5 RENEW

```json
{"v":1,"op":"RENEW","request_id":"req-2","lease_id":"ls-..."}
```

- 只有 lease 的 owner node 可以续租；
- 成功返回新的 `expires_in`；
- lease 不存在返回 `lease_not_found`，embed 重新 `LISTEN`。

### 5.6 RELEASE

```json
{"v":1,"op":"RELEASE","request_id":"req-3","lease_id":"ls-..."}
```

- 立即关闭 listener；
- 关闭该 lease 下所有 session；
- 幂等，重复释放返回成功。

### 5.7 CONNECT

```json
{
  "v": 1,
  "op": "CONNECT",
  "request_id": "req-4",
  "capability_id": "udp-egress",
  "protocol": "udp",
  "target": "203.0.113.10:40000",
  "source_port": 0
}
```

- `target` 必须是 IP:port，不接受主机名；
- `source_port=0` 表示 网关从 `ports` 中选择；
- 成功后，控制流变成数据流；响应先返回 `ControlResponse`，随后是
  `TypeData`/`TypeDatagram`。

## 6. Lease 生命周期

- 默认 `TTL = 60s`，`renew_after = 20s`；
- embed 每 20s 发送 `RENEW`；
- 网关超过 `TTL` 未收到续租，关闭 listener 和该 lease 下所有 session；
- 控制流关闭不立即释放 lease，避免一次网络抖动导致 445 断开；
- `RELEASE` 立即释放；
- 网关重启后 lease 全部丢失；embed 收到 `lease_not_found` 后重新 `LISTEN`；
- embed 重连后仍使用原 `nodeID`，可以继续续租原 lease；
- 同一 网关上同一 `capability_id` 只能有一个 lease。

## 7. Ingress 数据面

```text
浏览器 -> 网关:445 -> OPEN(FlagIngress) -> proxy -> embed
```

1. 网关accept 外部连接；
2. 生成新的 `Session`；
3. 通过 EdgeLink 向 embed 节点发送：

```text
OPEN(Flags=FlagIngress, Session=<id>, DstNode=<embed>, SrcNode=<网关>)
Payload: {"lease_id":"ls-...","remote":"1.2.3.4:5678","protocol":"http"}
```

4. proxy 按 `DstNode` 路由到 embed 的接入 proxy，再送到 embed；
5. embed 触发 `OnAccept`，返回一个 `net.Conn`；
6. 网关读外部连接，发 `TypeData`；embed 写 `TypeData`，网关写回外部连接；
7. 任一侧关闭发 `TypeFin`；异常发 `TypeRst`；
8. embed 不可达时 网关直接关闭外部连接，不建立半开状态。

`http` 和 `tcp` 使用同一套字节流；`http` 只是能力标签。

## 8. Egress 数据面

### 8.1 TCP / HTTP

```text
embed --OPEN(FlagEgress, CONNECT)--> 网关--> target
```

1. embed 打开到 网关的流，发送 `CONNECT`；
2. 网关校验 capability、协议、本地源端口；
3. 网关以 `bindIP:sourcePort`（或选中的端口）连接 `target`；
4. 返回 `ControlResponse{ok:true,bound_addr:...}`；
5. 后续 `TypeData` 双向转发；
6. `TypeFin`/`TypeRst` 关闭目标连接。

### 8.2 UDP

- 一个 session 绑定一个目标 `IP:port`；
- 网关创建 connected UDP socket；
- 只接受来自目标地址的回应；
- embed 每个 `TypeDatagram` 是一个完整报文；
- 无 FIN，靠 idle timeout 或 `RELEASE` 清理；
- 目标变更必须新建 session。

## 9. 安全

- 控制请求必须来自已注册的 mTLS embed 节点；
- 网关只允许 lease owner 续租/释放；
- `CONNECT` 必须匹配 `direction: out|both` 的能力；
- `target` 只接受 IP:port，避免 DNS rebinding；
- 默认限制：
  - 每个 网关的最大 lease 数；
  - 每个 embed 的最大 session 数；
  - 每 session 的最大字节数/报文数；
  - idle timeout；
- `egressPolicy` 在 网关侧执行：`deny` 优先，`allow` 为空表示不限制；
- 规则支持 IP、CIDR、IP:port、CIDR:port；非法规则在启动时拒绝；
- 当前尚未默认拒绝 loopback/link-local/组播，需要显式 deny。

## 10. embed API

```go
func (n *Node) Listen(ctx context.Context, capabilityID string, port uint16) (net.Listener, error)
func (n *Node) ListenPacket(ctx context.Context, capabilityID string, port uint16) (net.PacketConn, error)
func (n *Node) DialVia(ctx context.Context, capabilityID, target string, sourcePort uint16) (net.Conn, error)
func (n *Node) DialPacketVia(ctx context.Context, capabilityID, target string, sourcePort uint16) (net.Conn, error)
```

`DialPacketVia` 返回的 `net.Conn` 每次 Read/Write 对应一个 UDP 报文；
`ListenPacket` 的 `ReadFrom` 返回 网关侧观察到的客户端地址。

事件回调可选：

```go
type Events interface {
    OnOpen(SessionInfo)
    OnAccept(SessionInfo)
    OnRecv(SessionInfo, []byte)
    OnSend(SessionInfo, []byte)
    OnAck(SessionInfo, uint64)
    OnClose(SessionInfo, error)
}
```

回调尚未实现；计划通过 `Config.Events` 接入，不得阻塞数据路径。

## 11. 与现有代码的关系

- `internal/types/config.go`：`ServiceCapability` 增加 `ID`、`Direction`、`BindIP`；
- `internal/app/网关/command.go`：`serviceCapabilities()` 解析并校验；
  `网关.New` 接收 `services`，启动 lease manager；
- `internal/网关`：新增 lease manager、listener manager、control handler；
- `internal/proxy`：不需要识别业务控制帧，只按 `DstNode` 转发；需要把
  `embed` 作为 EdgeLink 叶子；
- `pkg/embed`：新增 `Listen`、`DialVia` 和常驻读循环；
- `internal/tunnel`：新增 `TypeControl`、`FlagIngress`、`FlagEgress`；
- `docs/configuration.md`：同步 `externalTraffic` 新字段。

## 12. 实施阶段

1. 配置与类型：`ServiceCapability`、校验、样例、文档；
2. 控制面：`TypeControl`、lease manager、网关`LISTEN/RENEW/RELEASE`；
3. ingress：网关listener、`OPEN(FlagIngress)`、embed `Listen/Accept`；
4. egress TCP/HTTP：`CONNECT`、`DialVia`；
5. egress UDP：connected UDP、datagram、idle timeout；
6. UDP ingress：网关按客户端维护 overlay 流、embed `ListenPacket`；
7. `egressPolicy` 白名单/黑名单。

已完成 1-8。剩余：事件回调（`OnOpen`/`OnAccept`/`OnRecv`/`OnSend`/`OnAck`/
`OnClose`）。TCP/WS 已用 CNMUX 支持多流，不再要求 QUIC EdgeLink。

## 13. 测试

- 配置：`id` 重复、缺 `direction`、out 端口范围、`bindIP` 非法；
- lease：创建、续租、过期、释放、网关重启；
- ingress：浏览器侧连 网关:445，embed `Accept` 收到连接，双向 echo；
- ingress 并发：同一 lease 多连接，各自 session 不串；
- egress TCP：embed 指定目标，网关用配置的源端口连接；
- egress UDP：多报文、目标固定、idle timeout；
- 失败：embed 不可达、lease 不存在、端口占用、目标非法；
- 回归：现有 `Dial`、UDP session、EdgeLink 反向投递不受影响。
