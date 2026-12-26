# CloudNet

跨云覆盖网络（应用层 mesh）：把分布在各云的节点连成一张网中网，业务以**服务名**互相访问，不关心 IP、云区域与 NAT。

当前状态：**控制面已迁移到 mgr SQLite/Redis + 节点短轮询；数据面、embed 网关和观测能力可本地跑通。**

> 当前 mgr/proxy 两个常驻进程的启动入口只有配置文件参数（YAML，`--config`/`--config-file`/`-c`）；embed 网关通过 `embed.Config` 配置。旧的启动 flag 已移除。配置由 viper 加载，格式见 [配置方式](docs/configuration.md)。

## 快速开始

要求：Go 1.24+。

```bash
make build
# 产物：
# bin/cloudnet-mgr
# bin/cloudnet-proxy

make demo            # 输出 hello：client → proxy A → proxy B → echo
make demo-reliable   # 输出 hello：可靠会话 + 逐跳 mTLS
```

`make demo` 是进程内最小链路；`make demo-reliable` 运行可靠会话 smoke test；[examples/embed](examples/embed/main.go) 可建立 `DialSession`。

生产/长期运行时以配置文件为主：

```bash
cloudnet-mgr      --config configs/mgr.yaml
cloudnet-proxy    --config configs/proxy.yaml
```

配置文件使用 lowerCamelCase 键，由 viper 读取并支持 `${ENV}` 环境变量渲染；两个常驻进程的启动参数只有 `-c/--config/--config-file`，其余设置全部来自 YAML。详见 [配置方式](docs/configuration.md)。

完整验证：

```bash
make verify          # lint + test + build + 两个 demo
make race
```

单 mgr 部署见 [单 mgr Runbook](docs/deploy-single-mgr.md)；本机 + 云服务器手工验证见 [远程验证](docs/remote-validation.md)。

## 文档

- [系统说明：节点、拓扑、流量、会话](docs/system-guide.md)
- [系统设计文档](docs/superpowers/specs/2026-10-21-cloudnet-design.md)
- [M0 实现计划](docs/superpowers/plans/2026-10-28-cloudnet-m0.md)
- [mgr 拓扑页与 Mermaid 输出](docs/mgr-topology.md)
- [mgr 节点下线与流量统计](docs/mgr-operations.md)
- [逐会话遥测与会话 ID](docs/session-telemetry.md)

## 设计要点

| 组件 | 角色 |
| --- | --- |
| mgr | 控制面：SQLite 保存节点持久身份/token/证书序列号、join token、配置/命令/统计；Redis 保存在线节点目录（sorted set，TTL 45s）、presence、拓扑边；提供入网、鉴权、Web/API |
| 节点控制面 | proxy/embed 通过 mgr HTTPS 短轮询同步；节点本地 SQLite 保存 outbox；mgr 可选通过云网发轻量刷新提示 |
| proxy | 数据面：TCP/QUIC/WS mesh、中继、探测、源路由 |
| embed | SDK + 进程内网关：externalTraffic/internalTraffic 声明入口/出口能力，按需监听或以服务名收发 |

三条核心判断：

1. 控制面不暴露中心数据库：节点只连 mgr HTTPS，Redis 只给 mgr 使用；
2. 节点心跳、配置、命令和 per-edge 探测由节点短轮询同步；mgr SQLite 保存权威持久记录，Redis 仅存可重建的在线节点目录/presence/拓扑边（枚举走 sorted set，不用 SCAN）；
3. 拓扑快照 + 入口源路由，中间节点无状态转发；mgr/Redis 临时不可用不影响已建立数据面。

## 模块化编译

生产部署使用两个独立二进制：

```text
cloudnet-mgr       控制面：API、CA、节点/配置/命令、拓扑/流量/会话统计
cloudnet-proxy     数据面：QUIC/TCP/WS/HTTP2 mesh、路由、探测
```

公共代码在 `internal/*`，模块启动逻辑在 `internal/app/<module>`。不再提供 all-in-one `cloudnet` 二进制；开发示例是 [examples/embed](examples/embed/main.go)。

```bash
make build-mgr
make build-proxy
make build-all
```

## 当前实现状态

