# CloudNet

跨云覆盖网络（应用层 mesh）：把分布在各云的节点连成一张网中网，业务以**服务名**互相访问，不关心 IP、云区域与 NAT。

当前状态：**M0–M4 已完成，可本地跑通基础 overlay 与可靠会话 demo。**

> 当前三个模块的启动入口只有 `-config`（YAML）；旧的启动 flag 已移除。配置格式见 [配置方式](docs/configuration.md)。

## 快速开始

要求：Go 1.24+。

```bash
make build
# 产物：
# bin/cloudnet-mgr
# bin/cloudnet-proxy
# bin/cloudnet-endpoint

make demo            # 输出 hello：endpoint A → proxy A → proxy B → echo
make demo-reliable   # 输出 hello：X25519 + Ed25519 认证的可靠会话
```

`make demo` 是四进程最小链路；`make demo-reliable` 启动两个 proxy、一个 endpoint，并用 [examples/embed](examples/embed/main.go) 建立带端到端认证的 `DialSession`。

生产/长期运行时以配置文件为主：

```bash
cloudnet-mgr      --config configs/mgr.yaml
cloudnet-proxy    --config configs/proxy.yaml
cloudnet-endpoint --config configs/endpoint.yaml
```

配置文件使用 lowerCamelCase 键，并支持 `${ENV}` 环境变量渲染；命令行保留兼容参数，但默认隐藏，配置优先、显式命令行参数覆盖配置。详见 [配置方式](docs/configuration.md)。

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

## 设计要点

| 组件 | 角色 |
| --- | --- |
| etcd | 注册/配置的事实源，仅内网 |
| mgr | 控制面：入网、鉴权、拓扑聚合、配置下发、Web/API |
| proxy | 数据面：QUIC mesh、中继、探测、源路由 |
| endpoint | 接入面：TCP/UDP/HTTP 监听与转发 |
| embed | SDK：让应用按需申请端口、以服务名收发 |

三条核心判断：

1. 注册中心不暴露公网，mgr 是唯一入口；
2. 心跳与探测结果由 mgr 聚合，不写 etcd；
3. 拓扑快照 + 入口源路由，中间节点无状态转发。

## 模块化编译

生产部署使用三个独立二进制：

