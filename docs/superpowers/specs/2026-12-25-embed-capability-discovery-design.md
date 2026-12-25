# CloudNet Embed 业务能力发现与调用设计

日期：2026-12-25

## 1. 背景

当前 `externalTraffic`/`ServiceCapability` 是**网络能力**：它描述端口、协议以及是否由网关监听。
业务上 embed 之间需要的却是“对方能做什么”，例如 SIP、RTP、TTS、ASR；把这些业务能力映射成
CloudNet 的 service、端口和协议既增加了注册负担，也把两个 embed 之间的业务协议强加给了
代理层。

本次把“发现并选择 embed”和“节点间数据传输”分开：

- embed 注册节点级业务标签和描述；
- `get_embed_list` 返回 embed 节点及其业务标签、在线状态和拓扑；
- 调用方自己根据业务标签选择目标节点；
- 调用方只把目标 node ID 和业务数据交给 CloudNet，两个 embed 自行约定数据协议；
- CloudNet 仍负责发现、路由和字节流转发，不解析业务协议，不暴露 service/端口/传输方式。

本设计的 `tag_list` 是业务目录字段，只供调用方发现，
不参与代理选路、探测或拓扑过滤。

## 2. 已确认的交互语义

1. 业务能力由每个 embed 自己定义，CloudNet 不维护业务 capability 类型枚举；节点使用
   `tag_list`（字符串数组）表达自己提供的业务，例如 `["sip", "rtp", "tts"]`。
2. 调用方拿到 embed 列表后自行选择目标，CloudNet 不自动选“最近/最优”的 embed。
3. `get_embed_list` 返回 embed 节点信息（node ID、名称、描述、地域、在线状态、业务标签）和
   在线拓扑（节点、边及现有 RTT/loss/jitter/cost 指标）。
4. 节点间调用的发起方只指定**目标 node ID**；不传 service ID、端口或协议名。
5. 目标 embed 注册自己的节点级连接处理器，并自行决定连接上的协议（HTTP、gRPC、自定义
   二进制协议等）；CloudNet 只提供可靠字节流。
6. 独立 embed（没有 `externalTraffic`/`internalTraffic`、没有网关）也能收发节点间业务流。
7. 节点的数字 ID 由 mgr 分配和持久化；注册时不必由部署者填写数字 ID。
8. 既有 `Listen`/`Dial`/`DialSession` 等外部入口/网关 API 继续存在，但它们不是业务能力
   发现与调用的入口；业务能力接口不暴露这些 service/port/transport 细节。

## 3. 数据模型

### 3.1 节点注册

在 `model.NodeRegistration` 增加只读目录字段：

```go
Description string   `json:"description,omitempty"`
TagList     []string `json:"tag_list,omitempty"`
```

- `Region` 继续使用现有字段，作为位置元数据。
- `Description` 最长 256 个 Unicode code point（rune）；`TagList` 最多 32 项，每项 trim 后
  非空、最长 64 个 rune、不允许重复（重复直接拒绝，不静默去重）；校验通过后按 trim 后的
  字典序排序保存。
- 校验在节点注册/同步和 mgr 更新入口统一执行。
- 不增加任何基于 `tag_list` 的路由或准入逻辑。

`pkg/embed.Config` 增加：

```go
Description string
TagList     []string
Region      string
```

`Node.New` 构造的 `NodeRegistration` 同步填入这些字段。每次控制面 sync 都发送本节点当前
完整 `NodeRegistration`（`controlclient` 不能沿用“只在第一次 sync 发送 Node”的逻辑）；
`Node` 为 nil 时 mgr 保持原注册不变。mgr 校验完整注册（包括 `Inner` 和
`Service`/`Access`），并允许该 token 更新它自己的完整节点注册：`Service`/`Access`/`Inner`/
IP 和目录字段以节点上报为准，因此 embed 重启或修改 `externalTraffic`/`internalTraffic`
后仍可通过 sync 刷新网络配置；`ID`/`Index`/`Type` 必须与 token 绑定身份一致，任何 token
都不能通过 sync 修改这三个字段或占用别的节点 ID。mgr 节点详情/列表返回并展示目录字段
（列表至少名称、描述和标签，详情完整展示）。

