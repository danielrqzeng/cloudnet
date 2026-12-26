# CloudNet 系统说明：节点、拓扑、流量、会话

> 本文面向使用和运维 CloudNet 的人，解释 mgr 页面上四类数据是什么意思、从哪里来、字段如何读，以及它们之间的关系。当前只有 mgr、proxy、embed 三种节点；历史上的 **endpoint 已移除**，本文不使用 endpoint 概念。源码级细节分别见[配置方式](configuration.md)、[拓扑页](mgr-topology.md)、[节点下线与流量](mgr-operations.md)、[逐会话遥测](session-telemetry.md)、[会话统计](session-metrics.md)。

## 一分钟总览

CloudNet 是一个覆盖网络：

- **mgr** 是控制面：管理节点、配置、下线，保存拓扑/流量/会话的权威记录并展示，不转发业务数据，也不参与选路。节点只通过 mgr 同步控制面，不直连中心数据库。
- **proxy** 是中继：维护 EdgeLink，在邻居之间转发业务流，测量有向链路并按权重选下一跳。
- **embed** 是嵌在业务进程里的 SDK：既是“服务”节点（业务能力所在处），也可以在具备网外能力时成为“网关”（接受外部连接、把流量送入覆盖网络）。

```text
CloudNet
├── 节点 Node
│   ├── 谁在集群里、是什么角色
│   ├── 注册信息：名字、数值 ID、地址、能力声明
│   └── 配置：mgr/proxy 用 YAML，embed 用 SDK 配置
├── 拓扑 Topology
│   ├── 节点之间的有向链路测量：RTT、丢包、抖动、代价
│   ├── 谁探测、谁发布、过期后如何删除
│   └── proxy 用它选路；mgr 用它展示
├── 流量 Traffic
│   ├── 节点本地视角的 5 分钟字节/包计数
│   ├── 节点 × 方向 × 直接邻居（from/to）
│   └── 用来观察哪一跳、哪个邻居在承担流量
└── 会话 Session
    ├── 一次外部 TCP 连接或 UDP 流对应的业务会话
    ├── SessionID、入口网关、目标服务、路径
    ├── 逐方向记录：本节点看到的包/字节 + 5 秒稳定性样本
    └── 里程碑：进入、转发、完成、上报、展示
```

### 一条业务流经过什么

```mermaid
flowchart LR
    C["外部客户端"] -->|"TCP / HTTP / UDP"| G["embed 网关<br/>externalTraffic + Listen"]
    G -->|"EdgeLink / OPEN"| P1["proxy<br/>首跳 + 选路"]
    P1 -->|"源路由 / 后续 proxy"| P2["proxy（可选）"]
    P1 -->|"OPEN"| S["embed 服务 / 目标<br/>internal 应用"]
    P2 -->|"OPEN"| S
    S -.->|"目标上报路径 / 延迟"| G
    M["mgr<br/>控制面 + 观测"] -.->|"HTTPS 短轮询 / 云网提示"| G
    M -.->|"HTTPS 短轮询 / 云网提示"| P1
    M -.->|"同步"| S
    subgraph CP["mgr 控制面"]
        N["SQLite：节点身份/配置/命令/统计"]
        R["Redis：在线节点 / presence / 拓扑边"]
    end
    G -.->|"节点快照/配置/拓扑/流量/会话"| CP
    P1 -.->|"节点快照/配置/拓扑/流量/会话"| CP
    S -.->|"节点快照/配置/拓扑/流量/会话"| CP
    CP --> M
```

注意：

- 拓扑、流量、会话是**三套独立观测数据**：探测流量不计入业务流量；拓扑 RTT 不是会话 TP 延迟；流量桶不等于会话包数。
- 网关**不会自动绑定**外部端口。只有业务通过 embed 的 `Listen` 申请到一个监听的 lease 后，网关才会按那份服务声明创建监听器。
- `mgr` 的地址和 `mgr` 自身的节点注册不是数据面依赖。proxy 选路、网关转发都不经过 mgr。

---

# 一、节点（Node）

## 1. 节点类型、ID 与角色

| 类型 | 数值 ID 区间 | 定位 | 数据面角色 | 配置方式 |
| --- | --- | --- | --- | --- |
| `embed` | `1–299` | 业务进程内嵌 SDK | **服务**节点；具备 `externalTraffic` 时可为**网关**，通过 EdgeLink 连接 proxy、接受反向入口或发起出口 | `embed.Config`（Go SDK） |
| `proxy` | `300–399` | 独立进程 | 中继、探测、源路由第一跳、转发业务流 | YAML |
| `mgr` | `400–499` | 独立进程 | 管理面；页面/API、拓扑/流量/会话展示、下线操作 | YAML |

- 数值 ID 是路由和控制面记录的 `index`；`nodeID: 0` 表示“未配置”。proxy/embed/mgr 在启动时按自己的类型校验 ID 区间。
- 节点还有一个可读名称 `nodeName`/`Name`（控制面记录和界面都使用它）。proxy/mgr 未配置名称时按类型生成；embed 未配置 `Name` 时回退为 `embed-<SelfNodeID>`。
- 同一节点名不能被不同 ID/类型的节点占用，启动会失败。
- `mgr` 的 `nodeID` 为 `0` 时不注册；proxy 需要有效 ID；embed 有自己的 `SelfNodeID` 校验与 UDP/TCP 能力限制。

