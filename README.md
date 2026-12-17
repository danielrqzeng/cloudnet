# CloudNet

跨云覆盖网络（应用层 mesh）：把分布在各云的节点连成一张网中网，业务以**服务名**互相访问，不关心 IP、云区域与 NAT。

当前状态：**M0–M4 已完成，可本地跑通基础 overlay 与可靠会话 demo。**

> 当前三个模块的启动入口只有配置文件参数（YAML，`--config`/`--config-file`/`-c`）；旧的启动 flag 已移除。配置由 viper 加载，格式见 [配置方式](docs/configuration.md)。

## 快速开始

要求：Go 1.24+。

```bash
make build
# 产物：
# bin/cloudnet-mgr
# bin/cloudnet-proxy
# bin/cloudnet-endpoint

make demo            # 输出 hello：client → proxy A → proxy B → echo
make demo-reliable   # 输出 hello：可靠会话 + 逐跳 mTLS
```

`make demo` 是四进程最小链路；`make demo-reliable` 启动两个 proxy、一个 endpoint，并用 [examples/embed](examples/embed/main.go) 建立 `DialSession`。

生产/长期运行时以配置文件为主：

```bash
cloudnet-mgr      --config configs/mgr.yaml
cloudnet-proxy    --config configs/proxy.yaml
cloudnet-endpoint --config configs/endpoint.yaml
```

配置文件使用 lowerCamelCase 键，由 viper 读取并支持 `${ENV}` 环境变量渲染；三个常驻进程的启动参数只有 `-c/--config/--config-file`，其余设置全部来自 YAML。详见 [配置方式](docs/configuration.md)。

完整验证：

```bash
make verify          # lint + test + build + 两个 demo
make race
```

单 mgr 部署见 [单 mgr Runbook](docs/deploy-single-mgr.md)；本机 + 云服务器手工验证见 [远程验证](docs/remote-validation.md)。

## 文档

- [系统设计文档](docs/superpowers/specs/2026-10-21-cloudnet-design.md)
- [M0 实现计划](docs/superpowers/plans/2026-10-28-cloudnet-m0.md)
- [总体架构图](docs/diagrams/architecture.svg)（由 [生成脚本](docs/diagrams/gen_architecture.py) 产出）
- [mgr 拓扑页与 Mermaid 输出](docs/mgr-topology.md)
- [mgr 节点下线与流量统计](docs/mgr-operations.md)

## 设计要点

| 组件 | 角色 |
| --- | --- |
| etcd | 注册/配置的事实源，仅内网 |
| mgr | 控制面：入网、鉴权、拓扑聚合、配置下发、Web/API |
| proxy | 数据面：TCP/QUIC/WS mesh、中继、探测、源路由 |
| endpoint | 接入面：EdgeLink/网中监听；externalTraffic 描述可租用的入口/出口能力 |
| embed | SDK：让应用按需申请端口、以服务名收发 |

三条核心判断：

1. 注册中心不暴露公网，mgr 是唯一入口；
2. 节点心跳和 per-edge 探测结果写入 etcd，mgr 只读聚合展示，不在数据路径；
3. 拓扑快照 + 入口源路由，中间节点无状态转发。

## 模块化编译

生产部署使用三个独立二进制：

```text
cloudnet-mgr       管理面：API、CA、会话库、密钥注册
cloudnet-proxy     数据面：QUIC/TCP/WS/HTTP2 mesh、路由、探测
cloudnet-endpoint  接入面：internalTraffic 网中监听、EdgeLink、本地服务投递
```

公共代码在 `internal/*`，模块启动逻辑在 `internal/app/<module>`。不再提供 all-in-one `cloudnet` 二进制；开发示例是 [examples/embed](examples/embed/main.go)。

```bash
make build-mgr
make build-proxy
make build-endpoint
make build-all
```

## M0 状态（已完成）

已实现并测试：

- 领域模型与校验；内存 / etcd registry；
- 自建 CA、一次性 JWT Join Token、节点证书；
- mgr HTTP API（节点、Join、拓扑）；
- 两个 proxy 的 QUIC + mTLS 单跳转发；
- endpoint TCP ingress + UDS 交付；
- embed SDK 的最小 `Dial`；
- e2e：客户端 → proxy A → 网中链路 → proxy B → endpoint B → echo 后端；
- CLI（`mgr`/`proxy`/`endpoint`/`ctl`/`pki`/`echo`）与四进程 demo。

验证：

```bash
make test
make race
bash scripts/demo.sh   # 输出 hello
```

以下能力后来已在 M1–M4 完成：全对探测与矩阵、passive、TCP 回退、L7/HTTP、Web UI、embed SDK。