`POST /cloudnet/mgr/api/v1/nodes/update` 仍是全量替换语义：请求中省略
`Description`/`TagList`/`Region` 会按零值清空，调用方必须重发这些字段。节点下一次 sync
会以节点本地上报的目录字段覆盖 mgr 的目录值，因此目录字段以节点配置为准；mgr 修改只作为
临时状态或需同时修改节点配置。

### 3.2 对外投影

`get_embed_list` 使用专用投影，不直接返回 `model.NodeRegistration`，避免泄露：

- `Inner`/external/internal 地址、IP；
- `service`/`access`（端口、协议、方向、bindIP、mode）；
- 证书、token 等任何密钥。

对外类型（JSON 与 SDK 同名字段）：

```go
type EmbedInfo struct {
    NodeID      uint32   `json:"node_id"`
    Name        string   `json:"name"`
    Description string   `json:"description,omitempty"`
    Region      string   `json:"region,omitempty"`
    Online      bool     `json:"online"`
    TagList     []string `json:"tag_list,omitempty"`
}

type EmbedTopologyNode struct {
    NodeID uint32 `json:"node_id"`
    Name   string `json:"name"`
    Type   string `json:"type"`
    Region string `json:"region,omitempty"`
    Online bool   `json:"online"`
}

type EmbedTopologyEdge struct {
    From    uint32  `json:"from"`
    To      uint32  `json:"to"`
    RTTms   float64 `json:"rtt_ms"`
    Loss    float64 `json:"loss"`
    Jitter  float64 `json:"jitter"`
    Cost    float64 `json:"cost"`
    Updated int64   `json:"updated,omitempty"`
}

type EmbedList struct {
    Embeds   []EmbedInfo           `json:"embeds"`
    Topology EmbedTopologySnapshot `json:"topology"`
}
```

语义：

- `embeds` 返回**所有已注册 embed**（含离线），按 node ID 升序；离线记录带
  `online:false`，调用方应只选择 `online:true` 的节点。
- `topology` 包含全部在线节点（embed、proxy、mgr，包括没有任何
  `externalTraffic`/`internalTraffic` 的普通 embed）以及两端都在该集合内的在线有向边；
  不复用管理拓扑页的可见性过滤。节点只含目录字段，不包含 `service`/`access`/`Inner`/IP。
- `embeds` 中的 `TagList` 为空时省略或返回 `[]` 均可，但 SDK 反序列化后为空切片。
- 无鉴权参数不做自动过滤；调用方在本地按 `tag_list`/`region`/`online` 筛选。

## 4. mgr 分配节点 ID 与注册

### 4.1 join 分配

join token 仍以可读节点名为 subject（token 只允许这个节点名使用），数字 ID 在 join 时分配：

- `joinRequest.Node.Index == 0` 且 `Type == "embed"` 时，mgr 在 SQLite 事务内分配该名字下
  可用的最小 embed ID（1–299）。同一名称已经注册且类型一致时复用其既有 ID；显式给出 Index
  时校验范围与冲突。join token 在该事务中被一次性消费，**响应丢失后的重试必须使用新 token**；
  同一名字的再次加入会复用旧数字 ID，但不能宣称原 token 的重试幂等。
- 其他 bootstrap 类型（proxy/mgr）仍可在部署配置中显式填写数字 ID；未填写时不在本次自动化
  范围，需明确报错，避免与 mgr 语义混淆。
- `internal/app/mgr/join.go` 的 `--index` 默认值改为 0；`join --type embed` 不传 `--index`
  时由 mgr 分配，proxy/mgr 的 `--index 0` 必须报错。不能让 CLI 默认值 1 绕过 embed 自动分配。