## 2. 服务与网关：术语不是两套节点

当前界面把 embed 的能力分成两个可重叠的角色：

- **服务（service）**：提供业务应用的 embed。所有 `embed` 都可被视为“服务”节点；节点页的“服务”列为“是”。
- **网关（gateway）**：承担网外流量的 embed。`externalTraffic` 中声明了 `mode: listen` 的能力，或者声明了 `internalTraffic`/`access` 时，节点页的“网关”列显示为“是”。节点页的标签会写成 `embed · 服务 · 网关`、`embed · 网关` 或 `embed · 服务`。

`externalTraffic` 的 `mode` 区分“声明”和“实际监听”：

| `mode` | 含义 | 是否启动网关 | 是否绑定外部端口 |
| --- | --- | --- | --- |
| `listen`（省略时默认，兼容旧配置） | 本节点可成为网关，能承接 `LISTEN` 并创建监听器 | 是，有网外能力声明时 | 启动时不绑定；`Listen` 租约成功后才绑定 |
| `capability` | 只声明“这里提供一个网外服务能力”，供其他 embed 发现和使用 | 否 | 否 |

> 一个节点可以同时声明多条 `externalTraffic`，其中既有 `capability` 也有 `listen`。它仍然是网关，同时该节点还带有“服务”标记。

**拓扑页用的是更窄的角色规则**：只看 `externalTraffic`。

- 有任意 `mode: listen` → 拓扑网关列；
- 只有 `mode: capability` → 拓扑服务列；
- 没有任何 `externalTraffic` → 即使有 `internalTraffic`，也不在拓扑图显示（但节点页仍可能出现并显示“网关”）。

这与节点页的“网关”列（`IsGateway` 还考虑 `access`）不完全相同，排障时不要把两个位置的标签混为一谈。

## 3. 节点注册与属性

proxy、mgr 和 embed 都通过 mgr 控制面注册：

```text
SQLite nodes 表：持久身份（名称、ID、类型、cert_serial）；供控制 token 鉴权、join/ID 分配和吊销
Redis 在线目录：sorted set `cloudnet:nodes` 索引节点 ID；`cloudnet:node:<id>` 保存完整在线注册信息，TTL 45 秒
Redis 拓扑边：sorted set `cloudnet:topology:edges` 索引有向边；边 key 按 TTL 过期
```

节点通过控制 token 短轮询同步（默认 10 秒）写入在线注册和拓扑边，并刷新 TTL。节点崩溃后约 45 秒从在线目录、拓扑和 `GetEmbedList` 中消失；SQLite 只保留身份、token/证书和审计数据，便于重新 join、鉴权和吊销。Redis 清空后下一次同步会重建在线节点和拓扑边。所有枚举都走 sorted set + 批量读取，不使用 `SCAN`。

一条节点注册记录（`model.NodeRegistration`）的字段：

| 字段 | 含义 | 来源/说明 |
| --- | --- | --- |
| `id` | 可读节点名 | 控制面记录的名称；不是数值 ID |
| `index` | 数值节点 ID | 路由、拓扑、流量、会话中的节点编号 |
| `type` | `mgr` / `proxy` / `embed` | 角色；embed 不能伪装成 proxy |
| `region` | 地域，如 `hkg` | proxy/mgr 由配置注入；embed 由 `embed.Config.Region` 声明 |
| `description` | 节点说明 | embed 目录字段，最长 256 字符，发现与页面展示 |
| `tags` | 业务标签列表 | embed 目录字段；最多 32 项、每项 64 字符；仅供发现，不参与路由或准入 |
| `external_ip` / `internal_ip` | 公网/内网 IP | proxy/mgr 用于生成拨号地址；embed 不填写 |
| `inner.scheme` | 底层传输：`quic` / `tcp` / `ws` | 节点实际使用的拨号协议 |
| `inner.external_addr` / `inner.internal_addr` | 供其他节点拨号的地址 | 用 IP + 对应 `internalTraffic` 端口推导；通配地址不发布 |
| `inner.ws_external_addr` / `inner.ws_internal_addr` | WebSocket 地址（可选） | 配置了 ws 时出现 |
| `service[]` | 网外服务/能力声明 | 由 `cloudnet.externalTraffic` 映射；不要与“是否真正监听”混淆 |
| `access[]` | 网中访问能力声明 | 由 `cloudnet.internalTraffic` 映射；描述其他节点怎样连本节点 |

管理页面在节点表上的额外字段：

- `registered`：是否有注册记录；
- `synthetic`：只有拓扑边、没有注册记录时，用 ID 推断出的临时节点；
- `gateway`：节点页用的网关标记；
- `service`：是否为 embed 服务节点。

### 节点注册元数据示例

```yaml
nodeID: ${CLOUDNET_NODE_ID}
nodeName: "${CLOUDNET_NODE_NAME}"
nodeType: "${CLOUDNET_NODE_TYPE}"     # proxy 或 mgr；embed 用 SDK
region: "${CLOUDNET_REGION}"
externalIP: "${CLOUDNET_EXTERNAL_IP}"
internalIP: "${CLOUDNET_INTERNAL_IP}"
```