```text
cloudnet-mgr       管理面：API、CA、会话库、密钥注册
cloudnet-proxy     数据面：QUIC/TCP/WS mesh、路由、探测
cloudnet-endpoint  接入面：TCP/UDP/HTTP、租约、embed UDS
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
- e2e：客户端 → endpoint A → proxy A → QUIC → proxy B → endpoint B → echo 后端；
- CLI（`mgr`/`proxy`/`endpoint`/`ctl`/`pki`/`echo`）与四进程 demo。

验证：

```bash
make test
make race
bash scripts/demo.sh   # 输出 hello
```

以下能力后来已在 M1–M4 完成：全对探测与矩阵、端口租约、passive、TCP 回退、L7/HTTP、Web UI、embed `Listen`。

## M1 状态（进行中）

- ✅ 拓扑图 + Dijkstra（最短路，不预设直连优先）
- ✅ proxy 多 link + `hop_list` 源路由 + 中间 proxy 转发
- ✅ 3 节点 e2e：A—R—B 被选中，数据经 R 转发
- ✅ PING/PONG 探测 + 内存矩阵（`TestProbeMatrixRouting`）
- ✅ 端口租约 + `embed.Listen`（`TestListenViaEndpoint`）
- ✅ passive（Hello 映射，`TestPassiveNodeDialedOut`）
- ✅ TCP 回退（`TestTCPTransportFallback`）
- ✅ 全对路径探测：PING 走源路由，目标回 PONG（`TestAllPairsPathProbes`）
- ✅ 进程内 collector + 全对最短路径矩阵；etcd 分发留 M2

## M2 状态（已完成）

- ✅ 矩阵分发：`stats/{id}` → collector → `topology/matrix` → 节点 watch（`MemoryKV` / `EtcdKV`）
- ✅ collector etcd 选主（`EtcdCollector`）
- ✅ 端口租约：`active_ports`、409 冲突、`Release`、端口范围校验
- ✅ etcd 节点发现：`nodes/*` → 自动建链（`node.Discovery`）
- ✅ 配置中心：`/config/*` 读写 + proxy 启动读取
- ✅ mgr 最小 Web UI（节点/拓扑/配置只读页）
- ✅ CA 持久化：mgr 重启不再换 CA（`pki.LoadOrCreateCA`）
- ✅ 内嵌 etcd 集成测试：矩阵分发、collector 选主、节点发现
- ✅ `cloudnet-mgr join`：JWT → CSR → 证书落盘
- ✅ etcd mTLS：`--etcd-ca/--etcd-cert/--etcd-key`（join 证书可直接用）
- ✅ 路径矩阵分发：探测结果随 `stats` 上报并在节点间 watch
- ✅ 动态配置：watch `/config/probe_interval_second`、`/config/path_probe_interval_second` 热更新
- ✅ HA Join Token：etcd 共享一次性 token（`--join-secret`）
- ✅ CRL：吊销 API + `GET /api/v1/crl` + TLS `VerifyPeerCertificate` 校验（`--crl`）
- ✅ TLS etcd 集成测试：`TestEtcdMTLS`
- ⬜ M3：L7/HTTP、mgr HA 编排、证书自动轮转

## M3 状态（已完成）

- ✅ UDP 接入：`endpoint --udp-listen`，`FlagUDP` + `TypeDatagram` 穿过源路由
- ✅ UDP 入站租约：`embed.ListenPacket`，endpoint 回传原始客户端地址
- ✅ UDP 出站：`embed.DialPacket`
- ✅ 证书轮转：`POST /api/v1/renew`、`cloudnet-mgr renew --watch`、proxy `--auto-renew` 按握手热加载
- ✅ HTTP L7：`endpoint --http-listen --http-route host/path=node:port`
- ✅ HTTP TLS/HTTP2：`--http-tls-cert/--http-tls-key`
- ✅ mgr 操作台：签发 Join Token、吊销证书、改配置
- ✅ CRL 自动拉取：proxy `--crl-url` + 定时刷新
- ✅ 全链路 etcd 集成测试：发现 → 探测 → collector → 矩阵 → 数据
- ✅ mgr HTTPS（`--tls-cert/--tls-key`）；join/renew 支持 `--mgr-ca`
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

endpoint 可以配置多个 proxy 候选，选择可达的第一跳；OPEN 带 `FlagHopByHop` 时，中间 proxy 会按目的节点重新计算下一跳，而不是只执行入口写死的路径。见 [边缘路由](docs/edge-routing.md)。

## 多地址与内网优先

节点用 `--internal` 和 labels 声明私网地址与位置：

```bash
cloudnet-proxy ... --internal 10.0.0.11:4433   --label provider=aliyun --label region=cn-hangzhou --label network=vpc-1
```

Discovery 对同 `provider+region+network` 的节点优先生成 private 候选，失败回退 public；矩阵 cost 中 private=0、public=1。

每条 link 可以选择传输：

```bash
cloudnet-proxy ... --transport both --prefer-transport tcp
```

- `--transport both`：同一端口同时监听 QUIC/UDP 和 TLS/TCP；
- 节点通过 `transports` label 通告自己的能力；
- 候选按 private → public、preferred transport → 其它、cost 排序；
- PK 这类 UDP 质量差的区域可以 `--prefer-transport tcp`，骨干节点用 QUIC。

WebSocket 作为可选通道：

```bash
cloudnet-proxy ... --transport all --ws-listen 0.0.0.0:8443 --ws-external mgr-visible:8443
```

- `ws` 走 WSS，适合 HTTP 代理/受限网络；
- 同一节点可同时监听 QUIC、TCP、WS；
- 节点通过 `transports` label 通告，Discovery 生成对应候选；
- WS 仍是 TCP 之上的可靠通道，不解决丢包，只改善穿透。

## 区域接入

节点按 region/transit 组织：

```bash
cloudnet-proxy ... --label provider=aliyun --label region=pk --label network=vpc-pk
cloudnet-proxy ... --transit --label provider=aliyun --label region=sg --label network=vpc-sg
```

- 同 region：互连；
- 跨 region：只连 `transit=true` 的锚点；
- 没有 region label 时保持旧的“连接所有节点”行为；
- etcd delete 会触发 `RemovePeer`，不再保留死节点；
- 入口算路时如果下一跳不可用，会跳过该节点并在 3 次内选备选路径（`TestPathFailoverSkipsUnavailableHop`）。

## UDP 会话加密

UDP 会话支持 X25519 + Ed25519 + AES-GCM：流程与可靠会话一致，datagram 仍保持不可靠语义。见 [UDP 会话](docs/udp-session.md)。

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

三个模块都通过 YAML 的 `ntpServer` / `ntpIntervalSecond` 配置 NTP。启动首次对时失败会直接退出；运行期周期对时失败只记录，不退出。见 [统一时钟](docs/time-sync.md)。

## 会话级质量

入口 proxy 采样 1s/5s 桶，批量上报 mgr；mgr 用 SQLite 保存会话汇总与双向桶，默认保留 7 天，UI 可下钻时间线。见 [会话统计](docs/session-metrics.md)。

## TCP 可靠会话

`embed.DialSession` 提供跨 ingress 可恢复的可靠字节流：seq/ack、未确认重发、4MB 窗口、1s 心跳、每路径 cwnd/RTO + 共享总窗口、带宽加权、SACK 快速重传多路径、主路径下行、X25519 + HKDF 每会话密钥、Ed25519 双向认证、KeyID、多公钥轮换、mgr KeyBundle、etcd 密钥存储、etcd watch 驱动 SSE 实时吊销、AES-GCM 端到端加密、FIN-ACK / CloseWrite 半关闭、endpoint 后端连接按 session 保持，路径 RTT/切换/发送/重传/失败可在 mgr 会话详情查看。见 [可靠会话](docs/reliable-session.md)。

## Embed SDK

`pkg/embed` 是 Go SDK 库，不是独立节点：

```go
import "github.com/danielrqzeng/cloudnet/pkg/embed"

node, _ := embed.New(embed.Config{
    NodeID:        1,
    ProxyIngress:  "127.0.0.1:17000",
    ControlSocket: "/run/cloudnet/endpoint.sock",
})
```

- `Listen` / `ListenPacket`：通过本地 endpoint 申请端口和租约；
- `Dial` / `DialPacket` / `DialSession`：通过本地 proxy ingress 访问目标节点；
- 控制面是 HTTP/JSON over UDS，其他语言可按 [控制面 API](docs/control-api.md) 实现自己的 SDK；
- Go 示例见 [examples/embed](examples/embed/main.go)；
- 模块路径目前是 `github.com/danielrqzeng/cloudnet`，发布前替换为自己的模块路径。

## Embed 控制面

embed ↔ 本地 endpoint 使用 HTTP/JSON over Unix socket，见 [控制面 API](docs/control-api.md)。数据面仍是裸 TCP/UDP socket。

## 部署模式

当前按 **单 mgr** 部署：[单 mgr Runbook](docs/deploy-single-mgr.md)。

多副本 mgr 的能力（共享 CA、etcd token、`/readyz`）保留，但不作为当前目标。

## M4 状态（已完成）

- ✅ etcd RBAC：`cloudnet-mgr etcd-bootstrap` 创建 root 并开启 auth
- ✅ Join 下发按节点 etcd 用户/密码（`etcd-user` / `etcd-pass`）
- ✅ proxy 支持 `--etcd-user/--etcd-password`，只能读写自己的 `nodes/*`、`stats/*`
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