- `joinResponse` 增加 `node_index`（JSON `node_index`），并继续返回 `cert`、`ca`、
  `control_url`、`api_key`、`control_interval_seconds`。
- `internal/join` 在响应包含 `node_index` 时写入 StateDir 下的 `node-id` 文件（0600/0644
  均可，内容为十进制数字 + 换行）；state 目录布局变为
  `ca.pem/node.pem/node-key.pem/control-token/control-url/control-interval/node-id`。
- 数字 ID 一经首次注册绑定该节点名，不能通过普通 sync 修改。

### 4.2 SDK 读取分配的 ID

`pkg/embed.Config` 增加 `NodeIDFile string`：

- `SelfNodeID != 0` 时使用配置值；若同时设置 `NodeIDFile` 以配置值为准（并校验范围）。
- `SelfNodeID == 0` 且需要控制面/节点流时，从 `NodeIDFile` 读取；未设置时默认读取
  `ControlTokenFile` 同目录的 `node-id`。
- `ManagerURL` 非空或调用 `DialNode`/`ListenNode` 时必须有有效 SelfNodeID；否则 `New` 或
  该调用返回明确错误。
- 兼容已有显式 `SelfNodeID` 的部署；不新增“启动后再改 ID”的动态迁移。

## 5. 节点间字节流

### 5.1 公开 SDK

在 `pkg/embed` 增加最小 API：

```go
// ListenNode 创建本节点的业务连接监听器。只在本进程内接受连接，不绑定端口、
// 不创建 externalTraffic 租约，也不需要网关。返回的 net.Listener 的 Accept
// 每次返回一个由其他 embed 通过 DialNode 建立的字节流。
func (n *Node) ListenNode() (net.Listener, error)

// DialNode 向目标 embed 节点建立一条不透明的可靠字节流。
// 只使用目标 node ID；业务协议由调用方与目标 embed 自行约定。
func (n *Node) DialNode(ctx context.Context, targetNodeID uint32) (net.Conn, error)

// 目标侧可选的连接接口；业务处理器可以据此识别调用方节点。
type NodeConn interface {
    net.Conn
    SourceNodeID() uint32
}
```

- 一个 `Node` 同时只允许一个活动节点监听器；重复 `ListenNode` 返回错误，关闭监听器后可以
  重新创建。调用 `ListenNode` 会确保 EdgeLink 存在并在监听器存续期间维持连接（与网关
  常驻链路相同）；`DialNode` 首次调用时确保 EdgeLink。
- `targetNodeID == 0` 或等于 `SelfNodeID` 返回错误；`SelfNodeID == 0` 拒绝调用。
- `ListenNode`/`DialNode` 仍需要 `Node.New` 的 `ProxyIngress` 和建立 EdgeLink 所需的
  `TLSClient`（mTLS）；不要求 `externalTraffic`、`internalTraffic` 或网关。没有
  `ProxyIngress` 的完全离线 embed 不能使用节点流。
- **OPEN 后的 1 字节握手**：发起方写 `TypeOpen + FlagNodeCall` 后阻塞读取目标返回的 1 字节
  状态（受 `ctx` 截止时间约束）。目标可接受时写入 `0x00` 并把流放入 `Accept` 队列；
  目标没有节点监听器、监听器队列已满或目标侧没有节点流处理器时写入 `0x01` 并关闭流。
  `DialNode` 读到 `0x00` 才返回可用 `net.Conn`；读到 `0x01`、EOF/错误或超时返回明确错误。
  `0x00`/`0x01` 由目标在 runtime 排队时写入，`DialNode` 不需要等待应用调用 `Accept`。
  目标 `Accept` 队列必须有界，满时拒绝而不阻塞代理转发。
- 握手完成后流是**裸字节流**，不再使用 `tunnel.Frame` 分帧：
  连接是普通 `net.Conn`（Read/Write/Close/截止时间均可用），业务方可自行在流上使用
  HTTP/gRPC/TLS 等协议。节点流的 OPEN 一旦被代理转发，代理在该流上只桥接字节；失败时
  关闭流（EOF），不得写入 `TypeRst` 等 tunnel 控制帧。