YAML 中所有 `${ENV}` 会在解析前展开。除 `CLOUDNET_NODE_ID` 外，其余变量为空是合法的。`cloudnet.externalTraffic`/`internalTraffic` 直接写在 YAML，不走环境变量。

embed 没有 YAML，配置来自 `embed.Config`。主要字段：

| 字段 | 含义 |
| --- | --- |
| `SelfNodeID` | embed 自己的节点 ID（`Listen` 的 owner、帧的源节点） |
| `Name` | 注册名称；为空时 `embed-<SelfNodeID>` |
| `Description` / `Tags` / `Region` | 业务目录字段，供 `GetEmbedList` 发现 |
| `NodeIDFile` | mgr join 分配 embed ID 后写出的节点 ID 文件 |
| `GatewayNodeID` | `Listen`/`Connect` 请求要访问的入口网关节点 ID |
| `NodeID` | `Dial` 调用的目标节点 ID（注意与 `SelfNodeID` 不同） |
| `ExternalTraffic` | 本 embed 声明的网外能力（`mode` 在这里配置） |
| `InternalTraffic` | 本 embed 的网中访问能力 |
| `EgressPolicy` | 网关 `CONNECT` 出口白/黑名单（IP/CIDR/IP:port/CIDR:port；deny 优先；allow 为空不限制） |
| `ProxyIngress` / `ProxyIngresses` | 可选的首跳代理回退地址；配置 `ManagerURL` 后会在 sync 中自动发现在线 proxy |
| `ProxyTransport` | `quic`（默认）/ `tcp` / `ws` |
| `TLSClient` | 连接 proxy 的 mTLS 配置 |
| `ManagerURL` / `ControlTokenFile` / `StateDB` | mgr 控制面地址、join 签发的节点控制 token、节点本地 SQLite 快照与统计 outbox；sync 同时下发在线 proxy 列表 |
| `ProbeInterval` | 对 proxy 的探测间隔；0 用内置默认（30 秒） |
| `Telemetry` / `TelemetryDB` / `ManagerURL` | 逐会话记录、本地 SQLite、上报管理面的地址 |
| `SessionIDGenerator` | 自定义业务 SessionID；返回 0 时使用默认生成器 |

### 业务能力发现与节点间调用

`externalTraffic` 描述的是**网络能力**（协议、端口、`mode`），不是业务能力。
embed 的业务能力用节点级 `tags` 和 `description` 表达，例如 TTS/ASR/SIP；
CloudNet 不解释这些字符串。

- `Node.GetEmbedList(ctx)` 只返回当前在线的 embed（Redis 在线目录）的名称、描述、地域、
  业务标签和脱敏在线拓扑；离线节点不再返回（无 `online:false` 条目）；也可由节点 token 调用
  `POST /cloudnet/node/api/v1/embeds/list`，管理页调用
  `POST /cloudnet/mgr/api/v1/embeds/list`。选择目标由调用方自行完成，不做“最近节点”等自动选择。
- `Node.ListenNode()` / `Node.DialNode(ctx, targetNodeID)` 在两个 embed 之间建立不透明字节流。
  调用方只提供目标节点 ID 和数据；不传 service、port、protocol，也不关心目标内部如何实现业务。
  业务协议由两个 embed 自行约定，CloudNet 只经节点 EdgeLink 和 proxy 转发字节。
- 控制面 `join --type embed --index 0`（或不传 `--index`）由 mgr 分配 1–299 的稳定 ID；join 将分配结果写入状态目录的 `node-id`，SDK 可由 `NodeIDFile`/`SelfNodeID` 读取。
- `tags` 只用于节点目录发现，不参与任何路由、过滤或准入逻辑。

## 4. 网外能力：`externalTraffic`

`externalTraffic` 每一项就是注册记录里的 `service` 项：

```yaml
cloudnet:
  externalTraffic:
    - id: "http-8445"
      protocol: "http"      # tcp / udp / http
      direction: "in"       # in / out / both
      mode: "capability"    # listen 或 capability；省略为 listen
      ports:
        - start: 8445
          end: 8445
```

| 属性 | 含义 |
| --- | --- |
| `id` | 同一网关内稳定且唯一的能力标识；lease、`CONNECT`、日志、会话记录使用它 |
| `protocol` | 业务协议：`tcp`、`udp` 或 `http`。`http` 是能力声明，不是本机启动了一个 HTTP 反向代理 |
| `direction` | `in`=允许 embed 申请监听；`out`=允许网关连接指定远端目标；`both`=两者 |
| `mode` | `listen`=有资格作为网关承接 `LISTEN`；`capability`=只声明，不启动网关、不监听。省略按 `listen` |
| `ports` | 闭区间列表；`in`/`both` 时是本地监听端口，`out` 时是本地出口源端口范围；`{start,end}` 会逐个展开 |
| `bindIP` | 仅本机使用的绑定地址，**不上报到控制面**。`in`/`both` 的监听地址；省略默认 `0.0.0.0`；`out` 时是出口源地址，省略由系统选择 |

`externalTraffic` 中的远端目标地址和端口不在这里固定：业务通过 `CONNECT` 请求指定，网关用 `egressPolicy` 校验。`in` 能力在配置阶段只声明，**不是**启动就占用端口；只有 embed 发 `LISTEN` 并拿到 lease，才真正绑定。