- 控制面：mgr SQLite 权威记录（节点身份、控制 token、证书序列号、join token、配置、drain 命令、流量/会话统计）、Redis 在线节点目录（sorted set，TTL 45s）/presence/拓扑边/唤醒队列；节点仅通过 mgr 控制同步，不再依赖 etcd。
- 数据面：QUIC/TCP/WS mTLS mesh、多流 EdgeLink、源路由、多跳转发、探测与有向拓扑、优雅下线。
- 网关：embed SDK 内嵌网关，`externalTraffic` 用 `mode: listen|capability` 区分实际网关与服务能力声明；`Listen`/`DialVia` 按租约绑定端口或访问出口。
- 观测：节点本地流量 collector + SQLite outbox；逐会话方向 telemetry（SessionID、路径、TP、5 秒稳定性、包/字节）；mgr 六页导航（概况/配置/节点/拓扑/流量/会话）。
- 安全：CA、一次性 JWT Join Token、证书续期、吊销、CRL；join 下发控制 token，吊销证书序列号同时停用节点控制 token。
- 操作：`make verify`、`make race`、`make demo`、`make demo-reliable`。

## 适用场景

```text
业务 ── embed SDK 网关──> proxy mesh ──> 目标 embed ──> 业务
```

- 跨云/跨区域服务互访；
- 受限网络下用 TCP/WS 渗透；
- 语音/UDP 用双发/主备；
- 需要会话级可靠、可迁移 TCP 的场景用 `DialSession`。

## 边缘网关多入口

embed 网关为每个代理建立一条常驻 QUIC `EdgeLink`，按当前 RTT 选择最低延迟的代理承载业务流；代理保存反向流入口，并把网关当作直连叶子。第一跳代理按本地拓扑计算到目的节点的源路由，后续代理按 `HopList` 转发（普通业务流当前不是逐跳选路）。没有可用 EdgeLink 时不接受业务流；不再回退到静态 `proxyIngress`。见 [边缘路由](docs/edge-routing.md)。

## 多地址与内网优先

节点用 `internalIP` / `externalIP` 声明私网、公网地址：

```yaml
internalIP: "10.0.0.11"
externalIP: "203.0.113.10"
```

Discovery 为声明了 `internalTraffic` 的 proxy 生成候选：有 `internalIP` 时先试 private，失败再试 public；矩阵 cost 中 private=0、public=1。

proxy 的监听方式不再由 `transport`、`preferTransport`、`passive`、`wsListen` 等字段决定，而是全部来自 `cloudnet.internalTraffic`：

```yaml
cloudnet:
  externalTraffic: []          # 网外声明；proxy 只做能力登记，不绑定端口
  internalTraffic:              # 网中监听；每一项独立指定协议、方向、绑定地址、端口
    - protocol: "tcp"
      direction: "both"
      bindIP: "0.0.0.0"
      ports:
        - start: 18010
          end: 18012
    - protocol: "quic"
      direction: "both"
      bindIP: "0.0.0.0"
      ports:
        - start: 18020
          end: 18022
    - protocol: "ws"
      direction: "both"
      bindIP: "0.0.0.0"
      ports:
        - start: 18030
          end: 18032
```

- 每个 `protocol` 独立启动监听器，同一个 proxy 可以同时监听 TCP、QUIC、WS；
- `direction: in`/`both` 会为 `ports` 范围内的每个端口启动监听，`out` 只声明主动连出、不监听；
- `bindIP` 属于该条 `internalTraffic`，只影响本机绑定地址，不上报控制面；
- 对端从控制面同步的 `access` 读取协议和端口，按 `internalIP` → `externalIP` 组合候选地址；
- 不需要监听的节点可以只写一条 `direction: out`，用于只主动拨号的场景。

## 节点发现

- 所有注册为 proxy 且有可用地址的节点都参与数据面发现，不按 region 过滤；
- 节点按 `internalTraffic` 生成候选地址，`internalIP` 优先、`externalIP` 回退；
- `region` 只作为节点位置元数据，不参与候选过滤；
- presence 过期或节点移除后会触发 `RemovePeer`，不再保留死节点；
- 入口算路时如果下一跳不可用，会跳过该节点并选备选路径（`TestPathFailoverSkipsUnavailableHop`）。

## 节点注册与访问能力

proxy、mgr 和 embed 通过 mgr 控制面注册节点身份和网络能力；普通 embed 仅有服务作用，不声明网关能力：