- 节点流不经过 `ServiceCapability`、`AccessCapability` 或 `Lease`，不要求目标声明任何
  `externalTraffic`；也不调用网关的 `LISTEN`/`CONNECT`。

### 5.2 帧与代理

- 在 `internal/tunnel/frame.go` 增加 `FlagNodeCall uint16 = 32`（当前 1/2/4/8/128 已占用，
  32 未使用），语义只作用于 `TypeOpen`：表示这是节点间业务流，没有服务端口载荷。
- 发起方在现有 EdgeLink 上打开新逻辑流并写：

  `Frame{Type: TypeOpen, SrcNode: self, DstNode: target, Flags: FlagNodeCall}`

  Payload 为空，不包含端口/服务信息。Session 字段使用发起方生成的非零内部流编号，仅用于
  日志关联；不作为业务 SessionID。
- 代理的 `handleClientOpen` 沿用按 `DstNode` 的源路由/下一跳/转发逻辑，不新增服务路由表。
  `FlagNodeCall` 的代理转发不得生成外部入口/出口会话统计或逐会话 telemetry；节点流量统计
  仍按实际转发字节计入对应节点的 bridge 统计（现有 `Traffic` collector 口径）。
- **代理失败（不含目标拒绝）**：`FlagNodeCall` 的路由不存在、目标离线、drain 或下一跳
  OPEN 失败时，代理关闭上游逻辑流（不写 `TypeRst`）；`DialNode` 读到 EOF/错误。目标拒绝
  则由 §5.1 的 `0x01` 状态字节表达。中间 proxy 只转发 `SrcNode`/`DstNode`，不改写来源。
- **入口链路来源一致性**：proxy 以收到流的**入站 EdgeLink/会话**为上下文，记住该链路的
  Hello 节点 ID 和 Hello 声明的节点类型（不从 OPEN 的 `Hops`/`HopList` 推断首跳）。当该
  入站会话的 Hello 声明 `embed` 时，收到 `TypeOpen + FlagNodeCall` 必须要求
  `open.SrcNode` 非零且等于该 Hello 节点 ID，否则关闭上游流、不转发；当入站会话来自
  proxy/mgr（Hello 未声明 `embed`）时视为中继入口，只透传 `SrcNode`/`DstNode`，不拿
  原发起方 `SrcNode` 与上一跳 proxy 的 Hello ID 比较。中继转发始终不改写 `SrcNode`。
  **安全边界**：现有 mTLS 只认证 CA 和证书用途，Hello 里的节点 ID/类型以及 EdgeLink
  上 OPEN 的 `SrcNode` 都是对端自报，未与证书主体绑定。因此该检查只保证入口 embed
  链路自报一致、拦截普通的错配，不能防止持有合法证书的恶意节点伪造其他 ID；
  `NodeConn.SourceNodeID` 只作为对端自报的来源提示用于目录/审计，业务鉴权必须由目标
  embed 自行完成。若要把它提升为认证来源，需另行把证书 URI/CN 绑定到节点注册并在
  transport 会话层暴露已验证身份（非本次范围）。
- 目标侧的两种接入路径都必须识别节点流：
  - 普通 embed 的 `pkg/embed.(*Node).dispatchFrame`；
  - 内嵌网关 embed 的 `internal/gateway.(*Engine).handleEdgeStream`（通过新增
    `Config.NodeCallHandler func(transport.Stream, tunnel.Frame)` 回调到 SDK）。
  收到 `TypeOpen` + `FlagNodeCall` 且 DstNode 为本节点时，交给 `Node` 的监听器；不得要求
  `FlagIngress`，不得进入外部服务/端口投递路径。
- 目标 embed 的 `FlagNodeCall` 分支不得向调用方写 `TypeRst`；拒绝只能按 §5.1 写 `0x01`
  状态并关闭流。DstNode 不是本节点的 `FlagNodeCall` 由中间 proxy 处理，终点不得走外部
  ingress 路径。