## M1 状态（进行中）

- ✅ 拓扑图 + Dijkstra（最短路，不预设直连优先）
- ✅ proxy 多 link + `hop_list` 源路由 + 中间 proxy 转发
- ✅ 3 节点 e2e：A—R—B 被选中，数据经 R 转发
- ✅ PING/PONG 探测 + 内存矩阵（`TestProbeMatrixRouting`）
- ✅ passive（Hello 映射，`TestPassiveNodeDialedOut`）
- ✅ TCP 回退（`TestTCPTransportFallback`）
- ✅ 全对路径探测：PING 走源路由，目标回 PONG（`TestAllPairsPathProbes`）
- ✅ 进程内 collector + 全对最短路径矩阵；etcd 分发留 M2

## M2 状态（已完成）

- ✅ 矩阵分发：每个节点用 `TTL=3×探测间隔` 的租约发布 `/topology/matrix/{from}/{to}` 有向边，退出 Revoke、崩溃自动过期；各节点周期拉取，不依赖 collector/mgr（`MemoryKV` / `EtcdKV`）
- ✅ 可选 collector etcd 选主（`EtcdCollector`），仅用于合并调试快照
- ✅ etcd 节点发现：`nodes/*` → 自动建链（`node.Discovery`）
- ✅ 集群配置：mgr `/config` 只管理三个固定 key（探测间隔、路径探测间隔、下线默认 N），合法值热更新、删除后恢复本地值
- ✅ mgr Web UI：登录/三角色权限、中文/English、IANA 时区（默认东八区）、左侧六页导航（概况/配置/节点/拓扑/流量/会话）、`/topology` 分层拓扑图与节点入/出流量视图、`/traffic` 7×24 小时热力图 + 5 分钟桶、大屏模式和 Mermaid Markdown 输出
- ✅ CA 持久化：mgr 重启不再换 CA（`pki.LoadOrCreateCA`）
- ✅ 内嵌 etcd 集成测试：per-edge 矩阵分发（无 collector）、collector 选主、节点发现
- ✅ `cloudnet-mgr join`：JWT → CSR → 证书落盘
- ✅ etcd mTLS：`--etcd-ca/--etcd-cert/--etcd-key`（join 证书可直接用）
- ✅ 路径矩阵分发：探测结果随 `stats` 上报并在节点间 watch
- ✅ 动态配置：proxy/endpoint/embed 监听 `probe_interval_second`，proxy 监听 `path_probe_interval_second`；配置变化时重新申请 topology lease
- ✅ HA Join Token：etcd 共享一次性 token（`--join-secret`）
- ✅ CRL：吊销 API + `GET /api/v1/crl` + TLS `VerifyPeerCertificate` 校验（`--crl`）
- ✅ TLS etcd 集成测试：`TestEtcdMTLS`
- ⬜ M3：L7/HTTP、mgr HA 编排、证书自动轮转

## M3 状态（已完成）

- ✅ 网外能力声明：`cloudnet.externalTraffic` 写入 etcd Service；启动时不绑定本地端口
- ✅ UDP 业务会话：`FlagUDP` + `TypeDatagram` 通过网中链路成帧传输
- ✅ UDP 出站：`embed.DialPacket`
- ✅ 证书轮转：`POST /api/v1/renew`、`cloudnet-mgr renew --watch`、proxy `autoRenew` 按握手热加载
- ✅ 反向入口/出口：embed 申请 `LISTEN`/`CONNECT` 后才绑定端口；TCP/HTTP/UDP 已支持（QUIC EdgeLink），设计见 [反向入口与出口能力](docs/reverse-ingress-egress.md)
- ✅ mgr 操作台：签发 Join Token、吊销证书、改配置
- ✅ CRL 自动拉取：proxy `crlURL` + 定时刷新
- ✅ 全链路 etcd 集成测试：发现 → 探测 → collector → 矩阵 → 数据
- ✅ mgr HTTPS（`tlsCert/tlsKey`）；join/renew 支持 `--mgr-ca`
- ✅ mgr `/readyz`；CA 首次启动并发安全
- ⬜ 后续：etcd 按节点 RBAC、mgr 编排、HTTP 重试/限流

## 适用场景

```text
业务 ── embed SDK ──> 本地 endpoint ──> proxy mesh ──> 目标 endpoint ──> 业务
```

- 跨云/跨区域服务互访；
- 受限网络下用 TCP/WS 渗透；
- 语音/UDP 用双发/主备；
- 需要会话级可靠、可迁移 TCP 的场景用 `DialSession`。

## 边缘 endpoint 多入口