```yaml
nodeID: ${CLOUDNET_NODE_ID}           # 数值节点 ID
nodeName: "${CLOUDNET_NODE_NAME}"     # 可读节点名（可选）
nodeType: "${CLOUDNET_NODE_TYPE}"     # mgr、proxy、embed
region: "${CLOUDNET_REGION}"          # 地域，例如 hkg、deu
externalIP: "${CLOUDNET_EXTERNAL_IP}" # 公网 IP（可选）
internalIP: "${CLOUDNET_INTERNAL_IP}" # 内网 IP（可选）
meshCert: "${CLOUDNET_MESH_CERT}"     # EdgeLink mTLS（三项一起配置）
meshKey: "${CLOUDNET_MESH_KEY}"
meshCA: "${CLOUDNET_MESH_CA}"
cloudnet:                             # 云网流量能力
  externalTraffic:                    # 网外能力：id + direction + 本地端口
    - id: "http-80"                   # 能力主键，同一个 embed 网关内唯一
      protocol: "http"                # tcp / udp / http
      direction: "in"                 # in=可被 LISTEN；out=可作本地出口
      mode: "listen"                  # listen=实际网关；capability=仅声明
      bindIP: "0.0.0.0"
      ports: [{start: 80, end: 80}]
    - id: "http-443"                  # 同一协议可拆成多条
      protocol: "http"
      direction: "in"
      bindIP: "0.0.0.0"
      ports: [{start: 443, end: 443}]
    - id: "tcp-20000"                 # 默认 1000 个入口端口
      protocol: "tcp"
      direction: "in"
      bindIP: "0.0.0.0"
      ports: [{start: 20000, end: 20999}]
    - id: "udp-egress"                # 出口能力：ports 是本地源端口
      protocol: "udp"
      direction: "out"
      bindIP: ""
      ports: [{start: 30000, end: 49999}]
  internalTraffic:                    # 网中流量：in/both 监听，out 只连出
    - protocol: "tcp"
      direction: "in"
      bindIP: "0.0.0.0"               # 本机监听地址；out 留空
      ports: [{start: 18010, end: 18012}]
    - protocol: "quic"                # embed 网关常驻连接代理，代理反向投递
      direction: "in"
      bindIP: "0.0.0.0"
      ports: [{start: 18020, end: 18022}]
    - protocol: "ws"
      direction: "in"
      bindIP: "0.0.0.0"
      ports: [{start: 18030, end: 18032}]

`externalTraffic` 描述 embed 的网外网络能力，不创建监听器；`mode: listen`（默认）让当前 embed 作为网关，应用通过控制面申请 `LISTEN` 后才绑定端口。`mode: capability` 只登记能力，供其他 embed 选择，当前节点不启动网关。同一协议可以拆成多条，用 `id` 区分。
`internalTraffic` 可声明 `tcp`、`udp`、`quic`、`ws`；当前真正启动网中监听的是
`quic`、`tcp`、`ws`，UDP 业务流量由这些链路成帧承载，不是独立的可靠传输层。
`direction` 为 `in`/`both` 时会为端口范围内的每个端口启动监听，监听地址取该条的 `bindIP`（默认 `0.0.0.0`）；`out` 不监听，`bindIP` 留空。

节点身份和网络位置从环境变量注入，示例见 [.env.example](configs/.env.example)；每个进程使用自己的环境文件。proxy 只把 `nodeType=proxy` 的节点作为下一跳候选，并按控制面记录中的 `access`（对应配置 `internalTraffic`）生成候选地址：先试 `internalIP`，再试 `externalIP`，HelloAck 节点 ID 必须匹配。embed 网关通过控制面发现代理；`SelfNodeID`、mgr 控制 token 和 EdgeLink mTLS 材料必填。完整字段和推导规则见 [配置方式](docs/configuration.md)。


## UDP 会话加密

UDP 会话复用可靠会话的分片、去重和路径切换，但数据报不重传；载荷由节点间 mTLS 保护。见 [UDP 会话](docs/udp-session.md)。

## UDP 多入口回退

```go
pc, _ := node.DialPacketMulti(ctx, 2, 5353, []string{
    "proxy-a:17000",
    "proxy-b:17000",
})
```

- 使用同一个 `session_id` 连接第一个可用入口；
- 连接/读写失败时切到下一个入口；
- embed 网关按 session 复用同一个后端 UDP socket；
- datagram 带 `Seq`，重复包按 seq 去重。

主备：`DialPacketMulti`；双发：`DialPacketDual`。

- 双发会向所有可用 ingress 发送同一个 seq；
- embed 网关按 `(session, seq)` 去重；
- 响应走当前活跃路径；
- 任一路径失活会自动剔除，全部失效才报错。

通道带 1s 心跳、3s 失活阈值；断线后自动切到下一个 ingress。embed 网关对 `PING` 回 `PONG`，同一个 `session_id` 复用后端 UDP socket。入口 proxy 解析 UDP 响应 datagram，网关每秒回传上行 seq 统计，`up/down` 两个方向都写入 `seq_gap / jitter`。

## 统一时钟

mgr 和 proxy 都必须在 YAML 中配置 `ntpServer`，并按 `ntpIntervalSecond` 周期对时。未配置、首次同步失败或解析失败都会直接退出；运行期周期失败只记录，不退出。见 [统一时钟](docs/time-sync.md)。

## 会话统计

embed 网关按会话创建时间汇总到 UTC 5 分钟桶，经节点 outbox 上传 mgr，记录为
`{prefix}/stat/{bucket}/{nodeID}/session|self|external`；`session` 记录创建/关闭
次数，`self`/`external` 按字节来源区分 embed 与外部网络流量。mgr
`/cloudnet/mgr/sessions` 读取 `/cloudnet/mgr/api/v1/sessions/stat` 与 `/cloudnet/mgr/api/v1/sessions/list`。见
[会话统计](docs/session-metrics.md)，逐会话 TP/路径/包量/5 秒流量稳定性明细见
[逐会话遥测](docs/session-telemetry.md)。

## TCP 可靠会话

`embed.DialSession` 提供跨 ingress 可恢复的可靠字节流：seq/ack、未确认重发、4MB 窗口、1s 心跳、每路径 cwnd/RTO + 共享总窗口、带宽加权、SACK 快速重传多路径、主路径下行、FIN-ACK / CloseWrite 半关闭、网关后端连接按 session 保持，路径 RTT/切换/发送/重传/失败可在 mgr 会话详情查看。传输安全只由节点间 mTLS 提供，不做端到端会话加密；embed→proxy ingress 仍是普通 TCP。见 [可靠会话](docs/reliable-session.md)。

## Embed SDK

`pkg/embed` 是 Go SDK 库，但作为 leaf 节点参与拓扑与节点表：`Name` 为空时注册为
`embed-<SelfNodeID>`，通过 mgr 控制面注册并同步自己的有向边：

```go
import "github.com/danielrqzeng/cloudnet/pkg/embed"