- 中间 proxy 对未知 flag 的 `TypeOpen` 仍按现有逻辑透传；只有终点 embed 截获节点流。重启/
  断链时流与 EdgeLink 一起关闭，不重放未确认业务数据（调用方自行重试/幂等）。

## 6. get_embed_list 接口

### 6.1 节点控制 API

新增（节点 API Key 鉴权，使用现有 POST 信封）：

`POST /cloudnet/node/api/v1/embeds/list`

请求 `data`：`{}`。

响应 `data` 为第 3.2 节 `EmbedList`。数据来源：mgr 的注册节点（SQLite）和在线拓扑
（Redis 控制面，与 mgr 拓扑页同源），不返回任何节点本地密钥或节点地址。

**节点同步响应同样必须脱敏**：现有 `POST /cloudnet/node/api/v1/sync` 的 `topology` 字段
必须使用 `EmbedTopologySnapshot` 的投影语义（全部在线节点和边、仅有目录字段），不得继续
直接返回 `controlproto.TopologySnapshot.Nodes` 中的原始 `model.NodeRegistration`
（该对象含 `Service`/`Access`/`Inner`/IP）。任何节点 token 都不能通过 `/sync` 获得这些字段。
manager 的节点列表/拓扑页面仍使用管理端自己的完整视图；代理 discovery 需要的 proxy 网络
信息不得复用到 embed 可读的 `/sync`：

- 新增（仅 proxy 类型节点 token 可调用，其他类型返回 403）：
  `POST /cloudnet/node/api/v1/proxy-peers`，请求 `data: {}`。
- 响应 `data` 只包含 **type=proxy** 节点的网络发现字段（`node_id`/`id`、name、index、
  region、external_ip/internal_ip、inner、access；不包含 `service`，也不包含任何 embed 节点）。
  这是 `controlclient` 代理 discovery 的专用数据源；embed token 永远拿不到。
- 新增测试断言 `/sync`（embed 与 proxy token）不含 `service`/`access`/`inner`/IP 字段，
  且 `/proxy-peers` 对非 proxy token 返回 403、对 proxy token 不返回 embed 节点。

同时提供管理端只读接口（登录/管理 API Key 鉴权）：

`POST /cloudnet/mgr/api/v1/embeds/list`

方便页面/运维查看，响应相同投影。

### 6.2 SDK

在 `pkg/embed` 增加：

```go
func (n *Node) GetEmbedList(ctx context.Context) (*EmbedList, error)
```

- 依赖 `ManagerURL` + 节点控制 token（与 `controlclient` 同源）；未配置控制面时返回明确错误。
- 通过 `internal/controlclient` 发 POST 请求并解码信封；返回完整 `EmbedList`。
- 该调用不修改本节点注册，不自动重试到无限循环；遵循现有 HTTP 超时/错误返回。
- 调用方流程：`GetEmbedList` → 按 `Online`、`Region`、`TagList` 选目标 → `DialNode` →
  在返回的 `net.Conn` 上运行双方约定的协议。

## 7. 失败与边界

- 节点 ID 分配冲突：SQLite 事务内唯一约束失败/范围耗尽，返回 4xx/5xx 明确错误；不覆盖既有
  节点。
- 重名重注册：同名同类型复用既有 ID；同名不同/已被其他类型占用返回冲突；不能通过 tag 或
  description 改写数字 ID。
- `DialNode` 路由不存在/目标离线/目标 draining：代理关闭该节点流（调用方读到 EOF/错误），
  或 EdgeLink 失败；不自动路由到其他 embed（不自动替代目标）。
- 目标无监听器/队列满/无节点流处理器：目标按 §5.1 写 `0x01` 状态并关闭，不进入外部网关
  路径，也不写 tunnel `TypeRst`。