endpoint 为每个代理建立一条常驻 QUIC `EdgeLink`，按当前 RTT 选择最低延迟的代理承载业务流；代理保存反向流入口，并把 endpoint 当作直连叶子，后续由代理按目的节点逐跳转发。没有可用 EdgeLink 时不接受业务流；不再回退到静态 `proxyIngress`。见 [边缘路由](docs/edge-routing.md)。

## 多地址与内网优先

节点用 `internalIP` 和 labels 声明私网地址与位置：

```yaml
internalIP: "10.0.0.11"
label:
  - "provider=aliyun"
  - "region=cn-hangzhou"
  - "network=vpc-1"
```

Discovery 对同 `provider+region+network` 的节点优先生成 private 候选，失败回退 public；矩阵 cost 中 private=0、public=1。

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
- `bindIP` 属于该条 `internalTraffic`，只影响本机绑定地址，不写入 etcd；
- 对端从 etcd 的 `access` 读取协议和端口，按 `internalIP` → `externalIP` 组合候选地址；
- 不需要监听的节点可以只写一条 `direction: out`，用于只主动拨号的场景；
- `transports` 标签由 `internalTraffic` 自动推导，不再需要手工设置。

## 区域接入

节点仍按 `region` 组织，跨区域锚点通过标签声明：

```yaml
region: "sg"
label:
  - "transit=true"
  - "provider=aliyun"
  - "network=vpc-sg"
```

- 同 region：互连；
- 跨 region：只连 `transit=true` 的锚点；
- 没有 region 时保持旧的“连接所有节点”行为；
- etcd delete 会触发 `RemovePeer`，不再保留死节点；
- 入口算路时如果下一跳不可用，会跳过该节点并在 3 次内选备选路径（`TestPathFailoverSkipsUnavailableHop`）。

## 节点注册与访问能力

三个常驻模块（proxy/endpoint/mgr）把节点身份和网络能力写入 etcd `/cloudnet/nodes/<nodeName>`；embed 使用 SDK 的 `Name` 注册同一节点表：