node, _ := embed.New(embed.Config{
    SelfNodeID:   12, // 由 mgr 在 join 时分配；也可用 NodeIDFile 读取
    Name:         "tts-hkg-1",
    Description:  "TTS service",
    Region:       "hkg",
    Tags:         []string{"tts", "asr"},
    ManagerURL:   "https://mgr.internal:8443",
    ControlTokenFile: "/etc/cloudnet/control-token",
    StateDB:      "/var/lib/cloudnet/node/node-state.db",
})
```

- `Dial` / `DialPacket` / `DialSession`：通过 proxy 的 internalTraffic 入口访问目标节点；
- `ExternalTraffic` / `InternalTraffic`：可选；非空时在 embed 进程内启动网关，复用同一条 EdgeLink 接收外部入口或发起出口访问；其他 embed 把 `GatewayNodeID` 指向该网关后即可用 `Listen` 使用它的能力，无需单独部署网关进程；
- `GetEmbedList`：发现当前在线的 embed 的描述、地域、业务标签（`Tags`）与在线拓扑（离线节点不返回）；`ListenNode` / `DialNode` 只凭目标 embed 的节点 ID 建立不透明字节流，不暴露 service、端口或传输细节。业务协议由两个 embed 自行约定，CloudNet 只负责代理转发。见 [Embed 业务能力发现与节点间调用](docs/embed-discovery.md)；
- 配置 `ManagerURL` 后，embed 在 sync 中自动获得在线 proxy 候选列表，`ProxyIngress`/`ProxyIngresses` 仅作为本地回退；
- `Description` / `Tags` / `Region`：节点目录字段，仅用于发现与展示；`Tags` 不参与路由或准入；
- `NodeIDFile`：mgr `join` 为 embed 自动分配 ID 后写出的 `node-id` 文件；`SelfNodeID` 为零时读取它；
- Go 示例见 [examples/embed](examples/embed/main.go)；
- 模块路径目前是 `github.com/danielrqzeng/cloudnet`，发布前替换为自己的模块路径。

## 部署模式

当前按 **单 mgr** 部署：[单 mgr Runbook](docs/deploy-single-mgr.md)。

mgr 的 SQLite/Redis 状态可以备份恢复；多副本 mgr 不作为当前目标。

## 已知未完成

- 多路径公平性还不是 LIA/OLIA 级别；
- 自动密钥轮换编排未做；
- mgr 仍是单实例目标，HA 只是能力保留；
- 逐跳 DATAGRAM / HTTP3 边缘未做。

## 目录

```text
docs/
├── system-guide.md    # 节点、拓扑、流量、会话系统说明
├── diagrams/          # 架构图与生成脚本
└── superpowers/specs/ # 设计文档
```