## 5. 网中能力：`internalTraffic`

`internalTraffic` 映射为注册记录里的 `access`，描述 CloudNet 节点之间如何连入/连出：

```yaml
cloudnet:
  internalTraffic:
    - protocol: "quic"     # tcp / quic / ws；udp 仅作为业务会话声明，不是网中监听器
      direction: "in"      # in / out / both
      bindIP: "127.0.0.1"  # 仅本机监听，不上报控制面
      ports:
        - start: 18020
          end: 18022      # 闭区间，三个端口都绑定
```

- `in`：允许其他节点连入，必须声明 `ports`，**实际启动监听器**。
- `out`：本节点主动连出，不启动监听，`bindIP` 必须为空，`ports` 可省略。
- `both`：既允许连入也允许连出，会启动监听器。
- 端口是闭区间且全部展开；TCP/WS 的网中监听由 proxy 提供，QUIC 使用自定义 `cloudnet/1` ALPN，不是 HTTP/3。
- `udp` 当前是业务会话能力，不是独立的网中监听协议；UDP 数据经 EdgeLink 成帧传输。
- `bindIP` 只影响本机绑定，**不会上报**到控制面；其他节点根据 `externalIP`/`internalIP`、`inner.scheme` 和端口推导候选地址。通配地址不发布可拨号地址。

---

# 二、拓扑（Topology）

## 1. 拓扑是什么

拓扑是**节点两两之间的有向链路测量**，不是“当前所有 TCP 连接”的实时连接表。每个节点探测自己与直接对端的链路，并只发布**从自己出发**的边：

```text
/cloudnet/topology/matrix/{from}/{to}
```

一条边（一个 JSON 值）：

```json
{
  "rtt_ms": 1.24,
  "loss": 0,
  "jitter": 0.18,
  "cost": 0,
  "updated": 1766000000123456789
}
```

| 属性 | 单位/范围 | 含义 |
| --- | --- | --- |
| `rtt_ms` | 毫秒 | 本节点观察到的往返时延；探测失败可写 0 |
| `loss` | 0–1 | 丢包比例；`1` 表示这一轮方向探测失败 |
| `jitter` | 毫秒 | 时延抖动估计 |
| `cost` | 策略代价 | 供选路权重使用的人工/策略代价，默认为 0 |
| `updated` | Unix 纳秒 | 最近一次更新时间；用于展示和兜底判断 |

## 2. 谁测量、谁发布、谁使用

1. 已经建立 EdgeLink 的节点在自己的链路上开逻辑流发送 **PING/PONG**，不新建网络连接，也不把探测当成业务流量计入流量桶。
2. 每个节点只写 `from=<自己>` 的有向边。对端可以独立发布反方向边，因此链路通常成对出现，但不是强制；
3. 节点把边随控制面同步上传，mgr 存入 Redis 并设置 **有效期 = 3 × 探测间隔**。节点每个探测周期刷新；正常退出会尽快清理；进程崩溃后由 mgr 的 TTL 兜底过期；
4. 需要选路的 **proxy** 从 mgr 同步有向边，重建本地图；**mgr 不是数据面依赖**，只聚合展示；mgr/Redis 临时不可用时 proxy 使用已同步的路由和本地探测；
5. proxy 选下一跳时按权重：

```text
Weight = RTTms + Loss × 1000 + Jitter × 0.5 + Cost
```

draining 的节点会被排除。当前普通业务流的后续路径由首跳 proxy 计算源路由，**网关不逐跳选路**。

### 探测失败与链路恢复

- 每条 EdgeLink 的探测周期跟随 `ProbeInterval`（默认 30 秒，可由 mgr 热更新）；探测失败只清理自己持有的 EdgeLink。如果同一 peer 已经建立了新链路，旧探测不会删除或关闭新链路。
- proxy 收到同节点新的 Hello、清理旧会话或 drain 时会取消旧链路的探测，避免旧的 `loss=1` 持续覆盖新链路的测量。
- embed 控制调用最多等待 5 秒；超时会关闭控制流并清除当前可疑 EdgeLink。listener 续租连续失败 3 次或收到 `lease_not_found` 时会关闭本地 listener，应用重新 `Listen` 即可恢复。

## 3. 路由属性与选路关系

- `from`/`to` 是数值节点 ID。一个边只有在两端都可达时才在这两端有意义；没有对端边时，图中只显示存在的那一侧。
- 路由是**有向**的：A→B 和 B→A 可以有不同的 RTT/loss，最优下一跳也可以不同。
- 拓扑是“测量 + 策略”的结果，不代表固定的物理连接；节点增减、链路故障、租约过期都会让它变化。
- 网关是业务的入口/出口，但监控页不会把网关画成“中继续航”；真正的中继选路在 proxy。

## 4. mgr 拓扑页怎么读