- `FlagNodeCall` 的第一跳来源与 EdgeLink 身份不一致、`SrcNode==0` 或链路未认证：第一跳
  proxy 关闭该流，不转发；中继 proxy 不修改来源。
- 目标 handler panic/关闭：连接关闭，不影响节点其他 EdgeLink/服务；SDK 不把业务流纳入
  sessiontelemetry 或会话统计。
- 控制面不可用：`GetEmbedList`/依赖控制面的注册更新失败并返回错误；已建立 EdgeLink/节点流
  的语义与现有控制面断连一致。
- 安全边界：节点目录只暴露非敏感字段；调用权限由目标 embed 在业务层决定；CloudNet 不提供
  业务级认证，跨节点传输仍走现有 TLS EdgeLink（需要端到端安全的应用自行加 TLS）。

## 8. 文档与标签清理

- 用户文档（`docs/configuration.md`、`docs/system-guide.md`、`docs/deploy-single-mgr.md`）、
  新增能力文档：说明 `tag_list`、`description`、`region`、mgr 分配 ID、`get_embed_list`、
  `DialNode`/`ListenNode`，并明确 `externalTraffic`/`ServiceCapability` 仅是网络能力。
- 删除文档中与节点目录无关的旧标签设计与示例。
- README/客户端示例改用 `tag_list`，不出现 service/端口作为业务发现方式。

## 9. 非目标

- 不做 mgr 集中式业务 RPC、负载均衡器或“最近节点”自动选择；
- 不做业务 capability 的强类型 schema/注册中心；tag_list 由应用约定；
- 不把业务协议放进代理解析或路由；
- 不恢复旧的 `provider/region/network/transit` 等路由语义；
- 不改变现有 `Listen/Dial/DialSession/DialVia` 网关/外部入口的数据面行为（除新增节点流
  flag 的互不干扰）。

## 10. 实施拆分与验收

1. **模型与控制面目录**
   - `NodeRegistration`/`embed.Config` 增加 `Description`/`TagList`/`Region`；校验和 mgr
     节点展示；`controlstore`/`controlproto` 同步。
   - 对外投影类型、节点/管理两个 `embeds/list` 接口及测试；确保响应不含
      `service/access/inner/IP`。
   - 新增节点 sync 的脱敏 `topology` 投影与仅 proxy 可调的 `/proxy-peers`（仅 proxy 节点
     网络字段）；测试 embed/proxy `/sync` 均不含敏感字段、非 proxy 调 `/proxy-peers` 被拒。
2. **mgr 分配 ID 与 join/SDK 文件**
   - SQLite 事务分配 embed ID、`joinResponse.NodeIndex`、`internal/join` 写 `node-id`、
      `pkg/embed` 读取 `NodeIDFile`/同目录文件；重试/冲突测试；`internal/app/mgr/join.go`
      `--index` 默认 0，embed 不带 index 自动分配。
3. **节点间字节流**
   - `FlagNodeCall`、`ListenNode`/`DialNode`、`NodeConn`、目标 dispatch/网关回调、代理跳过
     外部会话统计；实现 §5.1 的 `0x00/0x01` OPEN 后握手、裸字节语义、§5.2 第一跳来源校验、
     代理失败不发 TypeRst；测试并发/无监听/队列满/断链/伪造来源/普通与网关 embed。
4. **SDK 查询与文档**
   - `controlclient` 节点目录调用、`Node.GetEmbedList`；README/配置/系统说明和能力目录文档；
     真实本地栈验证和 `make verify`/race。

验收必须覆盖：用户文档与当前示例与能力目录一致；embed 注册 tag_list/description；
mgr 自动分配 ID 且重启后稳定；`get_embed_list` 与节点 `/sync`/`/proxy-peers` 的投影边界符合
§3.2/§6.1；`DialNode` 只凭目标 node ID 在普通 embed 与网关 embed 间完成字节流；无监听器、
队列满、无路由和伪造 SrcNode 均失败；现有服务/网关/流量/会话功能回归通过。