```yaml
nodeID: ${CLOUDNET_NODE_ID}           # 数值节点 ID
nodeName: "${CLOUDNET_NODE_NAME}"     # 可读节点名（可选）
nodeType: "${CLOUDNET_NODE_TYPE}"     # mgr、proxy、endpoint
region: "${CLOUDNET_REGION}"          # 地域，例如 hkg、deu
externalIP: "${CLOUDNET_EXTERNAL_IP}" # 公网 IP（可选）
internalIP: "${CLOUDNET_INTERNAL_IP}" # 内网 IP（可选）
meshCert: "${CLOUDNET_MESH_CERT}"     # EdgeLink mTLS（三项一起配置）
meshKey: "${CLOUDNET_MESH_KEY}"
meshCA: "${CLOUDNET_MESH_CA}"
cloudnet:                             # 云网流量能力
  externalTraffic:                    # 网外能力：id + direction + 本地端口
    - id: "http-80"                   # 能力主键，同一个 endpoint 内唯一
      protocol: "http"                # tcp / udp / http
      direction: "in"                 # in=可被 LISTEN；out=可作本地出口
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
    - protocol: "quic"                # endpoint 常驻连接代理，代理反向投递
      direction: "in"
      bindIP: "0.0.0.0"
      ports: [{start: 18020, end: 18022}]
    - protocol: "ws"
      direction: "in"
      bindIP: "0.0.0.0"
      ports: [{start: 18030, end: 18032}]

`externalTraffic` 描述 endpoint 的网外网络能力，不创建监听器；embed 通过控制面申请 `LISTEN` 后才绑定端口。同一协议可以拆成多条，用 `id` 区分。
`internalTraffic` 可声明 `tcp`、`udp`、`quic`、`ws`；当前真正启动网中监听的是
`quic`、`tcp`、`ws`，UDP 业务流量由这些链路成帧承载，不是独立的可靠传输层。
`direction` 为 `in`/`both` 时会为端口范围内的每个端口启动监听，监听地址取该条的 `bindIP`（默认 `0.0.0.0`）；`out` 不监听，`bindIP` 留空。

节点身份和网络位置从环境变量注入，示例见 [.env.example](configs/.env.example)；每个进程使用自己的环境文件。proxy 只把 `nodeType=proxy` 的节点作为下一跳候选，并按 etcd 记录中的 `access`（对应配置 `internalTraffic`）生成候选地址：先试 `internalIP`，再试 `externalIP`，HelloAck 节点 ID 必须匹配。endpoint 通过 etcd 发现代理，`CLOUDNET_NODE_ID` 和 EdgeLink mTLS 材料必填。完整字段和推导规则见 [配置方式](docs/configuration.md)。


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
- endpoint 按 session 复用同一个后端 UDP socket；
- datagram 带 `Seq`，重复包按 seq 去重。

主备：`DialPacketMulti`；双发：`DialPacketDual`。

- 双发会向所有可用 ingress 发送同一个 seq；
- endpoint 按 `(session, seq)` 去重；
- 响应走当前活跃路径；
- 任一路径失活会自动剔除，全部失效才报错。

通道带 1s 心跳、3s 失活阈值；断线后自动切到下一个 ingress。endpoint 对 `PING` 回 `PONG`，同一个 `session_id` 复用后端 UDP socket。入口 proxy 解析 UDP 响应 datagram，endpoint 每秒回传上行 seq 统计，`up/down` 两个方向都写入 `seq_gap / jitter`。

## 统一时钟

三个模块都必须在 YAML 中配置 `ntpServer`，并按 `ntpIntervalSecond` 周期对时。未配置、首次同步失败或解析失败都会直接退出；运行期周期失败只记录，不退出。见 [统一时钟](docs/time-sync.md)。

## 会话统计

终端 endpoint 按会话创建时间汇总到 UTC 5 分钟桶，写入
`{prefix}/stat/{bucket}/{nodeID}/session|self|external`；`session` 记录创建/关闭
次数，`self`/`external` 按字节来源区分 embed 与外部网络流量。proxy 默认不再
发送会话批次，旧 `/api/v1/sessions` 与 SQLite 仅保留为兼容诊断路径。mgr
`/sessions` 读取 `/api/v1/stat`。见 [会话统计](docs/session-metrics.md)。

## TCP 可靠会话

`embed.DialSession` 提供跨 ingress 可恢复的可靠字节流：seq/ack、未确认重发、4MB 窗口、1s 心跳、每路径 cwnd/RTO + 共享总窗口、带宽加权、SACK 快速重传多路径、主路径下行、FIN-ACK / CloseWrite 半关闭、endpoint 后端连接按 session 保持，路径 RTT/切换/发送/重传/失败可在 mgr 会话详情查看。传输安全只由节点间 mTLS 提供，不做端到端会话加密；embed→proxy ingress 仍是普通 TCP。见 [可靠会话](docs/reliable-session.md)。

## Embed SDK

`pkg/embed` 是 Go SDK 库，但作为 leaf 节点参与拓扑与节点表：`Name` 为空时注册为
`embed-<SelfNodeID>`，etcd 后端下以 30 秒 lease 注册到 `/cloudnet/nodes/<Name>`，
并发布自己的有向边：

```go
import "github.com/danielrqzeng/cloudnet/pkg/embed"

node, _ := embed.New(embed.Config{
    NodeID:       1,
    ProxyIngress: "127.0.0.1:17000",
})
```

- `Dial` / `DialPacket` / `DialSession`：通过 proxy 的 internalTraffic 入口访问目标节点；
- Go 示例见 [examples/embed](examples/embed/main.go)；
- 模块路径目前是 `github.com/danielrqzeng/cloudnet`，发布前替换为自己的模块路径。

## 部署模式

当前按 **单 mgr** 部署：[单 mgr Runbook](docs/deploy-single-mgr.md)。

多副本 mgr 的能力（共享 CA、etcd token、`/readyz`）保留，但不作为当前目标。

## M4 状态（已完成）

- ✅ etcd RBAC：`cloudnet-mgr etcd-bootstrap` 创建 root 并开启 auth
- ✅ Join 下发按节点 etcd 用户/密码（`etcd-user` / `etcd-pass`）
- ✅ proxy 支持 `--etcd-user/--etcd-password`，只能读写自己的 `nodes/*`、`stats/*`、`topology/matrix/{自身ID}/*`
- ✅ 节点可读 `nodes/`、`topology/`、`config/`，写其他节点被拒绝
- ✅ HTTP 入口：`/healthz`、限流（`--http-rps/--http-burst`）、请求体上限、上游超时
- ✅ 运维 CLI：`ctl nodes/topology/config/issue-token/revoke/crl`
- ✅ mgr 多副本 HA Join 用例（共享 CA + etcd token）
- ⬜ 后续：mgr 编排、UDP 超大报文分片

## 已知未完成

- 多路径公平性还不是 LIA/OLIA 级别；
- 自动密钥轮换编排未做；
- mgr 仍是单实例目标，HA 只是能力保留；
- 逐跳 DATAGRAM / HTTP3 边缘未做。

## 目录

```text
docs/
├── diagrams/          # 架构图与生成脚本
└── superpowers/specs/ # 设计文档
```