- 页面读取 mgr 控制面中的在线节点与 per-edge 拓扑，并不是所有节点都显示。当前只画 **embed 服务（capability-only）→ proxy → embed 网关（listen）** 三列中的节点，按列分组；没有外部能力声明的普通 embed，以及 mgr 自身，不在这个图里显示。节点上只显示数值 ID，完整信息在节点表和右侧链路明细里。
- 每对节点之间**只画一条线**；每个方向有一个 RTT 数字，靠近发出方向的一端，数字颜色跟随发出节点的类型（embed/服务/网关为暖色系，proxy 为蓝色系，mgr 为紫色系）。图上不画箭头；`100%` 丢包的失败方向不显示 RTT，但 API 仍返回该边。
- 点击节点会高亮与它相连的连线；同组/其它邻居在节点下方的小框显示，便于看局部的入/出关系。
- 右侧“链路明细”列出图中的每条有向边：from、to、RTT、丢包；`POST /cloudnet/mgr/api/v1/topology/get` 返回 JSON，`POST /cloudnet/mgr/api/v1/topology/markdown`（以及页面的复制/下载按钮）返回同一图的 Mermaid Markdown。两个接口都使用统一 JSON 信封。失败边在 JSON 中保留，在默认图上过滤。
- 节点有注册记录时使用注册的类型；只有边没有注册记录时，按 ID 区间推断类型（1–299 embed、300–399 proxy、400–499 mgr）并生成合成节点。
- 节点离线（presence 过期）后，其拓扑节点和关联边不再出现在拓扑图和选路中。

## 5. 拓扑的用途与边界

- **用途**：选路、排查高 RTT/丢包、判断节点是否可达、观察网关与 proxy 的连通关系。
- **不是**：不是 TCP 连接表；不是业务流量大小（那是流量）；不是单次会话的延迟（那是会话 TP/样本）；节点探测仍在本机进行，mgr 只负责汇总同步和过期，mgr 故障不影响已建立数据面。

---

# 三、流量（Traffic）

## 1. 流量桶记录什么

每个 proxy/网关进程内有内存收集器，每 **5 分钟** flush 一次到节点 SQLite outbox，再通过控制面同步上传给 mgr：

```text
控制面记录：{prefix}/traffic/{node}/{bucket}/{direction}/{from}/{to}
值：{"packets": N, "bytes": M}
```

| 属性 | 含义 |
| --- | --- |
| `node` | 记录这个桶的本地节点（proxy 或 embed 网关/服务节点） |
| `bucket` | UTC Unix 秒向下取整到 300 秒，例如 10:00–10:05 |
| `direction` | 节点本地视角：`in` = `from -> node`，`out` = `node -> to` |
| `from` / `to` | **直接邻居**节点 ID（不是端到端源/目的）；网关的例子见下 |
| `packets` | 业务流桥接 I/O 的次数近似值；不是链路层以太网包数，也不是 HTTP 请求数 |
| `bytes` | 实际搬运的 payload 字节，不含 CloudNet/mTLS 封装；不是物理网卡字节数 |

> `from`/`to` 是直接邻居。网关通过 EdgeLink 接入哪个 proxy，就记录哪个 proxy；**不会记录 lease 的 embed owner 或外部客户端**。因此网关的 flow 可以没有 `embed → 网关` 的本地流量项。

### 一次请求的流量记录示例

外部客户端 → 网关 200 → 首跳 proxy 300 → 目标 embed 201：

- proxy 300 会按本地的直接邻居分别记录进入/离开它的字节（in/out）；
- 网关 200 记录与 proxy 300 之间的外部入口流量；
- 目标 embed 201 记录与 proxy 300 之间的应用侧流量；
- 同一份数据会在路径上多个节点、甚至链路两端各记一份。**不要把所有节点求和当作端到端唯一流量或账单**。

方向是“本节点到直接邻居”的本地视角，不是浏览器到服务的端到端方向；会话记录里的入/出方向是另一套字段（见第四节）。

## 2. 采集与保存

- 每个 proxy/网关独立采集；断网时暂存在本机 SQLite outbox，恢复后重试上传，不因 mgr/Redis 临时不可用而丢桶。
- 只统计业务数据（成功建立业务流后的读写），探测、控制帧和建立失败的尝试不计入流量桶。
- mgr 的 SQLite 保存统计；原始记录按保留策略清理。页面热力图展示最近 7 天的逐小时数据，历史数据通过 mgr API 查询。
- bucket 按 UTC 秒切割，页面可按请求的 IANA 时区显示；时区只影响显示和按天聚合，不改变 bucket 本身。
- 上传失败时节点保留 outbox，后续重试；这期间页面看到的是“尚未同步”的旧值（通常是最近一次 flush 之前）。

## 3. 流量页怎么读

`/cloudnet/mgr/traffic` 的层级：

1. **最近 7 天 × 24 小时热力图**：每格是一天中的一个小时，可切换 总量/入站/出站；
2. 点击某个小时，进入该小时的 **12 个 5 分钟桶**；高亮当前选中的桶；
3. **流向矩阵**：显示所选小时的 Top 8 有向流向（`from → to`），可按字节/包量切换、按节点筛选；只累加源节点 `direction=out` 的行，一跳不重复计数；矩阵中选中的 5 分钟桶整行高亮，点击格子也能切换选中桶；
4. **节点流量柱图**：跟随选中的 5 分钟桶，按节点显示入站与出站，分别有字节和包数两份柱图；没有流量的节点不显示；
5. **节点/邻居明细**和节点流量面板：可单独选择节点与时间窗，查看该节点的上游邻居（入站）和下游邻居（出站）；节点流量面板从拓扑页移到了流量页，拓扑页只保留链路图。

## 4. 用途与限制

- **用途**：回答“这个节点/这一跳在什么时间搬了多少流量”“哪个邻居贡献最多”“外部入口是否在进入覆盖网络”。
- **不适合**：端到端计费/精确去重、HTTP 请求统计、TCP 重传分析。它没有 SessionID、协议、外部客户端地址这些维度。
- 包数是 I/O 分块/数据报计数，和会话的 `packets`、网卡抓包的包数都可能不同；字节是 payload，不含封装开销。
- 同一流量在路径上重复出现是设计使然（本地视角、无全局去重）；要看单次请求请用第四节会话记录。

---

# 四、会话（Session）

## 1. 会话是什么

这里的 Session 是**应用传输层的一次连接/数据流**，不是“一个 HTTP 请求”的同义词：

- 外部客户端经 embed 网关建立的一条 TCP 连接，或一组 UDP 数据报对应的流，通常对应一个 SessionID；
- 浏览器发起的 `/test` 若同时触发 `/favicon.ico`，浏览器会开另一条连接，从而产生**两个** SessionID；`curl` 只请求一个 URL 时通常只产生一个；
- HTTP keep-alive 上的多个请求可以复用同一条 TCP 连接，因此仍是一个 Session；
- SIP 与 RTP 属于不同的会话，把 SIP Call-ID 映射成业务 SessionID 是上层应用的责任；
- 同一物理机器直连时路径可能少于三个节点；当前会话遥测覆盖的是 **embed 网关的 `externalTraffic` 入站 TCP/UDP**；`DialVia` / `DialPacketVia` 发起的方向性出口会话暂不在这套逐会话遥测中。

## 2. SessionID 如何产生

- SessionID 是非零 `uint64`；跨节点传播同一个值。
- 默认由**入口网关**在接受外部连接/收到 UDP 首包时生成：

```text
SessionID = (nodeID << 48) | random48
```

入口网关的 `nodeID` 左移 48 位，低 48 位使用随机数，因此 `nodeID` 需要不超过 65535（当前 ID 区间满足）；同一节点生成的 ID 在同一时间空间内保持唯一。

- `embed.Config.SessionIDGenerator` 可自定义生成器；返回 0 时回退到默认值。`SessionIDInfo` 包含入口网关看到的节点/协议/远端/时间信息（以 SDK 定义为准）。
- 目标节点不会给会话重新编号；`SessionID` 用于把不同节点上的方向记录、路径和统计串起来。
- API 返回的 `session_id` 是字符串，避免浏览器对 53 位以上整数丢精度；内部存储和上报仍是数字。

## 3. 两条方向记录

一次外部会话通常有两条独立记录，由两个不同节点各自写入：

| 记录 | 写入者（`node_id`） | 方向 | 记录/计数 | 路径 `nodes` |
| --- | --- | --- | --- | --- |
| `out` | 入口网关 | 目标 → 外部（回给客户端的部分） | 网关写入外部连接的包/字节；网关侧延迟观测 | 目标上报路径后更新为 `目标 → … → 网关` |
| `in` | 目标 embed | 外部 → 目标（应用读到的部分） | 目标应用从流/数据报读取的包/字节；目标侧延迟观测 | 入口 → … → 目标 |

- 两条记录共享 `SessionID`；`in` 和 `out` 都有 `gateway_node_id`、`target_node_id`、`protocol`、`capability_id`、`port`、`remote`、`start/end` 等字段。
- 网关在收到目标上报前先建立 `out` 记录；目标侧完成后通过控制消息上报路径和延迟桶，网关再把 `out.nodes` 更新为回包方向。目标侧完成 `in` 记录。
- 记录不是“一份会话两个节点必须同时存在”的强制约束：网关崩溃或上报失败时可能只有一侧或缺失一侧；管理页面把能合并的记录按 SessionID 合并，缺失方向仍能显示，不补造 0 以外的事实。
- 记录字段（`sessiontelemetry.Record`）：

| 字段 | 说明 |
| --- | --- |
| `session_id` | 业务会话 ID |
| `node_id` | 写这条方向记录的节点（out=网关，in=目标） |
| `direction` | `in` / `out` |
| `gateway_node_id` | 入口网关 |
| `target_node_id` | 目标 embed |
| `protocol` / `capability_id` / `port` | 外部入口的协议、服务能力 ID、监听端口 |
| `remote` | 入口网关看到的外部远端地址（TCP 客户端或 UDP 来源） |
| `start` / `end` | Unix 秒；`end=0` 表示尚未结束 |
| `nodes` | 经过的节点路径 |
| `packets` / `bytes` | 该方向记录的包数/字节数 |
| `latency` | 延迟直方图（每应用块/数据报） |
| `samples` | 5 秒稳定性样本 |
| `revision` | 记录版本，用于存储/上报合并 |

## 4. 延迟与 5 秒稳定性样本

- **延迟直方图**：每个应用读写块/UDP 数据报测一次，固定上界（毫秒）：
  `0.1 / 0.25 / 0.5 / 1 / 2 / 5 / 10 / 20 / 50 / 100 / 200 / 500 / 1000 / 2000 / 5000`。
  查询返回 TP50 / TP75 / TP90 / TP99；当前**不做** TCP 网络包级重传统计。
- **5 秒样本**：每条方向记录每 5 秒生成 `{at, packets, bytes}` 增量，最多保留最近 720 个（约 1 小时）。没有流量的 5 秒也会生成 0 样本，这样稳定性图能看到空洞；会话结束时会补上最后一段不足 5 秒的有流量增量。
- 样本和 TP 是按“方向记录”的；页面上的入向/出向分别是目标侧和网关侧观察，不要把它们当作同一条物理链路的双向抓包。

## 5. 存储、上报与展示

- **节点本地**：SQLite 表 `session_directions`，主键 `(node_id, session_id, direction)`；旧 `session_details` 不读不写。本地保留约 7 天。
- **管理面**：网关完成后定期把已完成记录上报到 mgr，mgr 用自己的 SQLite 建立索引并保留约 7 天；上报失败会重试，记录在节点本地至少保留到上报确认。查询数据来自管理面索引，不直接跨节点读取 SQLite。
- **接口**：`POST /cloudnet/mgr/api/v1/sessions/list` 支持筛选；`POST /cloudnet/mgr/api/v1/sessions/nodes` 是节点统计；`POST /cloudnet/mgr/api/v1/sessions/get` 按 SessionID 获取方向记录。查询参数放在请求信封的 `data` 对象中。`/cloudnet/mgr/sessions` 页面同时显示：
  1. 5 分钟桶会话统计（见下）；
  2. 节点会话柱图（产生/处理）；
  3. 已完成会话列表（入向/出向包与字节、路径、服务/端口等）；
  4. 选中会话的详情：方向记录、路径、TP 与 5 秒稳定性。
- **列表只显示已结束的会话**；进行中的会话在 `end=0` 时不进入“会话记录”列表，等关闭后才完整出现。

## 6. 会话统计（5 分钟桶）

会话统计是入口网关另外写入控制面的聚合数据，不是逐会话遥测：

```text
{prefix}/stat/{bucket}/{nodeID}/session    {"created":N,"closed":M}
{prefix}/stat/{bucket}/{nodeID}/self       {"packets":N,"bytes":M}
{prefix}/stat/{bucket}/{nodeID}/external   {"packets":N,"bytes":M}
```

- `session`：会话创建/关闭**次数**；
- `self`：embed 服务产生并进入会话的包/字节（自生流量）；
- `external`：外部网络产生并进入会话的包/字节（网外流量）；每个字节只归入 self 或 external 之一，不按上下行重复；
- 归桶时间是**会话创建时间**：长会话后续流量和关闭也会回写创建时间的那个 5 分钟桶；
- 这些统计由入口网关/服务节点生成，经节点 outbox 上传到 mgr；proxy 不写；mgr 保存并按保留策略清理；
- `/cloudnet/mgr/sessions` 页面的节点会话柱图“产生”按入口网关，“处理”按目标 embed 统计，且只统计已完成会话；图表按 SessionID 去重，避免同一会话的两条方向记录被算两次。

## 7. 会话生命周期

```mermaid
sequenceDiagram
    participant C as 外部客户端
    participant G as 入口网关 embed
    participant P as proxy（可多跳）
    participant S as 目标 embed
    participant M as mgr

    Note over G: externalTraffic mode=listen，业务已 Listen 并获得端口 lease
    C->>G: TCP 连接 / UDP 首包
    G->>G: 生成 SessionID，建立 out 方向记录
    G->>P: OPEN + IngressMeta（lease、协议、远端、创建时间）
    P->>S: OPEN（源路由）
    S->>S: 接受监听，建立 in 方向记录；TCP 应用连接/UDP 流
    C->>G: 请求 → 流分块 → 目标应用
    S->>G: 响应 → 流分块 → 外部连接
    Note over G,S: 5 秒样本、延迟直方图、包/字节持续累积
    S->>S: 对端关闭 / UDP 60 秒空闲 → in 记录 Finish
    S-->>G: 关闭时上报目标侧路径 / 延迟桶
    G->>G: 合并上报，更新 out.nodes 为回包方向
    G->>G: 外部关闭/流结束 → out 记录 Finish
    G->>M: 完成后上报逐会话记录
    M->>M: 合并 in/out，更新已结束会话列表与详情
```

补充：

- TCP 的关闭由连接 FIN/EOF/RST 驱动；UDP 流在约 **60 秒**没有该流的数据报后超时结束（网关和目标侧各自计时）。
- `out` 记录也可能在外部连接已建立、目标尚未成功处理时结束/失败；失败尝试不会变成完整会话，页面不会补造成功数据。
- `SessionID` 只在一次会话内唯一；不要跨时间把它当成全局顺序号。
- 会话的入向/出向方向记录、5 秒样本、TP 直方图与流量桶是独立链路：同一次请求可能在多个地方有数字，但它们统计的边界不同，不能用其中一个去“校对”另一个。

---

# 五、四类数据的关系速查

| 问题 | 看哪个 | 关键字段 | 采集位置 | 变化方式 |
| --- | --- | --- | --- | --- |
| 集群里有哪些节点、它们声明了什么能力 | 节点 | `id`、`index`、`type`、`service[]`、`access[]` | 节点同步到 mgr Redis 在线目录；SQLite 保存持久身份 | 每次 sync 写入在线注册；Redis TTL/45 秒过期 |
| 哪些节点能作为网关、谁在监听 | 节点 + 拓扑 + 会话 | `externalTraffic[].mode`、`gateway/service`、拓扑角色 | 节点注册 / `Listen` lease 流程 | 配置变化、Listen/lease、drain |
| 节点间 RTT/丢包如何、谁被选作下一跳 | 拓扑 | `rtt_ms`、`loss`、`jitter`、`cost`、`from/to` | 各节点本机探测后随控制面上报 mgr/Redis | 每个探测周期；mgr TTL 过期 |
| 某节点某小时/5 分钟搬了多少字节、和哪个邻居 | 流量 | `node`、`bucket`、`direction`、`from/to`、`packets/bytes` | proxy/网关本地 collector → 节点 outbox → mgr SQLite | 每 5 分钟 flush；按保留策略清理 |
| 一次外部请求对应哪条会话、经过哪里、TP 多少 | 会话 | `session_id`、`gateway/target`、`protocol`、`nodes`、TP、5 秒样本 | 入口网关 + 目标 embed 的逐会话记录 | 会话结束上报；5 秒采样；7 天保留 |

## 常见误解

1. **“会话数 = HTTP 请求数”**：不成立。一次请求可能复用一条 TCP 连接，浏览器也可能为 `/favicon.ico` 等资源新建连接；会话按连接/UDP 流定义。
2. **“流量总量 = 所有节点流量之和”**：不成立。每条链路两端、路径中继节点都会从本地视角记录；这是排障/容量观察，不是端到端计费。
3. **“拓扑里的边就是实时 TCP 连接”**：不成立。拓扑是周期探测的有向 RTT/丢包测量，边通过租约清理；业务连接是会话。
4. **“mode: capability 也会监听”**：不会。`capability` 只是声明，不启动网关、不绑定外部端口；`listen` 也要等 `Listen` lease 成功才绑定。
5. **“会话 TP 就是网络 RTT”**：TP 是每个应用块/数据报的观测时延分位，不是拓扑探测的 RTT；二者采集点和统计对象不同。
6. **“流量包数 = 抓包软件数到的包数”**：不是。流量 `packets` 是桥接 I/O 次数近似值；会话 `packets` 是按数据块/数据报计数，且分别计入方向记录。
7. **“有 externalTraffic 就是网关”**：还要看 `mode` 与字段语义。`capability` 不是实际网关；节点页的“网关”标记还考虑 `internalTraffic`，拓扑页则只看 `externalTraffic` 的 `mode: listen`。

---

## 附：HTTP API 约定

- 所有 mgr 用户 API 都位于 `/cloudnet/mgr/api/v1/` 下且只接受 `POST`；节点控制/上报 API 位于 `/cloudnet/node/api/v1/` 下且只接受 `POST`。仅页面、静态资源、`/cloudnet/system/healthz` 和 `/cloudnet/system/readyz` 使用 `GET`。
- 请求体是 JSON 信封：`{"request_id":"...","time":<Unix毫秒>,"data":{...}}`。响应体是 `{"code":0,"msg":"","request_id":"...","time":<Unix毫秒>,"data":{...}}`；业务失败时 `code` 等于 HTTP 状态码、`msg` 给出原因、`data` 为 `{}`，并回显请求的 `request_id`。
- 页面使用 `/cloudnet/mgr/login` 登录；管理 API 可用登录 Cookie 或 `Authorization: Bearer <adminToken>`；节点用每个节点自己的 API Key；`join`/`renew` 使用各自的引导凭据，CRL 是公开的 `POST /cloudnet/node/api/v1/crl`，返回 `data.crl_pem`。
- 旧的 `/api/v1/...`、`/login`、`/`、`/assets/...`、`/healthz`、`/readyz` 路径已删除；不存在兼容路由。

## 附：相关入口

- 左侧导航：`/cloudnet/mgr/` 概况、`/cloudnet/mgr/config` 配置、`/cloudnet/mgr/nodes` 节点、`/cloudnet/mgr/topology` 拓扑、`/cloudnet/mgr/traffic` 流量、`/cloudnet/mgr/sessions` 会话
- 拓扑页面：`/cloudnet/mgr/topology`，JSON：`POST /cloudnet/mgr/api/v1/topology/get`，Markdown：`POST /cloudnet/mgr/api/v1/topology/markdown`
- 流量页面：`/cloudnet/mgr/traffic`，数据接口：`POST /cloudnet/mgr/api/v1/traffic/query`、`POST /cloudnet/mgr/api/v1/traffic/flow`
- 会话页面：`/cloudnet/mgr/sessions`，节点统计：`POST /cloudnet/mgr/api/v1/sessions/nodes`，逐会话：`POST /cloudnet/mgr/api/v1/sessions/list` 与 `sessions/get`
- 配置字段权威说明：[configuration.md](configuration.md)
- 下线与流量统计：[mgr-operations.md](mgr-operations.md)
- 逐会话字段/API：[session-telemetry.md](session-telemetry.md)
- Embed 业务能力发现与节点间调用：[embed-discovery.md](embed-discovery.md)
- 拓扑页与 Mermaid：[mgr-topology.md](mgr-topology.md)
