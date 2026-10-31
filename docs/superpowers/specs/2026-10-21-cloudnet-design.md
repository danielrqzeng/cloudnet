# CloudNet：跨云覆盖网络系统设计

| 项 | 内容 |
| --- | --- |
| 文档版本 | v0.16（证书位置确认稿） |
| 日期 | 2026-10-27 |
| 状态 | 待评审，尚未进入编码 |
| 目标读者 | 架构、后端、SRE、安全 |
| 范围 | 注册发现/配置中心、mgr 管理面、proxy 数据面、endpoint 接入、embed SDK |

> 阅读指引：第 2 章回答"是否已有同类系统"；第 3–10 章是系统设计；第 17 章是里程碑；第 20 章列出需要你确认的问题。文中所有性能数字均为**设计目标**，尚未实测。

---

## 0. 摘要

CloudNet 是一张**跑在公网之上的应用层覆盖网络**（overlay network）：每个云、每个机房部署若干数据转发节点（proxy），它们彼此打通、组成 mesh；业务通过终端接入节点（endpoint）或应用内嵌 SDK（embed）以 **服务名** 的方式互相访问，而不关心对端在哪个云、哪个 IP、是否在 NAT 后面。

**结论一：这个想法已经有人做了，但没有一个开源项目与你描述的五个组件完全对应。**

- 最接近的是 [OpenZiti](https://github.com/openziti/ziti)：controller + edge router + 各语言 SDK + tunneler，覆盖了"寻路 + 应用内嵌 + 身份策略"。
- [Skupper](https://skupper.io/) 覆盖"跨云应用网络 + router + 服务暴露"，但以 Kubernetes 为中心。
- [Tailscale](https://tailscale.com/) / [Headscale](https://github.com/juanfont/headscale) + `tsnet` 覆盖"mesh + NAT 穿透 + 应用内嵌 SDK"，但语义是 L3 IP，不是服务名。
- [NetBird](https://netbird.io/)、[EasyTier](https://github.com/EasyTier/EasyTier) 覆盖"自托管 mesh + 中继"，同样偏 L3。

详见第 2 章。**差异点在"注册中心 + 自研寻路 + 服务级接入 + SDK 反向要求 endpoint 开端口"这一整套产品化组合**：OpenZiti 已覆盖其中大部分能力，但没有一个项目把这五点作为开箱即用的整体。

**结论二：etcd 是控制面事实源，节点直连；mgr 是可选的 Web/管理面；数据面基于 QUIC。**

三条关键判断：

1. **etcd 必须安全地暴露给节点。** mTLS + 每节点 RBAC + L4 TLS 代理 + 限流；mgr 不再做注册网关——它可能挂，不能成为注册单点（第 5.3 节）。
2. **注册用 etcd lease，探测结果用单独的 stats key。** 节点 10s keepalive、TTL 30s；探测结果 10s 写一次，由 leader collector 聚合成矩阵。不要每个探测包都写 etcd（第 5.4 节）。
3. **寻路用"全对时延矩阵 + 入口源路由"，不预设直连优先。** 每对节点双向测时延，上报 mgr 汇总成全局矩阵，所有节点定时拉取；入口按实测时延算最短路，把跳数列表写进包头，中间节点只按游标转发。直连、经其他 proxy 转发都只是候选边（第 8 章）。

---

## 1. 需求解读与边界

### 1.1 需求到设计的映射

| 编号 | 原始需求 | 设计响应 | 章节 |
| --- | --- | --- | --- |
| R1 | 注册发现配置中心，需外网安全使用，存节点信息与配置 | 逻辑上是一个 Registry，物理上是 etcd（内网）+ mgr 网关；节点只见 mgr | 5 |
| R2 | mgr 提供 Web，节点/健康/数据节点信息查询 | Web/管理面：REST + UI + 审计；节点直连 etcd | 6 |
| R3 | proxy 接入注册，互相连接打通网络，定时 ping 测延时，结果供寻路 | 全对探测 + 全局 link/path 矩阵 + 最短路 + 源路由 | 7、8 |
| R4 | endpoint 对外提供 TCP/UDP/HTTP 数据服务 | 监听器模型 + L4/L7 转发 + 策略 | 9 |
| R5 | embed SDK 要求 endpoint 在指定端口/协议侦听，并双向收发 | 本地 agent + UDS + fd 传递；SDK 只面向服务名 | 10 |

### 1.2 目标

- **跨云可达**：自动选择全局最小时延路径，不预设直连优先；直连、经其他 proxy 转发都参与比较。v1 保证**新连接**自动切换，存量 TCP 会话可能中断。
- **服务名寻址**：业务只写 `payments.api:8080`，不写 IP、不写云区域。
- **可观测**：任意一条流能回答"走了哪条路径、每一跳的 RTT/丢包是多少、为什么选它"。
- **安全默认**：全链路 mTLS、短证书、按身份授权、控制面不裸奔。
- **可运维**：单二进制、声明式配置、灰度发布、故障域隔离。

### 1.3 非目标（v1 明确不做）

| 不做 | 原因 |
| --- | --- |
| L2 覆盖（广播/组播/ARP） | 复杂度高，业务诉求可用 L4 服务名满足 |
| 通用 L3 VPN（任意 IP 路由） | 与"服务名接入"冲突；后续可作为 Tunnel 模式补充 |
| 公网 DNS 解析器 | 交给现有 DNS，CloudNet 只做服务发现 |
| CDN / 边缘缓存 | 不属于网络层职责 |
| 自研加密算法与拥塞控制 | 复用 TLS 1.3 / QUIC，不重复造轮子 |
| 多云互联的 BGP/EVPN 控制面 | 成本高，且无法跨云厂商统一 |

### 1.4 v1 范围收敛

| 能力 | v1 做 | 延后 |
| --- | --- | --- |
| L4 | TCP/UDP 透传 | — |
| L7 | 不做；HTTP 作为 TCP 载荷透传 | L7 路由/重写/压缩（v2） |
| 监听器 | tcp / udp | http/https 终止、tls 透传、unix（v2） |
| 策略 | 静态 allow-list + 少量 CEL 条件 | 完整 CEL、JWT claim 细粒度 |
| 加密 | mTLS 逐跳 | 端到端加密（按需开启） |
| 路由 | 全对时延矩阵 + 最短路 + 源路由 | 多路径、拥塞感知 |
| 多租户 | 单租户（Network 隔离） | 配额/计费/多租户 UI |
| L3 | 不做 | TUN 模式 |

范围原则：**能用一个公网 proxy 跑通跨云之前，不做 L7 高级特性和多租户**。

### 1.5 设计原则

1. **控制面与数据面彻底分离**：mgr/etcd 全挂，已建立的转发不受影响（fail-static）。
2. **数据面自愈**：链路故障在本节点收敛，不依赖中心下发。
3. **最小暴露面**：公网只有 mgr 的 443 和 proxy 的 QUIC 端口，注册中心永不出网。
4. **身份即边界**：网络隔离、服务授权都基于证书身份，不基于 IP。
5. **先能跑，再跑快**：v1 以实测时延为准，中间转发是正常路径而非"兜底"，不追求 100% 打洞。

---

## 2. 现有方案调研

### 2.1 对比总表

图例：✅ 原生支持　◐ 部分支持/需扩展　❌ 不支持

| 项目 | 语言/许可 | 注册/配置 | 管理面 | Mesh 数据面 | TCP/UDP/HTTP 接入 | 应用内嵌 SDK |
| --- | --- | --- | --- | --- | --- | --- |
| **OpenZiti** | Go / Apache-2.0 | ◐ controller 内置 | ✅ 控制台+API | ✅ edge router | ✅ | ✅ 多语言 |
| **Skupper** | Go / Apache-2.0 | ✅ K8s CRD | ✅ CLI+console | ✅ router | ✅ 服务级 | ❌ |
| **Tailscale/Headscale** | Go / BSD-3（客户端） | ✅ 协调服务 | ✅ 管理台 | ✅ WireGuard | ◐ subnet router | ✅ `tsnet` |
| **NetBird** | Go / BSD-3 + AGPL-3.0（管理面） | ✅ | ✅ | ✅ WireGuard | ◐ | ❌ |
| **EasyTier** | Rust / LGPL-3.0 | ◐ 配置文件 | ◐ CLI | ✅ 去中心化 | ◐ 端口转发/子网代理 | ❌ |
| **Nebula** | Go / MIT | ◐ 证书+配置 | ◐ | ✅ lighthouse | ◐ | ◐ 可作 Go 库嵌入 |
| **ZeroTier** | C++ / BSL-1.1 | ✅ controller | ✅ | ✅ L2 | ◐ | ✅ |
| **frp** | Go / Apache-2.0 | ❌ | ◐ | ❌ 星型 | ✅ | ❌ |
| **CloudNet（目标态）** | Go / 自研 | ✅ | ✅ | ✅ | ✅ | ✅ |

> CloudNet 一行是**目标能力**，不是现状；其余项目按官方文档能力标注。

### 2.2 重点方案点评

**OpenZiti（最接近）**
controller 负责身份、策略、服务定义；edge router 组成数据面；SDK 可嵌入应用，让应用"零监听端口"地提供服务；支持基于身份的细粒度授权和按延时的智能路由。它的 `ziti-edge-tunnel` 与你说的 endpoint 角色几乎同构。
差距：没有"注册中心选型"这层（controller 自带存储），没有你想要的 ping 矩阵可视化与自定义寻路策略，学习曲线陡，二次开发要跟着它的模型走。

**Skupper（最接近的跨云形态）**
用 router 把多个 site 连成一张应用网络，按 service 暴露，天然跨 K8s/VM。它的"服务即网络边界"思路和你的 endpoint 模型一致。
差距：以 K8s 为一等公民，VM/裸机是二等；没有应用内嵌 SDK；路由以连通性为主，不做逐跳延时矩阵。

**Tailscale + tsnet（最值得抄的 SDK 形态）**
`tsnet` 把一整个 Tailscale 节点塞进 Go 进程，应用直接 `Listen`/`Dial`，这是 embed SDK 的最佳参考实现。NAT 穿透 + DERP 中继的"直连优先、中继兜底"是业界常见做法；**本设计不同**：不预设直连优先，按全局实测时延选路。
差距：L3 语义（分配 100.x IP），你需要的是服务名 + 端口；协调服务闭源，Headscale 是社区替代。

**NetBird / EasyTier（自托管 mesh 的参考）**
两者都把"管理面 + 信号 + 中继 + 客户端"拆得很清楚，EasyTier 还支持子网代理和中继节点，适合借鉴部署拓扑。但都不提供服务级 SDK。

**Nebula / ZeroTier / frp（反面参照）**
Nebula 用 lighthouse 做发现、支持 UDP 打洞，但在对称 NAT 下仍依赖可达节点或中继，跨复杂网络的成熟度不如 Tailscale 系；ZeroTier 是 L2，许可为 BSL；frp 是星型反向隧道，没有 mesh 与寻路。它们从不同侧面说明：**没有中继兜底的 mesh 在真实公网里不可用**。

另外，Teleport（应用访问与审计）、Netmaker（WireGuard mesh）、Firezone（零信任访问）、Cloudflare Tunnel（反向隧道）也覆盖部分能力，但定位分别是访问控制、自托管 mesh、零信任接入、单向上线，不改变本文结论。

**K8s 方案（Submariner / Cilium ClusterMesh）与云厂商方案（TGW / PrivateLink / NCC / vWAN）**
前者绑定 K8s，后者绑定单一云，跨云要两两互联，成本和锁定都高。你的场景恰恰是"多云 + 非 K8s + 应用级"，所以自研有空间。

### 2.3 可直接借鉴的五个设计

1. **中间转发是常态，不是异常**（Tailscale DERP / NetBird relay）：打洞失败很常见；本设计不预设直连优先，按实测时延决定是否经过中间 proxy。
2. **身份驱动策略**（OpenZiti）：证书身份 → 服务授权，而不是 IP 白名单。
3. **应用内嵌节点**（tsnet）：SDK 与 agent 同进程或本地 UDS，避免多一跳网络。
4. **控制面只做收敛**（Skupper）：路由计算下沉到数据面，控制面只分发拓扑。
5. **单二进制多角色**（EasyTier/NetBird）：`mgr`/`proxy`/`endpoint` 同一份代码，降低交付成本。

### 2.4 自研 vs 基于 OpenZiti 二次开发

| 维度 | 自研（本方案） | 基于 OpenZiti |
| --- | --- | --- |
| 上手速度 | 慢（3–6 个月出可用版） | 快（1–2 个月可跑通） |
| 与现有注册中心/配置体系融合 | 完全可控 | 需适配，controller 存储难替换 |
| 自定义寻路（单向延时、成本、区域策略） | 完全可控 | 受限于其 smart routing |
| 运维复杂度 | 自己承担 | 多一套陌生体系 |
| 招聘/生态 | Go 通用技能 | 需要懂 Ziti 模型 |
| 长期演进（多租户、计费、审计） | 自由 | 受上游路线影响 |

**建议**：如果目标是"半年内形成产品"，先用 OpenZiti 做 PoC 验证业务模型；如果目标是"长期自持的基础设施"，按本设计自研，但在协议与运维形态上大量借鉴上述项目。两条路不冲突——PoC 阶段可以用 OpenZiti 验证"服务名 + SDK"的产品假设。

---

## 3. 总体架构

### 3.1 组件图

![CloudNet 总体架构](../../diagrams/architecture.svg)

> 图由 `docs/diagrams/gen_architecture.py` 生成，修改布局请改脚本后重新运行。

### 3.2 五个组件

| 组件 | 角色 | 关键职责 | 部署形态 |
| --- | --- | --- | --- |
| **registry** | 控制面事实源 | 节点成员、服务、配置、策略、拓扑矩阵的持久化；节点直连 | etcd 3/5 节点 + L4 TLS 代理 |
| **mgr** | Web/管理面 | 读写 etcd、证书签发、配置编辑、统计、审计、可选 matrix collector | 3 副本，公网 443；**不参与注册/转发** |
| **proxy** | 数据面 | 建立 link、转发会话、探测链路、作为中间节点转发、执行源路由 | 每个 endpoint 主机一个本地 proxy；部分 proxy 具备公网入口（`public`） |
| **endpoint** | 接入面 | 提供 TCP/UDP 外部代理与端口租约（listen/forward），向本地 proxy 交付会话 | **必须与 proxy 同机/同 Pod**（v1 契约），通过 UDS 通信 |
| **embed** | SDK | 让应用进程按需申请监听/发起连接，数据面走本地 UDS | 进程内库 + 本地 agent |

补充能力标志（**不是角色**）：

- **public**：该 proxy 有公网入口，可被其他节点拨入，也可作为 passive 节点的附着点。
- **transit**：允许该 proxy 作为路径中间节点转发流量。任何 proxy 都可以转发；这个标志只用于排除"不想承载转发"的节点。
- **controller-leader**：mgr 集群里通过 etcd 选主产生的单例，负责拓扑聚合与快照发布。

> 本文不把 relay / anchor 当作角色：**relay 是"在路径中间转发"的行为，anchor 是"public proxy 接受 passive 附着"的能力**。Node 的角色只有 proxy / endpoint / all；mgr / registry / embed 是系统组件，不是节点角色。

同一主机上的 proxy 与 endpoint 可以作为**同一个 Node**（`role=all`）注册与部署；逻辑上仍是两个组件、两个进程边界（或同进程的两个模块）。

### 3.3 控制面 / 数据面

```mermaid
flowchart LR
  subgraph CP[控制面]
    M1[mgr]
    M2[mgr]
    M3[mgr]
    E[(etcd)]
    M1 & M2 & M3 --> E
  end
  subgraph DP[数据面]
    P1[proxy A]
    P2[proxy B]
    P3[proxy C]
    P1 --- P2
    P2 --- P3
    P1 --- P3
  end
  P1 -. mTLS .-> E
  P2 -. mTLS .-> E
  P3 -. mTLS .-> E
```

> v0.13：节点直连 etcd（经 L4 TLS 代理），mgr 只读写 etcd 做管理；mgr 挂了不影响注册与转发。

- 控制面：低频、强一致、可容忍秒级延迟。
- 数据面：高频、最终一致、不能容忍控制面抖动。
- 两者唯一的耦合是**拓扑快照**与**配置版本**；数据面缓存最后一份可用快照，控制面失联时继续工作。

### 3.4 一次请求的完整路径

以"上海客户端访问法兰克福的支付服务"为例：

> **部署契约（v1）**：每个 endpoint 必须与一个本地 proxy 同机/同 Pod，二者通过 UDS 通信。跨机只发生在 proxy 之间，因此不存在"proxy 连远端 endpoint"的公网通道。

```mermaid
sequenceDiagram
    autonumber
    participant C as 客户端
    participant EA as endpoint A（上海）
    participant PA as proxy A（上海）
    participant R as proxy R（香港·公网）
    participant PB as proxy B（法兰克福）
    participant EB as endpoint B（法兰克福）
    participant S as 支付服务

    C->>EA: TCP :18080
    EA->>EA: 匹配 listener → service payments.api:8080
    EA->>PA: OPEN(service, session)
    PA->>PA: 查拓扑快照，算路 A→R→B（A→B 直连 210ms，经 R 40ms）
    PA->>R: OPEN(session, hop_list=[R,B], hops=0)
    R->>PB: OPEN(session, hop_list=[R,B], hops=1)
    PB->>EB: OPEN(本地 UDS, session)
    EB->>S: TCP 127.0.0.1:8080
    S-->>EB: 响应
    EB-->>PB: DATA
    PB-->>R: DATA
    R-->>PA: DATA
    PA-->>EA: DATA
    EA-->>C: 响应
```

关键点：

- 路径在**入口**算好，中间节点不查路由表，只按 hops 转发 → 无环路、易排障。
- 选路依据是**全局时延矩阵**：A→B 直连 210ms、A→R→B 40ms，取 40ms；直连不是默认项。
- endpoint 与 proxy **必须同机**，走 UDS；跨机只发生在 proxy 之间。
- `hop_list` 全程不变，`hops` 游标递增；中间 proxy 不改写路径。
- 每个会话有独立的流控，中间 proxy 不会因为一个大流饿死其他流。

### 3.5 关键决策记录（ADR）

| ADR | 决策 | 备选 | 理由 | 状态 |
| --- | --- | --- | --- | --- |
| 001 | 控制面/数据面分离，数据面 fail-static | 全集中式 | 控制面故障不能影响业务 | 建议采纳 |
| 002 | etcd 作为默认 registry | Nacos / Consul | Go 原生、watch、可选主、运维简单 | 建议采纳 |
| 003 | 节点直连 etcd，L4 TLS 代理 + 每节点 RBAC | mgr 网关 | mgr 可能挂，不能成为注册单点；etcd 需硬化 | 建议采纳（v0.13） |
| 004 | 数据面基于 QUIC（quic-go） | WireGuard / 自研 UDP | 多路复用、TLS 1.3、Go 生态；迁移只覆盖本地地址变化 | 已确认 |
| 005 | v1 只做服务名寻址，不做 L3 | 直接做 VPN | 与 endpoint/SDK 模型匹配，避免 IPAM | 建议采纳 |
| 006 | 入口源路由 + 拓扑快照 | 逐跳路由表 / 中心算路 | 中间节点无状态，故障重算简单 | 建议采纳 |
| 007 | 允许 proxy 作为中间节点转发 | 只做直连 | 对称 NAT/CGNAT 下直连不可达；转发是正常路径 | 建议采纳 |
| 008 | embed 通过本地 agent 接入 | SDK 直连 mgr | 数据面短路径、端口由 agent 统一管理 | 建议采纳 |
| 009 | 短证书 + SPIFFE 身份 | 静态 token | 可轮转、可撤销、可授权 | 建议采纳 |
| 010 | 单二进制多子命令 | 多仓库多二进制 | 交付/版本一致，复用代码 | 建议采纳 |
| 011 | 全对时延探测 + 全局矩阵 | 只探邻居 / 直连优先 | 按实测最短时延选路，直连只是候选 | 建议采纳 |
| 012 | 节点传输/连通模式可配（quic/tcp、active/passive） | 全部固定 QUIC | 适应 UDP 封锁与只能出站的 NAT | 建议采纳 |

---

## 4. 领域模型

### 4.0 寻址模型

| 层 | 示例 | 作用 | v1 |
| --- | --- | --- | --- |
| underlay 地址 | 内网 `10.0.0.5:4433`、公网 `1.2.3.4:4433` | proxy 之间建 link、NAT 打洞 | 必须 |
| 节点身份 | `node_id = px-sh-01` | 稳定标识、策略、路由 | 必须 |
| overlay IP | `100.64.0.5` | 应用直接用 IP 访问（L3） | 可选，v1 不做 |
| 服务名 | `payments.api:8080` | 多 provider 的别名/LB | 可选 |

**v1 以 `node_id:port` 为主寻址**：节点注册后，其他节点可以直接 `DialNode(node_id, port)`。`Service` 只是可选的别名层，用来做多 provider 负载均衡、故障转移和统一策略；不要求业务先定义服务。

你说的"节点启动后上报内外网地址、启动参数"属于 **underlay 地址 + 节点身份**，不等于 overlay IP；是否需要 overlay IP（L3/TUN）是另一个决定。

注册记录见 4.4：`inner` 是网中网连接信息，`service[]` 是节点对外进出的协议端口。

### 4.1 术语

| 术语 | 含义 |
| --- | --- |
| Network | 一张隔离的覆盖网络，所有对象的第一级命名空间 |
| Node | 参与网络的进程实例，角色为 proxy / endpoint / all-in-one |
| Link | 两个 proxy 之间的数据通道（QUIC 连接） |
| Service | **可选别名层**（v1 不做）：名字 + 端口，映射到多个 `node_id:port` 提供者 |
| Provider | 服务的提供方：endpoint + 后端地址 + 权重 |
| Listener | endpoint 上的监听器，把一个本地端口映射到一个 Service |
| Session | 一次端到端的 L4 会话（TCP 连接或 UDP 五元组） |
| Stream | 会话内的一条双向字节流（QUIC stream 的映射） |
| Path | 从入口 proxy 到出口 proxy 的节点序列 |
| Policy | 基于身份的访问控制规则 |
| Snapshot | 某一版本的拓扑图，含节点、链路指标、服务位置 |

### 4.2 实体关系

> 下图中的 Service / Provider / Listener 是**可选别名层**；v1 的基础模型是 4.4 的 Node + inner + service[]。

```mermaid
erDiagram
    NETWORK ||--o{ NODE : contains
    NETWORK ||--o{ SERVICE : defines
    NETWORK ||--o{ POLICY : defines
    NODE ||--o{ LISTENER : hosts
    NODE ||--o{ PROVIDER : exposes
    SERVICE ||--o{ PROVIDER : "served by"
    SERVICE ||--o{ LISTENER : "exposed via"
    NODE ||--o{ LINK : maintains
    PATH }o--o{ LINK : "composed of"
    SESSION }o--|| SERVICE : targets
```

### 4.3 etcd Key 布局

```text
/cloudnet/v1/networks/{net}/
  meta                          # 网络元信息（区域、MTU、开关）
  nodes/{node_id}               # 节点注册记录（见 4.4），由 mgr 维护（不带 TTL）
  nodes/{node_id}/status        # 可选：状态摘要（5 分钟或按需）
  services/{service}            # 可选：Service 别名（多 provider LB）
  listeners/{listener_id}       # 可选：listener 详细配置（TLS/策略/限流）
  policies/{policy_id}          # AccessPolicy
  config/{scope}/{key}          # 配置项（版本化）
  topology/snapshot             # 拓扑快照（zstd 压缩，带版本号）
  topology/policies             # 策略快照（与拓扑同版本）
  topology/version              # 单调递增版本
/cloudnet/v1/mgr/leader         # 选主 lease
/cloudnet/v1/pki/root           # 根 CA 证书（私钥不放 etcd）
/cloudnet/v1/join-tokens/{hash} # 一次性入网 token（TTL）
/cloudnet/v1/audit/{ts}/{id}    # 审计事件（也可外接日志系统）
```

约定：

- 所有写入都带 `revision` 做乐观并发（CAS），避免 mgr 多副本互相覆盖。
- 节点记录挂 etcd lease（TTL 30s）：节点 10s keepalive；进程退出 DELETE，崩溃则 lease 过期自动删除；审计历史另存。
- 快照按版本号整包替换；包含节点、边、策略摘要与配置版本，读路径只读快照，不扫全量 key。

### 4.4 节点注册记录

节点启动时按下面的结构注册（JSON，放 etcd `nodes/{id}`，同时是 mgr API 的请求体）：

```json
{
  "id": "ep-hk-01",
  "labels": {"region": "hk", "env": "prod", "role": "edge"},
  "inner": {
    "scheme": "quic",
    "external_addr": "123.123.123.123:4433",
    "internal_addr": "10.0.0.5:4433"
  },
  "service": [
    {"scheme": "tcp", "ports": [[20000,20100],[30000,30100]], "active_ports": [20003,20007]},
    {"scheme": "udp", "ports": [[40000,40100]], "active_ports": []}
  ]
}
```

| 字段 | 含义 | 规则 |
| --- | --- | --- |
| `id` | 节点唯一 ID | 不填由 mgr 分配；全局唯一 |
| `labels` | 多维分类标签 | 如 `region`/`env`/`role`；用于选择与策略，不是隔离边界 |
| `inner.scheme` | 网中网 link 传输 | `quic` / `tcp`；也是节点的首选传输 |
| `inner.external_addr` | 公网地址（含端口） | IP echo + `public_udp_port/public_tcp_port`；空 = passive |
| `inner.internal_addr` | 内网地址（含端口） | 同 VPC/同内网直连优先；可为空 |
| `service[].scheme` | 可代理的协议 | v1 只支持 `tcp` / `udp` |
| `service[].ports` | 端口范围数组 | `[[start,end],...]`，**闭区间、含首尾**；入站是监听端口，出站是**源端口**许可范围（不是目标端口） |
| `service[].active_ports` | 已占用的入站端口 | endpoint 本地维护；mgr 只汇总展示，不做分配 |

语义：

- `labels` 是标签，不是网络：全局时延矩阵覆盖所有节点，跨标签通信默认允许、策略可禁。
- `inner` 是网中网连接信息。
- `service` 同时描述**入站和出站**：
  - 入站：在这些 `scheme + ports` 上 listen，端口由调用方选、endpoint 校验后绑定，计入 `active_ports`；
  - 出站：允许替网内节点访问外部网络，且**源端口必须落在这些区间内**；不租监听端口、不占 `active_ports`。
- `ports` 是闭区间数组：`[20000,20100]` 含 20000 和 20100，共 101 个端口。
- `active_ports` 只记录**入站监听**已占用的端口；调用方先读快照避让，endpoint 权威校验范围/占用/策略，冲突返回 409；快照有秒级滞后，属乐观并发。
- HTTP 不单独建模：HTTP 是 TCP 载荷，`scheme: tcp`。
- `external_addr` 空 → passive：只主动连公网 proxy，别人经附着点访问。
- 地址变化（NAT 重绑定/换网卡）→ 重新 PUT 整条记录；心跳 10s；30s 未更新 offline；优雅退出 DELETE。
- 写入必须 mTLS + 节点身份；只能写自己的 `id`。
- `service[]` 是代理能力，不是 4.1 里的 `Service` 别名；后者 v1 不做。

### 4.5 数据所有权

| 数据 | 写入者 | 读取者 | 一致性 |
| --- | --- | --- | --- |
| 节点成员 | mgr（leader） | mgr、proxy（通过快照） | 流判定，30s 摘除 |
| 链路指标 | mgr（聚合后） | proxy | 最终一致，10s |
| 服务定义 | mgr API / GitOps | mgr、endpoint | 强一致（etcd） |
| 配置 | mgr API / GitOps | 节点 | 强一致 + watch |
| 证书 | mgr CA | 节点 | 强一致 |
| 审计 | mgr | 审计系统 | 只追加 |

---

## 5. 注册中心与配置中心

### 5.1 选型对比

| 维度 | etcd | Nacos 2.x | Consul |
| --- | --- | --- | --- |
| 一致性模型 | CP（Raft） | AP（Distro）+ CP（Raft，可选） | CP（Raft）+ LAN gossip |
| 服务发现 | 需自建语义（watch + 成员记录） | 原生（临时实例、心跳、权重） | 原生（健康检查、DNS） |
| 配置中心 | KV + watch，无 UI | 原生，有 UI/版本/回滚/灰度 | KV + UI |
| 客户端 | Go 原生，轻 | Java 为主，Go SDK 一般 | Go 原生 |
| 运维 | 简单，单二进制 | JVM、MySQL（可选）、端口多 | 中等 |
| 鉴权 | mTLS + RBAC（较粗） | 内置 auth + token（需正确配置） | ACL token（较完善） |
| 适合本场景 | ✅ 成员/配置/选主 | ✅ 若组织已有 Nacos | ◐ 偏重 |
| 公网暴露风险 | 高（协议面大） | 高（曾出现默认 token/鉴权绕过类漏洞，默认配置不安全） | 中高 |

**结论：默认 etcd。** 理由：

1. CloudNet 的"注册"语义不是 Nacos 那种"实例心跳 + 负载均衡"，而是"节点成员 + 拓扑快照"，用 watch + 成员记录表达更自然。
2. mgr 需要选主，etcd 的 concurrency 包直接可用，不用再引入 ZooKeeper。
3. Go 团队维护 JVM 中间件的成本不低。
4. 配置中心的 UI/版本/灰度由 mgr 实现，Nacos 的 UI 优势被抵消。

**什么时候选 Nacos**：组织已经把它当标准中间件、有专职运维、且希望配置管理开箱即用。此时把 Registry 抽象成接口，`etcd` 与 `nacos` 两个实现，语义差异（临时实例 vs lease）在适配层消化。v1 不建议同时支持两套。

**Consul**：如果未来需要多数据中心原生支持、或需要 DNS 接口做兼容，可作为备选，但比 etcd 重。

**复用现有 etcd**：使用独立前缀 `/cloudnet/`、独立用户/角色（key-range 权限）、连接数与 QPS 限额、独立 watch；不与高写入业务共用同一集群；确认版本 ≥3.5、开启 auth、有快照备份。共享集群时，CloudNet 的写入必须能被限流和隔离。

### 5.2 Registry 抽象

```go
// internal/registry
type Store interface {
    // 节点成员
    PutNode(ctx context.Context, n Node) (rev int64, err error)
    MarkOffline(ctx context.Context, id string) error
    DeleteNode(ctx context.Context, id string) error
    WatchNodes(ctx context.Context, fn func([]Node)) error

    // 服务与配置
    PutService(ctx context.Context, s Service, cas int64) (rev int64, err error)
    GetConfig(ctx context.Context, scope, key string) (Value, error)
    WatchConfig(ctx context.Context, scope string, fn func(Value)) error

    // 拓扑
    PutSnapshot(ctx context.Context, snap Snapshot) (rev int64, err error)
    GetSnapshot(ctx context.Context) (Snapshot, error)

    // 选主
    Campaign(ctx context.Context, id string) (<-chan struct{}, error)
}
```

v1 只实现 etcd；接口的存在是为了让测试可以用内存实现，也为将来换 Nacos 留口子。

### 5.3 etcd 的安全暴露（重点）

> **已确认（2026-10-29）：采用方案 A**——L4 TLS 代理 + mTLS + 每节点 RBAC，不做 registry gateway。

v0.13 起，节点**直连 etcd**，因为 mgr 可能挂、不能成为注册单点。代价是 etcd 的客户端端口必须对公网可达，这是整个设计里最需要加固的地方。

**暴露方式**：

```text
节点 --mTLS--> L4 TLS 代理（HAProxy/Nginx stream，公网 2379）
                    |
                    +--> etcd client 2379（内网）
etcd peer 2380 只在内网
```

- **L4 代理**：只做 TCP/TLS 透传，不解析 etcd 协议；限连接数、限速率、IP 白名单（可选）；可多实例 + VIP。
- **mTLS**：etcd `--client-cert-auth`，客户端证书 CN = `node_id`；CA 与节点证书同一套 PKI。
- **RBAC**：每个节点一个 etcd role，只能写 `nodes/{id}`、`stats/{id}`，读 `nodes/*`、`config/*`、`topology/*`；禁止写别人的 key，也禁止读 `stats/*`（只有 collector 读）。role 在 Join 时由 mgr 自动创建。
- **认证**：开启 etcd auth，禁用匿名；root 用户只用于 mgr/运维，节点用证书身份。
- **配额**：`--quota-backend-bytes`、最大请求数、每连接 watch 上限；L4 代理限并发连接。
- **审计**：etcd audit log；mgr 记录配置/策略变更。
- **备份**：定期快照 + 异地；恢复演练。
- **DDoS**：L4 代理前可加 Anycast/LB、连接数上限、SYN 防护；etcd 本身不做公网暴露。

**残余风险**（必须接受或另行缓解）：

| 风险 | 缓解 |
| --- | --- |
| etcd 协议面大，watch 长连接被滥用 | 每节点 RBAC + 代理限连接 + etcd 请求限额 |
| 节点证书泄露后可读写自己的 key | 短证书 + CRL + 异常行为告警；不能读别人 key |
| L4 代理被 DDoS | Anycast/LB + 限流；etcd 仍有被拖垮的可能 |
| etcd 故障影响注册 | 数据面 fail-static；etcd 3/5 节点；快照备份 |

> 如果安全评审不接受 etcd 直连公网，退路是**独立的无状态 registry gateway**（不是 mgr）：多副本、mTLS、限流，后端连 etcd。它会让"节点直连 etcd"变成"节点直连 gateway"，但保留 mgr 挂掉不影响注册的性质。

### 5.4 节点注册、lease 与矩阵写入

**注册**：节点启动后连 etcd，创建 lease（TTL 30s），PUT `nodes/{id}`，每 10s `KeepAlive`。进程退出 DELETE；崩溃则 lease 过期，key 自动消失，所有节点通过 watch 看到下线。

**探测结果**：节点每 10s 把"到所有 peer 的 RTT/丢包/路径"写到 `stats/{id}`（一个 key，覆盖写）；不要每个探测包写一次。

**矩阵**：leader collector（v1 嵌在 mgr，`--collector`；etcd 选主；后续可拆独立进程）读所有 `stats/*`，聚合成 `topology/matrix`，每 10s 写一次；节点只 watch `nodes/*`、`config/*`、`topology/matrix`，**不 watch `stats/*`**，避免 200 节点 × 20 次/秒的 watch 放大。

**写放大**（200 节点）：

```text
lease keepalive: 200 / 10s = 20 ops/s
nodes/{id} 更新: 变更时才写，稳态 < 5 ops/s
stats/{id}:      200 / 10s = 20 ops/s
matrix:          1 / 10s
合计 ≈ 45 ops/s，etcd 可承受
```

**故障语义**：

- mgr 挂：注册/转发继续；UI、配置编辑、新证书、矩阵更新暂停；
- collector 挂：矩阵停在上一版；数据面按最后矩阵继续；etcd 选主后新 collector 接管；
- etcd 失去 quorum：不能注册/更新；数据面按最后状态继续；
- 节点挂：lease 过期，watch 删除；其他节点重算路径。

### 5.5 配置分发

配置分四级作用域：`global → network → node → service`，后者覆盖前者。

```yaml
# 逻辑结构
key: proxy.probe.interval
value: "2s"
scope: network/prod
schema: duration
version: 42
updated_by: alice
updated_at: 2026-10-21T10:00:00+08:00
```

- **版本化**：每次写入生成新版本，保留最近 20 版；支持 diff 与回滚。
- **灰度**：按节点标签（region/cloud/version）选择 1% → 10% → 100%，观察指标后推进。
- **校验**：写入前按 JSON Schema 校验；节点侧再做一次防御性校验，非法配置拒绝生效并告警。
- **下发**：节点连上 mgr 时拉全量；之后 watch 增量；mgr 推送 `ConfigUpdate{version, patch}`，节点 ACK 版本。
- **一致性**：节点上报 `applied_version`，mgr 展示"配置收敛率"；长期不收敛的节点告警。
- **敏感配置**：信封加密（KMS/Vault），只有目标节点能解密；etcd 中只见密文；审计记录"谁在何时读取了哪个密钥"。

### 5.6 容量与备份

| 项 | 建议 |
| --- | --- |
| etcd 集群 | 3 节点（生产 5 节点），SSD，独立磁盘 |
| 快照 | 每 30 分钟自动快照，保留 7 天，异地一份 |
| 恢复演练 | 每季度一次，RTO < 30 分钟 |
| 容量规划 | 1000 节点 + 5000 服务 ≈ 数十 MB，远低于 etcd 推荐上限（8GB） |
| 隔离 | 配置与成员可放同一集群；审计/指标不要写 etcd |

---

## 6. 控制面 mgr

### 6.1 职责边界

mgr 是 **Web/管理面**，不是注册网关，也不在数据路径上：

做：

- Web UI / REST API：节点列表、健康、拓扑、矩阵、统计；
- 配置/策略/服务别名的 CRUD（写 etcd）；
- 证书签发/轮转、Join token、审计；
- matrix collector（v1 嵌在 mgr，`--collector`；etcd 选主；后续可拆）。

不做：

- 不承载节点注册/心跳（节点直连 etcd）；
- 不转发业务数据；
- 不作为数据面的单点。

mgr 全部挂掉时：注册、watch、数据转发继续；UI、配置编辑、新证书、矩阵更新暂停。

### 6.2 内部模块

```text
mgr
├── api/          REST + gRPC + WebSocket（UI 实时推送）
├── authn/        OIDC/LDAP、mTLS、join token
├── authz/        RBAC + 对象级校验 + CEL 策略
├── registry/     etcd 访问、缓存、watch
├── topology/     图构建、指标聚合、快照发布
├── pki/          CA、CSR 签发、CRL、轮转
├── config/       配置版本、灰度、校验
├── audit/        审计事件
└── ui/           Web 静态资源 + BFF
```

### 6.3 API 设计

**面向 UI/自动化的 REST**（前缀 `/api/v1`）：

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/networks` | 网络列表 |
| GET | `/networks/{net}/nodes` | 节点列表（支持 role/region/health 过滤） |
| GET | `/networks/{net}/nodes/{id}` | 节点详情（含链路指标） |
| PUT | `/nodes/{id}` | 注册/更新节点（4.4 记录） |
| DELETE | `/nodes/{id}` | 注销节点 |
| POST | `/nodes/{id}/heartbeat` | 心跳/续约 |
| GET | `/nodes?label=region=hk&label=role=edge` | 按 labels 过滤节点 |
| POST | `/nodes/{endpoint}/leases` | 申请端口租约（调用方指定端口，endpoint 校验） |
| GET | `/nodes/{endpoint}/leases` | 当前租约列表 |
| DELETE | `/nodes/{endpoint}/leases/{id}` | 释放租约 |
| POST | `/networks/{net}/nodes/{id}/drain` | 优雅摘除 |
| PATCH | `/networks/{net}/nodes/{id}/transport` | 修改传输/连通模式（desired） |
| GET | `/networks/{net}/topology` | 拓扑图（节点+边+指标） |
| GET | `/networks/{net}/topology/matrix` | 延时/丢包矩阵 |
| GET/POST | `/networks/{net}/services` | 服务列表 / 创建 |
| GET/PUT/DELETE | `/networks/{net}/services/{svc}` | 详情 / 更新 / 删除 |
| GET/POST | `/networks/{net}/services/{svc}/providers` | 提供者列表 / 新增 |
| PUT/DELETE | `/networks/{net}/services/{svc}/providers/{id}` | 更新权重 / 摘除 |
| GET/POST | `/networks/{net}/listeners` | 监听器列表 / 创建 |
| GET/PUT/DELETE | `/networks/{net}/listeners/{id}` | 详情 / 更新 / 删除 |
| GET/POST | `/networks/{net}/policies` | 策略列表 / 创建 |
| PUT/DELETE | `/networks/{net}/policies/{id}` | 更新 / 删除 |
| GET | `/networks/{net}/config/{scope}` | 配置读取 |
| PUT | `/networks/{net}/config/{scope}/{key}` | 配置写入（带版本） |
| POST | `/networks/{net}/join-tokens` | 签发入网 token |
| GET | `/networks/{net}/audit` | 审计查询 |
| GET | `/healthz` `/readyz` `/metrics` | 运维端点 |

> v1 单网络：节点注册/租约接口省略 `/networks/{net}` 前缀；多环境用 `labels.env` 区分。

> v0.13：节点注册/心跳/配置 watch 直连 etcd；下面的 gRPC 仅保留 `Join` 用于签发证书，`Connect` 是 M0 过渡，M1 删除。

**面向节点的 gRPC（仅 Join/证书）**：

```proto
service ControlPlane {
  rpc Join(JoinRequest) returns (JoinResponse);
  rpc Connect(stream NodeEvent) returns (stream ControlCommand);
}

message NodeEvent {
  oneof event {
    Hello hello = 1;
    Heartbeat heartbeat = 2;
    LinkStats link_stats = 3;
    ListenerStatus listener_status = 4;
    ConfigAck config_ack = 5;
  }
}

message ControlCommand {
  oneof cmd {
    TopologySnapshot topology = 1;
    ConfigUpdate config = 2;
    RotateCert rotate_cert = 3;
    Drain drain = 4;
    Ping ping = 5;
    Resync resync = 6;
    SetNodeConfig set_node_config = 7;
  }
}
```

设计要点：

- 一条双向流承载所有控制消息，天然有序、天然保活。
- 消息带 `version`，节点落后太多时 mgr 直接推全量快照。
- 流本身是 mTLS 的，不需要额外签名；但命令带 nonce，防重放。

### 6.4 节点入网握手

节点启动顺序：

1. **对时**：NTP/chrony 同步；上报 `clock_offset`，超过 200ms 告警，超过 1s 拒绝入网。
2. **发现地址**：调用配置的 **IP echo 服务**（HTTPS + token）获取公网 IP；枚举内网 IPv4/IPv6；公网端口默认取监听端口，或由 `public_port` 静态配置。不做 STUN/NAT 类型探测。
3. **注册**：组装 4.4 的记录（`id/labels/inner/service`），随 `Join` 提交；mgr 校验地址、端口、labels 后落 etcd。
4. **接入**：拿到证书后连 etcd，创建 lease、PUT `nodes/{id}`、每 10s keepalive；之后进入探测/矩阵上报。

```mermaid
sequenceDiagram
    autonumber
    participant N as 节点
    participant M as mgr
    participant E as etcd

    N->>N: 生成密钥对，构造 CSR
    N->>M: Join{token, csr, node_info}
    M->>E: 校验 token 哈希（一次性、TTL、绑定网络/角色）
    E-->>M: OK
    M->>M: 校验 CSR，签发节点证书（v1 7d，SPIFFE SAN）
    M-->>N: JoinResponse{cert, ca_chain, mgr_endpoints}
    N->>E: 连 etcd（mTLS），建 lease、PUT nodes/{id}
    M->>E: PutNode()；清理该节点旧记录
    M-->>N: TopologySnapshot{v1} + ConfigSnapshot
    loop 每 10s
        N->>M: Heartbeat{load, listeners, applied_version}
    end
    loop 每 10s
        N->>M: LinkStats{peer, rtt, loss, jitter}
    end
```

安全细节：

- **Join 走单向 TLS + token，不需要客户端证书**；签发后节点用证书连 etcd，所有 etcd RPC 都是 mTLS。
- join token 是 **JWT**（HS256/EdDSA）：claims `{sub=node_id, jti, exp, aud=join, labels}`；mgr 只存 `jti` 的哈希/TTL，Join 时用 etcd 事务消费一次，重放返回 401。
- 证书 v1 7d，节点在剩余 1/3 时通过 mgr API 轮转；mgr 不可用则等到恢复，已有证书在到期前继续可用。
- **Token 是入网许可，证书是节点身份**：token 只用于 Join；证书用于 etcd mTLS 和 proxy 之间的 mTLS。
- 首次入网可选择"人工审批"模式（`approval: manual`），适合高安全场景。

### 6.5 拓扑与时延矩阵的聚合与下发

- 每个 proxy 上报**到所有 peer 的探测结果**（有向对：rtt、loss、jitter、是否直连、当前路径），不是只报邻居。
- leader 汇总成两张 N×N 矩阵：
  - `link_matrix`：**实际可用的边**（直连 link，或 passive 节点到附着 proxy 的边）的实测 RTT，没有边为 ∞；Dijkstra 的边权来源。
  - `path_matrix`：端到端实测 RTT 与当前路径；用于校验选路、发现"该建直连"的对。
- 每 10 秒检查一次是否有变化；有变化才发布，版本号 = etcd revision。
- `active_ports` 变化不等待 10s 矩阵：endpoint 1s 去抖上报，mgr 通过控制流即时推 delta，目标 <2s 可见。
- 分发采用"全量 + 增量"：节点首次连接或落后超过 1 个版本 → 全量；否则只发变化的矩阵项（delta），全量每 5 分钟兜底一次。
- 快照内容：节点元信息、link/path 矩阵、区域、服务位置、策略列表与版本、配置版本；不包含逐流统计。
- 规模：N=200 时两张矩阵各约 4 万个有向项，二进制 + zstd 合计约 300–500 KB；delta 通常 < 30 KB。N>200 走 8.6 的分层降采样。

### 6.6 高可用

| 项 | 方案 |
| --- | --- |
| mgr 副本 | 3 副本，可水平扩展；聚合状态只在 leader，可从节点上报重建 |
| 选主 | etcd concurrency，lease 6s，任期内每 2s 续约；故障接管 < 6s |
| 读请求 | 任意副本，读本地缓存 + etcd watch |
| 写请求 | 转发给 leader，或 leader 直连 |
| 会话保持 | 节点与 mgr 用长连接，LB 用 source hash；重连可换副本 |
| 升级 | 滚动，先摘 follower，再切 leader；节点自动重连 |
| 脑裂 | etcd 保证单一 leader；旧 leader 失联后停止写入 |

leader 接管固定三步：**fence → resync → rebuild**。fence 用单调 epoch 写入 etcd，旧 leader 的写请求被拒绝；resync 由 leader 协调所有副本，让各自连接的节点重放 Hello/LinkStats；rebuild 重建服务、策略、拓扑索引，并把 etcd 中与内存不一致的节点标记 offline。整个过程目标 < 10s，期间控制面只读。

### 6.7 Web UI 信息架构

| 页面 | 内容 |
| --- | --- |
| 总览 | 网络健康、节点在线率、异常链路、流量趋势、最近事件 |
| 拓扑 | 力导向/地理图，边显示 RTT/丢包，可下钻到节点 |
| 链路矩阵 | N×N 热力图，支持 RTT/丢包切换，点击看历史 |
| 节点 | 列表 + 详情（角色、区域、版本、负载、监听器、证书到期、传输/连通模式 desired/applied、附着 proxy） |
| 服务 | 服务定义、提供者、健康、QPS、错误率 |
| 监听器 | 端口、协议、绑定 endpoint、策略 |
| 策略 | 可视化编辑 + CEL 高级模式，影响面预览 |
| 配置 | 版本、diff、灰度、回滚、收敛率 |
| 证书 | 到期提醒、轮转记录、吊销 |
| 审计 | 按人/对象/时间检索，导出 |

实现建议：mgr 内置静态资源服务，单二进制交付；前端用团队现有栈（React/Vue 均可），拓扑图用 Cytoscape/G6，链路矩阵用 Canvas 自绘；数据走 REST + WebSocket 增量推送。REST 接口用 OpenAPI 3 描述，生成服务端 stub 与前端 client，避免手写两套类型。

---

## 7. 数据面 proxy

### 7.1 Link 与隧道

- 两个 proxy 之间默认维持**一条活跃 QUIC 连接**（link），双向复用；跨区高吞吐链路可按需 shard 成 2–4 条，降低单连接 cwnd 耦合、利用多核。
- **谁发起**：节点上线后按快照里的邻居集合主动拨号；双方同时拨号时按 `node_id` 比较去重（小 ID 侧保留 listener 角色），避免出现两条 link。
- **按需建链**：源路由只使用快照中已存在的边；若下一跳 link 不存在，入口在 1s 内尝试建链，失败则把该边标记为不可用并重算，不阻塞在控制面。
- **探测是全对，连接不是全 mesh**：每个节点探测所有 peer（可经其他 proxy 转发），但直连 link 按需建立——矩阵显示某对直连有显著收益时才建，避免 O(N²) 条连接。
- link 上承载：控制帧（心跳、能力协商）、流（TCP 会话）、数据报（UDP 会话）。
- link 有状态机：`Init → Handshaking → Active → Degraded → Closed`。
- 每条 link 记录：对端 node_id、路径类型（direct/transit）、RTT、丢包、建立时间、最后活动时间。

### 7.2 传输选型

| 方案 | 优点 | 缺点 | 结论 |
| --- | --- | --- | --- |
| **QUIC（quic-go）** | TLS 1.3 内置、流间无队头阻塞、流控、Go 生态成熟；连接迁移仅限本地地址变化 | CPU 开销高于内核路径、UDP 可能被封 | ✅ 已确认 |
| WireGuard | 内核态性能好、成熟 | L3 语义、需要 IPAM、NAT 穿透要另做、用户态性能一般 | 备选（L3 模式） |
| 自研 UDP + Noise | 完全可控、可做多路径 | 加密/拥塞/重传/MTU 全自己做，坑极多 | ❌ |
| TCP + TLS + yamux | 穿透防火墙 | HOL、队头阻塞、延迟差 | 仅作 UDP 被封时的回退 |

**v1 决定：QUIC 为主，TLS/TCP 为回退。** 两者共用同一套帧协议，link 层抽象：

```go
type Transport interface {
    OpenStream(ctx context.Context) (Stream, error)
    AcceptStream(ctx context.Context) (Stream, error)
    SendDatagram(b []byte) error
    ReceiveDatagram() ([]byte, error)
    CloseWithError(code uint64, msg string) error
}
```

回退触发条件：UDP 4433 连续 5 次握手失败，或 ICMP port unreachable，或探测显示 UDP 被限速。回退后仍能工作，只是吞吐与延迟变差。

### 7.3 帧格式

固定头 40 字节（8 字节对齐），TLV 扩展：

| 字段 | 长度 | 偏移 | 说明 |
| --- | --- | --- | --- |
| ver | 1 | 0 | 协议版本，当前 1 |
| type | 1 | 1 | OPEN / DATA / FIN / RST / DATAGRAM / PING / PONG / UNREACH |
| flags | 2 | 2 | SYN、ACK、FIN、RETRANSMIT、TRACE |
| hdr_len | 2 | 4 | 固定头 + TLV 的总长度 |
| reserved | 2 | 6 | 对齐，置 0 |
| session_id | 8 | 8 | 端到端会话 ID，入口生成，64 位随机 |
| stream_id | 4 | 16 | 会话内流 ID，每跳可重映射 |
| seq | 4 | 20 | 帧序号，用于重排与丢包统计 |
| dst_node | 4 | 24 | 目标节点索引 |
| src_node | 4 | 28 | 源节点索引 |
| ttl | 1 | 32 | 剩余跳数，防环 |
| hops | 1 | 33 | 已走跳数，配合 hop_list |
| reserved2 | 2 | 34 | 对齐，置 0 |
| payload_len | 4 | 36 | 载荷长度 |
| TLV | 变长 | 40 | hop_list / traceparent / error_code |

固定部分 40 字节，TLV 之后是 payload。为什么 node_id 用 32 位索引而不是 UUID：帧头要小、要快；映射表由 mgr 在快照里下发，节点重启后重新同步。

### 7.4 会话与流

| 概念 | 映射 |
| --- | --- |
| TCP 连接 | 一个 session + 一条双向 stream |
| UDP 五元组 | 一个 session + DATAGRAM 帧（无流） |
| HTTP/1.1 keep-alive | 一条 stream（连接级）或每请求一条（L7 模式） |
| HTTP/2 / gRPC | 作为 TCP 透传，一条 stream |
| WebSocket | 一条 stream，升级后透传 |

- **OPEN**：携带目标服务、目标端口、**源身份 + 身份断言（签名 token）**、trace 上下文、可选的首包数据。出口必须验签，不能只信 `src_node`（可伪造）。
- **DATA**：带 seq；接收端按 seq 重组（QUIC 已保证有序，此处的 seq 用于跨跳重排与丢包统计）。
- **FIN/RST**：半关闭与异常终止；RST 带错误码（对端拒绝、服务不存在、策略拒绝、超时）。
- **背压**：每一跳只在 DOWNSTREAM 可写时读取 UPSTREAM，QUIC 流控逐跳传递；中间 proxy 不缓存整包。

会话表：

```go
type Session struct {
    ID        uint64
    Service   string
    SrcNode   uint32
    DstNode   uint32
    Path      []uint32      // 源路由
    Streams   map[uint32]*StreamState
    CreatedAt time.Time
    LastSeen  time.Time
    BytesIn   atomic.Uint64
    BytesOut  atomic.Uint64
}
```

超时：TCP 空闲 10 分钟（可配）；UDP 空闲 60 秒；半关闭后 30 秒；异常路径 5 秒。

### 7.5 转发语义

**TCP**

1. 入口收到 `OPEN`，校验策略与目标存在，附上签名的身份断言。
2. 算路，逐跳建 stream；出口 proxy 验签、按策略复核，然后通过**本地 UDS** 把 `OPEN` 交给同机 endpoint。
3. endpoint 连接后端（`127.0.0.1:8080` 或配置的 backend 地址），双向 `io.Copy`；支持 `splice`（Linux）可选。
4. 任一端 FIN → 半关闭；两端都 FIN → 回收。
5. 后端拒绝 → `RST{code=REFUSED}`，逐跳回传，入口向客户端返回 RST。

**UDP**

- 每个五元组一个 session；入口维护 `(srcIP,srcPort,dstService)` → session 映射。
- 数据用 QUIC DATAGRAM，不重传；乱序由应用协议自己处理（DNS/QUIC/游戏协议都能接受）。
- 出口 endpoint 用一个 UDP socket 发往后端，回包按 session 映射回来。
- 超过 path MTU 的报文：分片（带分片头）或丢弃并回 `UNREACH{code=TOO_BIG}`；v1 默认分片，重组缓冲 60 秒。

**HTTP**

- `proto: http` 的 listener 在 endpoint 做 L7 解析，按 Host/Path 路由到不同 Service。
- 支持 HTTP/1.1、HTTP/2、WebSocket、gRPC 透传。
- 头处理：注入 `X-Forwarded-For`、`X-Forwarded-Proto`、`X-CloudNet-Session`；可配置超时、重试、限流。
- 响应体流式转发，不整包缓冲；大文件走流式。

### 7.6 NAT 穿透

1. **候选地址收集**：本地网卡地址；调用 IP echo 服务获取公网 IP；公网端口默认取监听端口，或由 `public_port` 静态配置；UPnP/NAT-PMP（可选）。候选同时支持 IPv4/IPv6。

> HTTP echo 只能给出公网 IP，给不出 UDP 端口映射（HTTP 的源端口是 TCP 临时端口，不能用于 QUIC）。若 NAT 不保持端口，直连会失败，走 passive/附着；需要固定映射时，在节点配置里写死 `public_udp_port` / `public_tcp_port`（UDP 与 TCP 的 NAT 映射可能不同，必须分开配）。
2. **候选交换**：节点把候选列表上报 mgr，mgr 随快照/按需下发给对端。
3. **打洞**：双方同时向对方候选地址发 QUIC Initial（或专用 PUNCH 帧）；命中则握手，失败按 200ms/500ms/1s 重试。
4. **判定**：握手成功 → 记录一条候选直连边；连续失败 5 次（约 5s）→ 该对暂不建直连，走矩阵里的转发路径。
5. **按矩阵决定是否升级**：若直连能把该对时延降下来，后台继续打洞；成功后**新流**可以走直连，存量流保持在原路径（v1 不主动切换）。
6. **去重**：双方同时打洞成功会产生两条连接，按 node_id 仲裁保留一条（小 ID 为 listener 侧），另一条关闭。
7. **不必打洞的节点**：只能出站的 NAT/CGNAT 直接配置为 `passive`（见 7.10），经公网 proxy 附着，不参与打洞。

v4-only 与 v6-only 的节点无法直连时，由双栈公网 proxy 桥接。NAT64/DS-Lite 环境不做特殊适配，统一走转发路径。

打洞成功率经验值：全锥/限制锥 NAT 约 80–90%；对称 NAT + 对称 NAT 接近 0；CGNAT 下更低。因此中间转发是**正常路径**，不是兜底；passive 节点只能经附着 proxy。

### 7.7 中间转发与路径切换

- 路径中间的 proxy 由入口按 `link_matrix` 算路选出；**没有独立的 relay 角色**，任何 `transit=true` 的 proxy 都可以在路径中间转发。
- 转发按 `hops` 游标取下一跳，`hop_list` 不变，只递减 `ttl`；不解析 payload，按 session 做流控。
- 计费/配额：中间 proxy 记录每会话字节数，超限降速或拒绝。
- 路径切换：
  - **新流**直接走新路径。
  - **老流**：v1 不做无缝切换，TCP 会断（业务重试/重连）；v2 若要无感，必须在 link 层做"双路径 + 序号重排"，而不是依赖 QUIC 迁移。
  - **明确结论**：QUIC 连接迁移只能改变本地地址/路径，不能改变对端；中间转发→直连是换对端，quic-go 的迁移覆盖不了。RFC 9368 multipath QUIC 可以，但 quic-go 未支持。v1 因此不把"无缝切换"作为承诺。

### 7.8 拥塞、流控与背压

- 每条 QUIC 连接独立拥塞控制（CUBIC/BBR 可选，quic-go 支持配置）。
- **单连接共享 cwnd**："流间无 HOL"不等于连接级无 HOL；一次丢包会同时压所有会话。跨区高吞吐链路要 shard 成多条 link，或按目的节点/区域分组，避免 10 万流挤一条连接。
- 每条 stream 独立流控窗口：默认 64KB，按 BDP 自适应，按需分配（不是一次性预占）。
- 全局并发流上限 50k/连接；内存水位 80% 触发准入控制，新流返回 `RST{code=RESOURCE_LIMIT}`。
- 中间 proxy 不缓存完整报文，只做转发；缓冲区上限 1MB/会话，超限降速。
- 公平性：按会话轮询调度，避免大流饿死小流；可选 WFQ（只能缓解调度，不能消除共享 cwnd）。

### 7.9 MTU 与分片

- QUIC 初始 MTU 1200，开启 DPLPMTUD 后探测到 1400–1500。
- 覆盖层单帧上限 1200 字节（保守），UDP 大包在覆盖层分片。
- TCP 不受影响（字节流）。
- 隧道内的 TCP MSS 建议 clamp 到 1200，避免外层分片。

### 7.10 节点传输与连通模式（管理面可改）

每个节点有两组可配置属性，写在 etcd 配置里，节点 watch 后热生效，Web UI 可改：

| 属性 | 取值 | 说明 |
| --- | --- | --- |
| `transport` | `quic`（默认）/ `tcp-tls` / `auto` | 该节点 link 的首选/强制传输；`tcp-tls` 用于 UDP 被封的网络 |
| `connectivity` | `active` / `passive` / `auto` | `active` 可被拨入；`passive` 只主动连公网 proxy（附着点）；`auto` 先试 active，失败转 passive |

**passive（只主动连接）**

- 节点启动后主动连 etcd（控制流）和一个或多个**公网 proxy**（附着点，数据面），保持长连接；也可以主动向其他 peer 建 link。
- 其他节点发给它的数据，先到附着 proxy，再沿这条已建立的连接下行；该节点不需要公网入口。
- 注册信息记录 `connectivity=passive`、`attachment=<proxy_id>`；寻路时到它的路径可以经附着 proxy，也可以走它主动建立的直连 link。
- 它**仍然承接转发**：passive 只描述入站方式，不限制它在已有 link 之间转发流量。
- 时延探测仍按全对进行：passive 节点通过附着 proxy 或已建 link 探测其他节点，矩阵记录端到端 RTT。
- 附着 proxy 由 mgr 按"公网可达 + 带宽 + 与节点 RTT"选；可配 1 主 1 备。

**transport 切换**

- mgr 写 desired（例如 `transport=tcp-tls`），节点收到后 **make-before-break**：先建新传输并上报可用，等 peers 切换或超时，再关旧传输。
- UI 显示 `desired / applied / 实际生效时间`；失败自动回滚并告警。
- 每条 link 独立协商：双方都允许 QUIC 时优先 QUIC；任一方强制 `tcp-tls` 则用 TCP；节点可以同时有 QUIC link 和 TCP link，不算路径分裂。
- 切换期间已有会话尽量保持；无法保持的，按 7.7 的规则处理（新流走新传输，老流自然结束）。
- 每条 link 只用一种传输，避免同一条 link 内混用。

**为什么需要**

- 某些国家/云封 UDP → 只能 TCP；
- 节点在 NAT/CGNAT 后只能出站 → passive；
- 排障时可临时把某节点切到 TCP 做对比，观察 RTT/丢包变化。

**约束**

- passive 节点的下行带宽受附着 proxy 配额限制；
- passive 不能作为别人的附着点（没有公网入口），但可以作为路径中间的转发节点；
- 默认同时监听 QUIC 与 TCP（`4433/udp`、`4433/tcp`），`transport` 只决定本节点 link 的选型策略；只想开一种时，对端必须支持该种。

---

## 8. 寻路

### 8.1 全对探测与全局时延矩阵

**目标**：每个节点都知道到其他所有节点的实测时延；寻路不预设"直连优先"，而是选全局最小时延路径。

- **探测范围**：所有节点两两之间（N×(N-1) 个有向对），不是只探邻居。双向探测，既得 RTT，也能发现链路不对称。
- **探测方式**：
  - 有直连 link 的对：直接在 link 上发 `PING`。
  - 没有直连 link 的对：由入口封装端到端 `PING`，沿当前最优路径转发，出口回显，得到 path RTT。
- **周期**：默认 **10s**，带 ±20% 抖动；`probe.interval` 放配置中心，可按 network/节点组覆盖；N>200 降采样时可调到 30s。探测包 < 64 字节。
- **计算**：4 个时间戳，`RTT/offset/OWD` 同前；连续 3 次丢失标记**该对**不可达（不是整条 link down）。
- **链路存活**：QUIC keepalive 1s；直连 link 连续 3 次 PING 失败或 QUIC close → 判 down，立即本地重算。
- **上报**：节点每 10s 把变化的 `(peer, edge_kind, edge_rtt, path_rtt, loss, jitter, path)` 批量上报 mgr；不逐包上报。
- **聚合**：mgr 维护 N×N 的 `link_matrix` 与 `path_matrix`；EWMA 平滑，抑制抖动。
- **下发**：矩阵带版本号，每 10s 增量下发/拉取；节点缓存全局矩阵。
- **成本**：探测包速率 ≈ N(N-1)/T。N=200、T=10s 约 4k pps；N=500、T=30s 约 8.3k pps。这是本设计最主要的扩展性约束；v1 用 N≤200 的全矩阵，更大规模走 8.6 的分层。
- **本地快速重路由**：入口检测到直连 link down 后立即在本地矩阵上重算；矩阵版本更新后再全局校正。

**关于单向延时**：严格意义上的单向延时需要时钟同步（PTP/NTP）。本设计以 RTT 为主指标，`offset` 用于修正和展示；"单向延时"在 UI 上标注为估计值。如果业务强依赖单向指标，需要部署 PTP 或接受 ±几毫秒误差。

### 8.2 指标模型与矩阵

```go
type EdgeKind int

const (
    EdgeNone   EdgeKind = iota // 无可用边
    EdgeDirect                  // 直连 link
    EdgeAnchor                  // passive 节点到附着 proxy 的边
)

type PairMetrics struct {
    Peer        uint32
    Edge        EdgeKind
    EdgeRTTms   float64   // 直连/附着边 RTT；EdgeNone 时为 0
    PathRTTms   float64   // 端到端 RTT（经当前最优路径）
    JitterMs    float64
    LossRatio   float64
    Path        []uint32  // 当前路径（校验/展示）
    UpdatedAt   time.Time
}
```

- 每个节点维护以自己为源的 N×N 视图，写到 etcd `stats/{id}`，由 leader collector 聚合成全局矩阵。
- `link_matrix` 含直连边与 passive 附着边，供 Dijkstra 使用；`path_matrix` 含端到端结果，供校验与 UI。
- 边权：

```text
w = link_rtt_ms
  + loss_ratio * 1000
  + jitter_ms * 0.5
  + egress_cost * 0.1
  + transit_load_penalty (0..N)
```

- **没有固定的 transit_penalty**：中间 proxy 是普通节点，是否经过它由总时延决定；否则又会退化成"直连优先"。
- 权重可按策略调整（成本优先/时延优先），默认纯时延。
- **上报路径**：proxy → etcd `stats/{id}`（10s 覆盖写）→ leader collector 聚合 → `topology/matrix`（版本化）→ 节点 watch。探测是 O(N²)，但上报只写聚合结果，不逐包写。

### 8.3 图与算法

- 图：`G = (V, E)`，V 为节点，E 为**实际存在的 link**（直连边，或 passive 节点到附着 proxy 的边）；边权来自 `link_matrix`。
- 算法：Dijkstra（单源最短路），按总时延排序；**不设直连优先，也不设区域硬约束**。区域只作为同权时的 tie-breaker。
- 约束：
  - 最大跳数 8。
  - 避开 load > 80% 的节点。
  - 已 down 的边不参与计算。
- 计算位置：**入口本地计算**，使用全局矩阵；N≤200 时单次 Dijkstra 可忽略。
- 缓存：目标 → 路径缓存 30s；矩阵版本变化或本节点 link 变化时立即失效。
- 校验：把算出的路径时延与 `path_matrix` 对比；若实测明显更优（例如新直连已可用），触发重算或建链。
- 规模大时按 region 聚合（先到 region gateway，再区内算），见 8.6。

示例：

```mermaid
graph LR
  A[proxy A 上海] -- 12ms --> R[proxy R 香港]
  R -- 28ms --> B[proxy B 法兰克福]
  A -- 210ms --> B
  A -- 35ms --> C[proxy C 新加坡]
  C -- 180ms --> B
```

A→B 直连 210ms；A→R→B 40ms；A→C→B 215ms。选择经香港的 proxy R。

### 8.4 源路由

- 入口把完整路径写进 `hop_list`：`[R, B]`，并置 `hops=0`。
- 入口发送时取 `hop_list[0]`（R）作为下一跳；R 收到后 `hops++`，若 `hops < len(hop_list)` 则取 `hop_list[hops]`（B）转发。
- B 收到后 `hops++` 得 2，等于 `len(hop_list)`，说明自己是出口，解出会话并投递给本地 endpoint。
- `ttl` 每跳减 1，减到 0 丢弃并回 `UNREACH`。
- 防环：hop_list 里的节点 ID 不重复（入口保证）；ttl 兜底。
- 路径失效：中间节点发现下一跳不可达 → 回 `UNREACH{failed_hop}`；入口收到后重算，并对该边打一个短期惩罚（30 秒内不再选）。
- 无状态：中间节点只维护"下一跳 → link"的映射，不维护 per-dst 路由表。

### 8.5 故障检测与切换

| 事件 | 检测 | 动作 |
| --- | --- | --- |
| link 断开 | QUIC close（立即）/ 3 次 ping 超时（约 6s） | 本地立即标记 down 并重算；快照异步更新 |
| 节点宕机 | etcd lease 过期（30s） | 从拓扑移除，服务提供者摘除 |
| 转发过载 | 中间 proxy 上报 load > 80% | 新流避开，老流保持 |
| 区域故障 | 同区域多个节点同时失联 | 触发告警，流量切到其他区域 |
| 后端不健康 | endpoint 健康检查失败 | provider 摘除，重试其他 provider |

切换目标：新流在本地重算后 1s 内走新路径（QUIC close 时立即）；已有 TCP 流可能中断（v1 接受）。故障检测上限约 6s（PING 超时），QUIC close 则立即。

### 8.6 规模优化

全对探测是 O(N²)，必须给出退路：

| 规模 | 探测 | 矩阵 | 连接 |
| --- | --- | --- | --- |
| ≤ 200 | 全对，10s（可配） | 全量 link + path | 按需直连 + 附着 |
| 200–500 | 区内全对；区间抽样/30s | 区内全量 + 区间聚合 | 区内按需，区间经 gateway |
| 500–2000 | 区内全对；区间只探 gateway | 分层矩阵 | region gateway 互联 |
| > 2000 | 分层/联邦 | 分区矩阵 | 多网络拆分 |

- 探测包速率 ≈ N(N-1)/T；N=200、T=10s 约 4k pps，N=500、T=30s 约 8.3k pps。
- v1 明确支持 **N≤200 的全对矩阵**；200–500 作为"降采样模式"，只保证区内全对 + 区间 gateway 级矩阵。
- 全对矩阵的收益是"选路准"，代价是探测与分发；不要在没有测量数据前就假设它能撑到几千节点。

v1 目标 **200 节点以内（全对矩阵）**；200–500 只是可选降采样模式。先把语义跑对，再谈规模。

---

## 9. endpoint 终端接入

### 9.1 模型

endpoint 是**外部网络的接入网关**，同时提供入站和出站代理：

- 它声明能代理的协议/端口：`service[{scheme, ports, active_ports}]`；
- **入站**：embed / 其他节点向它租一个外部端口，由它 listen，数据经 overlay 转回租用方；
- **出站**：网内节点可以让它替自己访问外部目标，使用 endpoint 的公网出口；出站不租监听端口，但会从 `service.ports` 里绑定一个源端口。

**入站端口租约（lease）**：

1. 租用方按 `labels` + `service` 能力 + 时延选 endpoint，并从 `ports` 里选一个具体端口；
2. `POST /nodes/{endpoint}/leases`，带 `{scheme, port, ttl}`；
3. endpoint 校验：`scheme` 在 `service` 里、`port` 在 `ports` 区间内、`port` 未被占用、策略允许；
4. 校验通过 → bind；成功则写 `active_ports` 并返回 lease；失败返回 409 + 原因（`PORT_IN_USE` / `PORT_NOT_ALLOWED` / `SCHEME_NOT_SUPPORTED` / `POLICY_DENIED`）；
5. 外部客户端访问 `public_ip:port` → endpoint → overlay → 租用方；
6. 释放 / TTL 到期 / endpoint 故障 → 端口回收，`active_ports` 移除。

**mgr 不选端口**：只做鉴权、审计、把请求转给 endpoint、汇总 `active_ports`。

共享公网 IP 时，embed 先读 etcd watch 到的注册快照里的 `ports/active_ports`，选一个看起来空闲的端口；endpoint 是**权威校验点**，冲突返回 409，embed 刷新快照后换端口/换 endpoint 重试。mgr 不做软校验，也不分配端口。

`active_ports` 变化走控制流即时推送（1s 去抖），不等待 10s 矩阵快照；即使如此仍有秒级窗口，冲突以 endpoint 校验为准。

跨 endpoint 的同端口冲突 endpoint 本地看不到，是残余风险：这种冲突通常不会返回 409，而是在 NAT/连接阶段表现为失败/超时。

**出站**：租用方 `DialVia(endpoint, target, scheme, sourcePort)`，自己选源端口；endpoint 校验 `sourcePort` 在 `ports` 内、未被占用、策略允许，然后 bind 源端口并 connect。**源端口不可复用**：同一 `(scheme, sourcePort)` 在占用期间，第二条出站请求直接报错；并发上限 = 区间内不同源端口数。

v1 只支持 tcp/udp；HTTP 作为 TCP 载荷透传，不做 L7 解析。endpoint 必须与本地 proxy 同机/同 Pod。

寻址以 `node_id:port` 为主；`Service` 是可选别名/LB 层（v2）。

### 9.2 监听器类型

| 类型 | 说明 | 典型场景 |
| --- | --- | --- |
| `tcp` | 外部 TCP 监听，L4 透传 | 数据库、Redis、HTTP（作为 TCP 载荷） |
| `udp` | 外部 UDP 监听，数据报 | DNS、游戏、QUIC 后端 |

`http` / `https` / `tls` / `unix` 属于 v2；v1 不解析 L7，也不终止 TLS（需要时由租用方自己做）。

### 9.3 入站策略

在 listener 上组合：

1. **网络策略**：只允许指定来源网络/区域。
2. **身份策略**：只允许指定 Service/节点身份（mTLS SAN）。
3. **L7 策略**（v2）：方法、路径、Header、JWT claim；v1 不做。
4. **限流**：QPS、并发连接、单 IP 连接数。
5. **认证**：mTLS 客户端证书、JWT、Basic（仅内网）、IP 白名单。

策略用 CEL 表达，示例：

```yaml
apiVersion: cloudnet/v1
kind: AccessPolicy
metadata:
  name: web-to-payments
spec:
  from:
    services: ["web.frontend"]
  to:
    services: ["payments.api"]
    ports: [8080]
  action: allow
  conditions:
    - "source.region == 'cn-shanghai'"
    - "request.method in ['GET', 'POST']"
    - "request.path.startsWith('/v1/')"
```

### 9.4 出站

- 本地业务可通过 endpoint 提供的本地代理（HTTP CONNECT / SOCKS5 / 透明代理）访问远端服务。
- 也可以由 embed SDK 直接 `Dial(service)`，不经过本地端口。
- 出站同样受策略约束（源身份 → 目标服务）。

### 9.5 提供者选择与负载均衡（v2 可选）

一个 Service 可以有多个 Provider（同一服务的多个 endpoint，可能在不同云）。入口在候选里选一个：

| 策略 | 说明 | 适用 |
| --- | --- | --- |
| 轮询 | 依次分配 | 同构、无状态服务 |
| 最少连接 | 按当前会话数 | 长连接、耗时差异大 |
| 一致性哈希 | 按源 IP / Header / 会话键 | 需要会话保持 |
| 就近优先 | 按拓扑 RTT 选最近的 provider | 多活、读多写少 |

- 健康检查：TCP connect（默认 2s 超时、5s 间隔、连续 3 次失败摘除）或 HTTP `GET /healthz`。
- 摘除后自动重试其他 provider（仅幂等方法）；重试次数与超时在 listener 上配置。
- 权重用于灰度：新版本 provider 权重从 1% 起步，观察错误率后提升。
- 会话保持：同一 TCP 会话粘在一个 provider 上；provider 失效时会话中断，由客户端重连（v1 不做会话迁移）。

### 9.6 HTTP 能力

- 路由：`host` + `path` 前缀/精确匹配，优先级从具体到泛化。
- 重写：路径重写、Header 增删。
- 超时：连接 5s、读 30s、空闲 60s（可配）。
- 重试：仅幂等方法，最多 2 次，跨 provider 重试。
- 可观测：每路由的 QPS、P95、错误码分布。
- 限制：v1 不做请求体缓存、不做 WAF、不做响应压缩协商（交给后端）。

### 9.7 端口生命周期

1. 从 `service.ports` 的闭区间里由 mgr 分配；embed 的本地端口也从 `ports` 选。
2. 绑定前检查冲突（本机 + 网络内 listener 注册表）。
3. 绑定成功后上报 `ListenerStatus{addr, proto, service, state=ready}`。
4. 端口被占用 → `state=error`，mgr 告警，不静默重试。
5. 优雅关闭：停止 accept → 等待存量连接（默认 30s）→ 关闭。
6. embed 申请的端口：租约绑定到 SDK 会话，SDK 退出后回收。

### 9.8 配置示例

最小启动参数（对应 4.4 的注册记录）：

```yaml
id: ep-hk-01
labels: {region: hk}
inner:
  scheme: quic
  external_addr: auto      # 由 IP echo + public_udp_port/public_tcp_port 填充
  internal_addr: auto      # 由网卡探测
service:
  - scheme: tcp
    ports: [[20000, 20100], [30000, 30100]]
  - scheme: udp
    ports: [[40000, 40100]]
```

完整配置：

```yaml
node:
  id: ep-hk-01
  labels: {region: hk}
  role: endpoint
bootstrap:
  mode: join                         # join | static
  join_token: ${CLOUDNET_JOIN_TOKEN} # join 模式：一次性 JWT
pki:
  ca: /etc/cloudnet/ca.pem           # 公共信任锚，两种模式都需要
  cert: /etc/cloudnet/node.pem       # static 预置；join 模式自动写入
  key: /etc/cloudnet/node-key.pem    # static 预置；join 模式自动写入
control:
  mgr: mgr.cloudnet.example.com:443
  state_dir: /var/lib/cloudnet
proxy:
  upstream: unix:///run/cloudnet/proxy.sock
# active_ports 是运行时状态，不写在静态配置里
embed:
  socket: /run/cloudnet/embed.sock
  endpoint: ep-hk-01          # 默认向哪个 endpoint 租端口
  ports: [[20000,20100]]
```

租用方（embed）申请端口：

```go
ln, err := node.ListenVia(ctx, "ep-hk-01", "tcp", []PortRange{{20000, 20100}}) // 含首尾
// ln.Addr() = 123.123.123.123:20003
// endpoint 的 active_ports 增加 20003
```

v1 只做 tcp/udp；HTTP/HTTPS/TLS/L7 路由属于 v2，HTTP 在 v1 就是 TCP 载荷。

---

## 10. embed SDK

### 10.1 三种形态

| 形态 | 说明 | 适用 |
| --- | --- | --- |
| **进程内库（Go）** | 直接链接 `pkg/embed`，与 agent 同进程或 UDS | Go 业务，追求零额外跳 |
| **本地 agent + SDK** | 独立 `cloudnet endpoint` 进程，SDK 通过 UDS 通信 | 多语言、多进程共享 |
| **Sidecar** | K8s 同 Pod 注入 endpoint 容器，SDK 走 localhost | 云原生（v2；v1 裸机不用） |

embed 实例以自己的 `node_id` 注册为**逻辑节点**（端口挂在宿主 proxy 上），因此策略/审计能定位到具体进程；也可以选择复用宿主节点身份。

v1 先做第 2 种（通用），第 1 种作为 Go 的优化路径。

### 10.2 Go API

```go
package embed

type Config struct {
    Network   string
    NodeID    string
    Socket    string        // 本地 agent UDS
    Service   string        // 本进程对外提供的服务名
    Tags      map[string]string
}

type Node struct{ /* ... */ }

func New(ctx context.Context, cfg Config) (*Node, error)

// 要求 endpoint 在 addr 上以 proto 侦听，并把入站连接交给本进程。
// 返回的 Listener.Addr() 是**对外暴露地址**（agent 的绑定地址），不是本地交接地址。
// addr 传 ":0" 时由 agent 从 embed.ports 分配。
func (n *Node) Listen(ctx context.Context, proto, addr string) (net.Listener, error)
func (n *Node) ListenPacket(ctx context.Context, proto, addr string) (net.PacketConn, error)

// 直接访问某个节点的端口（node-first 寻址；不需要先定义 Service）
func (n *Node) DialNode(ctx context.Context, nodeID string, port uint16) (net.Conn, error)

type PortRange struct{ Start, End uint16 } // 闭区间，含首尾

// 向指定 endpoint 申请外部监听端口；返回的 listener 的 Addr 是公网地址。
// 端口冲突返回 ErrPortInUse/ErrPortNotAllowed/ErrSchemeNotSupported；调用方刷新快照后重试。
func (n *Node) ListenVia(ctx context.Context, endpointID, scheme string, ports []PortRange) (net.Listener, error)
func (n *Node) ListenPacketVia(ctx context.Context, endpointID, scheme string, ports []PortRange) (net.PacketConn, error)

// 通过指定 endpoint 出站访问外部目标（使用该 endpoint 的公网出口）。
func (n *Node) DialVia(ctx context.Context, endpointID, network, address string) (net.Conn, error)

// 通过服务名访问远端（可选别名层；内部解析为 node:port）。
func (n *Node) Dial(ctx context.Context, service string) (net.Conn, error)
func (n *Node) DialTimeout(ctx context.Context, service string, timeout time.Duration) (net.Conn, error)

// 需要固定出口协议/源端口时使用选项（v1 支持 tcp/udp；源端口可选）
func (n *Node) DialContext(ctx context.Context, service string, opts ...DialOption) (net.Conn, error)

// 生命周期
func (n *Node) Close() error
func (n *Node) Stats() Stats
```

使用示例：

```go
func main() {
    ctx := context.Background()
    node, err := embed.New(ctx, embed.Config{
        Network: "prod",
        NodeID:  "svc-risk-01",
        Socket:  "/run/cloudnet/embed.sock",
        Service: "risk.engine:9000",
    })
    if err != nil { log.Fatal(err) }

    ln, err := node.Listen(ctx, "tcp", "127.0.0.1:0")
    if err != nil { log.Fatal(err) }
    log.Printf("listening on %s", ln.Addr())

    go func() {
        for {
            conn, err := ln.Accept()
            if err != nil { return }
            go handle(conn)
        }
    }()

    // 主动调用远端
    conn, err := node.Dial(ctx, "payments.api:8080")
    // ...
}
```

### 10.3 本地协议

SDK ↔ agent 走 Unix Domain Socket（`0600`，由 agent 用户持有）。控制面使用 **HTTP/1.1 + JSON**，数据面是裸字节，不经过 protobuf。

```http
POST /v1/listen
Content-Type: application/json

{"scheme":"tcp","addr":"127.0.0.1:0","data_socket":"/tmp/cloudnet-embed-xxx/data.sock"}

→ 200 {"addr":"127.0.0.1:34567","lease_id":"a1b2c3d4e5f60708"}
```

```http
POST /v1/release
{"lease_id":"a1b2c3d4e5f60708"}
```

- 错误用 HTTP 状态码：`400` 参数错误、`409` 端口冲突、`501` 未实现；
- UDP 使用同一 `/v1/listen`，`scheme="udp"`、`data_addr` 指向 SDK 的 UDP socket；
- 完整字段、数据 socket 头格式见 [control-api.md](../../control-api.md)；
- 跨主机不允许：SDK 必须与 agent 同机。

> 2026-10-31 更新：早期版本这里是 gRPC/protobuf；为支持多语言 SDK，已改为 HTTP/JSON，`agent.proto` 删除。数据面不受影响。

### 10.4 数据交接（v1 契约）

agent 持有对外监听 socket；SDK 的 `net.Listener` 是一个**虚拟 listener**：

1. `Listen` → agent 绑定端口（或从 `embed.ports` 分配）→ 返回 `public_addr`。
2. 有连接 → agent accept → 连接 SDK 的 `data_socket`，先写 4 字节 `session_id`，后续字节双向透传。
3. SDK `Accept()` 读掉 4 字节后返回包装了该 UDS 流的 `net.Conn`；`LocalAddr()` 返回 `public_addr`。
4. `Dial` → agent 建 overlay 流 → 通过 `SCM_RIGHTS` 把 socketpair 的一端交给 SDK（Linux/macOS），SDK 包装成 `net.Conn`；非 Go/Windows 回退为 agent 拨本地回环端口 + 双向 copy。

| 方案 | 代价 | 适用 |
| --- | --- | --- |
| UDS 流 + 双向 copy | 2 次拷贝 | v1 默认，跨语言 |
| `SCM_RIGHTS` 传 fd | 少一次拷贝 | Go SDK，Linux/macOS |
| 共享内存 ring | 最快、最复杂 | v2 优化 |

- **UDP**：agent 持有 socket；数据报通过 `SOCK_DGRAM` UDS 传给 SDK，每包带 `{session_id, src_addr}` 头；SDK 的 `ReadFrom` 还原地址。
- **端口语义统一**：只有 `embed.ports` 一个来源（闭区间数组）；`Listen(":0")` 从中分配；租约 30s，SDK 断开即回收。
- **错误**：端口占用返回 `ErrPortInUse`；agent 不可达返回 `ErrAgentUnavailable`；overlay 不可达返回 `ErrNoRoute`。

> 因此 v1 的 SDK **确实在本地 accept/copy**，但它不实现 overlay 转发；overlay 的加密、寻路、重传都在 agent/proxy。10.6 的"SDK 不是数据面"应理解为"不是 overlay 数据面"。

### 10.5 生命周期

- SDK 启动 → 连接 agent → 注册会话（TTL 30s，心跳 10s）。
- `Listen` → agent 绑定端口 → 返回实际地址。
- SDK 崩溃 → agent 检测到 UDS 断开 → 关闭 listener、回收端口、摘除服务。
- 优雅退出 → `Close()` → 停止 accept、等待存量连接、释放端口。
- 端口冲突 → 返回明确错误（`ErrPortInUse`），不做静默换端口。

### 10.6 非 Go 语言

- 提供 C ABI 的 `libcloudnet`（cgo 封装），供 Python/Java/Rust 调用。
- 或直接走 sidecar + localhost gRPC，把"监听端口"的语义映射为"agent 监听、转发到应用端口"。
- 文档里明确：**SDK 不是 overlay 数据面**；它负责本地 accept/交接（v1 会拷贝字节），加密、寻路、重传在 agent/proxy。

---

## 11. 安全设计

### 11.1 信任模型

- **零信任**：不因为节点在同一个 VPC 就信任；每次连接都校验证书身份。
- **身份**：`spiffe://cloudnet/{network}/{role}/{node_id}`，写进证书 SAN。
- **最小权限**：节点只能读自己的配置前缀、只能连策略允许的服务。
- **可撤销**：短证书 + CRL + 主动断开。

### 11.2 PKI

| 项 | 方案 |
| --- | --- |
| 根 CA | 离线保管（HSM/KMS），仅签发中间 CA |
| 中间 CA | v1 由 mgr 持有（文件 0600）；后续 KMS/Vault/step-ca |
| CA 证书 `ca.pem` | 公共信任锚；每个节点 `/etc/cloudnet/ca.pem` |
| 节点证书 `node.pem` | v1 7d，X.509，SPIFFE URI SAN，ECDSA P-256；高安全网络可缩到 24h |
| 节点私钥 `node-key.pem` | 只在节点目录，0600 |
| 轮转 | 剩余 1/3 时通过 mgr API 轮转；static 模式手工替换 |
| 吊销 | CRL + mgr 主动下发 `Revoke` 命令 |
| 备份 | 根/中间 CA 私钥加密备份，双人保管 |

> **CA 私钥 `ca-key.pem` 只在 mgr/CA 主机**：不放 etcd 明文，也不放节点目录。节点目录只放 `ca.pem`（公共）、`node.pem`、`node-key.pem`。
>
> fail-static 的代价：控制面不可达时 CRL 可能过期，被吊销节点在 link 存活期间仍可转发。缓解：证书 TTL 7d（高安全网络 24h + 独立 CA）、mgr 恢复后主动断链。

### 11.3 入网

- **Token**：单次使用（默认）、TTL 1h、绑定 network/role；批量入网请签发多张，不支持复用同一张 token。
- **审批**：可选人工审批（高安全网络）。
- **证明**（后续）：云厂商实例身份（AWS IMSv2 / 阿里云 RAM role）作为附加因子。
- **注册**：节点记录含公钥指纹、证书序列号、首次入网时间、版本。

### 11.4 数据面加密

- QUIC 强制 TLS 1.3，mTLS；禁用 0-RTT（防重放）或仅用于幂等请求。
- 证书校验 + 网络 ID 校验：不同 network 的节点即使证书有效也不能互联。
- 前向保密：TLS 1.3 默认。
- 可选：应用层再加密（国密场景用 SM2/SM3/SM4 的 TLS 套件，需 BoringCrypto/GMSSL 支持）。
- **逐跳 vs 端到端**：默认是逐跳加密（每条 link 一个 TLS 会话），中间 proxy 作为隧道终点**能看到明文**。对中间 proxy 不可信的场景，开启端到端加密：入口与出口用双方证书做一次 ECDH（X25519），帧载荷用 ChaCha20-Poly1305 加密，中间 proxy 只转发密文，既不能解密也不能篡改。代价是每包多一次 AEAD、密钥随会话建立，且中间 proxy 不能做任何 L7 处理。
- v1 默认逐跳；`network.security.e2ee: true` 时启用端到端，优先覆盖跨云/经中间转发的路径。

### 11.5 授权

- 模型：`from`（身份/服务）→ `to`（服务/端口）→ `action` + `conditions`。
- **执行点**：
  - **入口 proxy**：L4 策略快速失败（少一次无效建链）。
  - **出口 proxy**：L4 策略**权威执行**，校验 OPEN 里的身份断言（见下），防止绕过入口直连。
  - **endpoint（HTTP listener）**：L7 策略（method/path/JWT）在这里执行，因为只有它解析 HTTP。本地 proxy 把已验签的 `src_identity` 通过 UDS 透传给 endpoint，endpoint 只信任本地 proxy 的结论。
  - **中间 proxy**：不执行策略，只转发帧；不能作为安全边界。
- **身份断言**：入口用节点私钥对 `{src_identity, service, session_id, exp, aud}` 做 COSE/JWT 签名，放进 OPEN；出口用快照中入口节点的公钥验签（公钥由 mgr 签发证书时绑定），再按 `src_identity` 查策略。仅凭 `src_node` 字段不可信。
- **策略分发**：策略随拓扑快照下发（`topology/policies`，同版本号），proxy 本地缓存；版本落后时拒绝新流并触发重拉。
- **默认拒绝**；白名单显式放行。
- **变更**：审计 + 影响面预览（"这条策略会影响多少条现存会话"）；高危变更双人审批。

### 11.6 控制面防护

- mgr：TLS 1.3、HSTS、CSP、CSRF token、登录限速、会话 8h 过期。
- API：按 token/IP 限流；写操作幂等键；请求体大小限制。
- 证书：mgr 自己的证书用公共 CA；私钥文件权限 0600。
- 依赖：定期 `govulncheck`、镜像扫描、SBOM。

### 11.7 威胁模型

| 威胁 | 影响 | 缓解 |
| --- | --- | --- |
| 节点证书泄露 | 冒充节点 | 短 TTL、CRL、异常行为检测、按节点策略 |
| 恶意节点接入 | 横向访问 | 默认拒绝、审批、最小权限、审计 |
| 中间人 | 窃听/篡改 | mTLS + 证书固定 + TLS 1.3 |
| 重放 join token | 非法入网 | 一次性、TTL、绑定角色、nonce |
| 控制面 DDoS | 管理不可用 | LB/Anycast、限流、连接数上限；数据面 fail-static |
| etcd 被攻破 | 全量配置泄露 | 不暴露公网、mTLS、auth、加密敏感值、审计 |
| 配置投毒 | 流量劫持 | 写权限收敛、双人审批（高危）、版本回滚、签名 |
| 链路指标伪造 | 流量被牵引到恶意节点 | 指标只用于排序、异常检测、关键服务 pin 路径、E2EE |
| 中间 proxy 被攻破 | 窃听/篡改转发流量 | 默认逐跳加密 + 可选端到端加密；中间 proxy 最小权限 |
| 内部人滥用 | 数据泄露 | RBAC、审计、最小权限、只读副本 |

### 11.8 合规提示

若面向等保 2.0 三级或金融行业：

- 身份鉴别：双因子（管理面）、证书（节点）。
- 访问控制：最小权限、默认拒绝、职责分离。
- 安全审计：覆盖登录、配置变更、策略变更、证书操作，日志留存 ≥ 6 个月。
- 入侵防范：最小服务、漏洞管理、防病毒/主机加固。
- 数据完整性/保密性：TLS、敏感配置加密、备份加密。
- 个人信息：如果配置里含个人信息，需单独加密与脱敏。

---

## 12. 可靠性

### 12.1 故障域

| 故障 | 影响 | 降级行为 |
| --- | --- | --- |
| 单个 proxy 宕机 | 经过它的会话中断 | 新流 1s 内本地重路由；存量 TCP 重连 |
| 单个 link 抖动 | 该路径质量下降 | 本地重算，新流绕开；快照异步更新 |
| 中间 proxy 宕机 | 经过它的流量中断 | 入口重算，绕开该节点 |
| 附着 proxy 宕机 | passive 节点失联 | 节点重连备用公网 proxy；矩阵标记不可达 |
| mgr 副本宕机 | 无（仅 UI/管理） | 其他副本继续；注册/转发不受影响 |
| mgr 全部宕机 | UI/配置/新证书/矩阵更新暂停 | **注册与数据面继续**；矩阵停在上一版 |
| etcd 失去 quorum | 无法注册/更新 | 数据面按最后状态继续 |
| collector 宕机 | 矩阵不再更新 | 数据面按最后矩阵继续；etcd 选主接管 |
| 某个云整体故障 | 该云节点全部失联 | 服务提供者摘除，流量切其他云 |

### 12.2 关键指标

| 指标 | 目标 |
| --- | --- |
| 控制面可用性 | 99.9% |
| 数据面可用性 | 99.95%（单 link 故障不影响全局） |
| 新流建立 P99 | 同区域 < 10ms，跨区域 < 50ms |
| 故障检测 | link < 6s（QUIC close 立即）；节点 < 30s |
| 新流切换 | < 1s（检测后，本地重算） |
| 配置下发 | 200 节点 < 30s 收敛 |
| 路径质量 | 实际路径时延 ≤ 矩阵最优 × 1.1（P95） |
| 端到端额外延迟 | 同区域 P99 < 2ms |

### 12.3 备份与恢复

- etcd 快照：30 分钟一次，保留 7 天，异地对象存储。
- PKI：根 CA 离线；中间 CA 加密备份。
- 恢复演练：每季度一次，验证"空集群 + 快照 → 节点重连"。
- 灾难场景：mgr 全灭 → 重建 mgr → 节点用已有证书重连（证书未过期）→ 从快照恢复配置。

---

## 13. 可观测性

### 13.1 指标（Prometheus）

```text
cloudnet_node_up{network,node,role}
cloudnet_link_rtt_ms{network,src,dst,path_type}
cloudnet_path_rtt_ms{network,src,dst}
cloudnet_link_loss_ratio{network,src,dst}
cloudnet_link_jitter_ms{network,src,dst}
cloudnet_sessions_active{network,node,service}
cloudnet_streams_active{network,node}
cloudnet_bytes_total{network,node,direction}
cloudnet_probe_failures_total{network,src,dst}
cloudnet_path_switches_total{network,src,dst,reason}
cloudnet_config_applied_version{network,node}
cloudnet_cert_expiry_seconds{network,node}
cloudnet_transit_bytes_total{network,proxy}
cloudnet_mgr_registry_write_total{op}
cloudnet_mgr_node_connect_total{result}
cloudnet_mgr_topology_version
cloudnet_mgr_config_apply_lag_seconds{network}
```

### 13.2 日志与追踪

- 结构化日志（`log/slog`），字段：`trace_id`、`session_id`、`node_id`、`peer`、`service`。
- 采样：错误全量，正常 1%；调试模式可对指定 session 全量。
- 分布式追踪：OpenTelemetry，`traceparent` 放进帧 TLV，跨覆盖层传递；mgr 只做控制面 span。
- 每 5 分钟输出"慢会话 TopN"（按 RTT 分解：排队、传输、后端）。

### 13.3 运维工具

```bash
cloudnetctl top                       # 实时拓扑与指标
cloudnetctl ping --from px-a --to px-b --count 10
cloudnetctl trace --session <id>      # 打印路径、每跳耗时
cloudnetctl drain node px-a           # 优雅摘除
cloudnetctl config diff --scope prod
cloudnetctl cert list --expiring 7d
```

---

## 14. 部署

### 14.1 推荐拓扑

```mermaid
flowchart TB
  subgraph 公网
    LB[LB / Anycast]
    U[用户/客户端]
  end
  subgraph 控制面 VPC
    LB --> M1[mgr-1]
    LB --> M2[mgr-2]
    LB --> M3[mgr-3]
    M1 & M2 & M3 --> ETCD[(etcd x3)]
    M1 --> KMS[KMS/Vault]
  end
  subgraph 阿里云
    PA1[proxy]
    PA2[proxy 公网]
    EA1[endpoint]
  end
  subgraph AWS
    PB1[proxy]
    PB2[proxy 公网]
    EB1[endpoint]
  end
  subgraph 自建机房
    PC1[proxy 公网]
    EC1[endpoint]
  end
  PA1 <-->|QUIC| PB1
  PA1 <-->|QUIC| PC1
  PB1 <-->|QUIC| PC1
  PA1 -. 控制流 .-> M1
  PB1 -. 控制流 .-> M2
  PC1 -. 控制流 .-> M3
```

> 图中 endpoint 与 proxy 画成两个盒子表示逻辑角色；v1 要求它们同机/同 Pod 部署，通过 UDS 通信。passive 节点未画出：它只主动连公网 proxy，经其附着。

### 14.2 端口

| 组件 | 端口 | 协议 | 暴露范围 |
| --- | --- | --- | --- |
| mgr | 443 | HTTPS / Web UI / API | 公网 |
| mgr | 8080 | 内部指标/健康 | 内网 |
| etcd | 2379 | client（mTLS） | 经 L4 TLS 代理暴露公网 |
| etcd | 2380 | peer | 仅内网 |
| proxy | 4433/udp | QUIC | 公网 |
| proxy | 4433/tcp | TLS 回退 | 公网 |
| endpoint | 租约端口 | TCP/UDP | 按需（由 lease 分配） |
| embed | UDS | gRPC | 本机 |

> 公网 IP 由外部 HTTPS echo 服务提供（不属于 CloudNet 组件），节点只需 443 出站；不需要 STUN。
>
> `passive` 节点不需要任何公网入站端口：它只主动连 etcd 与公网 proxy，下行复用这条连接。

### 14.3 交付形态

- 单二进制 `cloudnet`，子命令：`mgr`、`proxy`、`endpoint`、`agent`、`ctl`。
- 配置：YAML + 环境变量覆盖；支持 `--config` 与热加载（部分字段）。
- 容器镜像：distroless，非 root，只读根文件系统。
- K8s：Helm Chart；mgr 用 Deployment，proxy 用 DaemonSet 或 Deployment + hostNetwork，endpoint 用 sidecar 注入（后续 Operator）。
- systemd unit 示例随包提供。

### 14.4 升级

- 协议版本协商：`Hello` 带 `min_version/max_version`，不兼容时拒绝并告警。
- 升级顺序：mgr → proxy → endpoint；mgr 先支持新旧双版本。
- 节点 drain：停止接新流 → 等待存量（默认 60s）→ 重启。
- 回滚：保留上一个二进制 + 配置版本，5 分钟内可回。

---

## 15. Go 工程结构

### 15.1 目录

```text
cloudnet/
├── cmd/
│   └── cloudnet/            # main + 子命令（cobra）
├── api/
│   └── proto/cloudnet/v1/   # protobuf 定义（buf 管理）
├── internal/
│   ├── mgr/                 # 控制面
│   │   ├── api/             # REST/gRPC handler
│   │   ├── authn/
│   │   ├── authz/
│   │   ├── topology/        # 聚合、快照
│   │   └── ui/
│   ├── proxy/               # 数据面
│   │   ├── link/            # QUIC/TCP 传输
│   │   ├── session/         # 会话表、流
│   │   ├── forward/         # 转发、背压
│   │   └── probe/           # 探测
│   ├── endpoint/            # 监听器、L4/L7
│   ├── agent/               # embed 本地 agent
│   ├── registry/            # Store 接口 + etcd 实现
│   ├── topology/            # 图、Dijkstra、快照编解码
│   ├── pki/                 # CA、CSR、轮转
│   ├── policy/              # CEL 编译与执行
│   ├── config/              # 配置模型、校验、灰度
│   └── observability/       # metrics/log/trace
├── pkg/
│   ├── embed/               # 公开 SDK
│   └── cloudnetpb/          # 生成的 proto 代码
├── web/                     # 前端（后续）
├── deploy/
│   ├── helm/
│   ├── docker/
│   └── systemd/
├── docs/
└── test/
    ├── integration/         # docker compose 三节点
    └── chaos/               # netem/toxiproxy
```

### 15.2 依赖

| 用途 | 库 |
| --- | --- |
| QUIC | `github.com/quic-go/quic-go` |
| etcd | `go.etcd.io/etcd/client/v3` |
| gRPC | `google.golang.org/grpc` |
| Proto | `google.golang.org/protobuf` + `buf` |
| 指标 | `github.com/prometheus/client_golang` |
| 追踪 | `go.opentelemetry.io/otel` |
| 策略 | `github.com/google/cel-go` |
| CLI | `github.com/spf13/cobra` |
| 压缩 | `github.com/klauspost/compress`（zstd） |
| 系统调用 | `golang.org/x/sys/unix` |

Go 1.24+；启用 `-race` 做测试；`golangci-lint` + `govulncheck`。

### 15.3 编码约定

- 所有网络 I/O 带 `context.Context` 与 deadline。
- 错误用 `%w` 包装，定义哨兵错误（`ErrPortInUse`、`ErrPolicyDenied`、`ErrNoRoute`）。
- 并发用 `errgroup`，禁止裸 `go func()` 不带 recover。
- 热路径避免分配：`sync.Pool` 复用 buffer；帧解析零拷贝。
- 每个包一个 `doc.go` 说明职责边界。
- 协议结构体带版本字段，禁止隐式变更。

### 15.4 测试策略

| 层次 | 内容 | 工具 |
| --- | --- | --- |
| 单元 | 帧编解码、路由算法、CEL 求值、配置校验 | `go test -race`，表驱动；帧解析加 fuzz |
| 集成 | 3 个进程 + 1 个 etcd，跑通注册、建链、转发、配置下发 | docker compose / testcontainers |
| 网络仿真 | 延迟、丢包、乱序、带宽限制、不同 NAT 类型 | `tc netem` + 自建 NAT 命名空间 |
| 混沌 | 杀 proxy/mgr、断链路、etcd 失去 quorum、证书过期 | chaos-mesh 或脚本 |
| 性能 | 吞吐、建连、并发流、快照下发 | `iperf3`、`k6`、`cloudnet-bench` |
| 安全 | 未授权访问、token 重放、证书吊销、策略绕过 | 集成用例 + `govulncheck` |
| 升级 | 新旧版本混跑、滚动升级、回滚 | 集成环境双版本 |
| 兼容 | macOS/Linux/Windows（endpoint/SDK） | CI matrix |

验收门槛：M1 起每次合并跑单元 + 集成；M2 起加安全用例；M3 起加混沌与性能基线。

---

## 16. 关键接口草案

### 16.1 Proto

```proto
syntax = "proto3";
package cloudnet.v1;
option go_package = "github.com/yourorg/cloudnet/pkg/cloudnetpb";

// 注册记录（4.4）；NodeInfo 是 mgr 内部视图
message NodeRegistration {
  string id = 1;
  map<string, string> labels = 2;   // region/env/role/...
  Inner inner = 3;
  repeated ServiceCapability service = 4;
}

message Inner {
  string scheme = 1;         // quic / tcp
  string external_addr = 2;  // 空 = passive
  string internal_addr = 3;
}

message ServiceCapability {
  string scheme = 1;               // tcp / udp（v1）
  repeated PortRange ports = 2;    // 闭区间；入站监听端口 + 出站源端口许可
  repeated uint32 active_ports = 3; // 本 endpoint 已占用的入站端口
}

message PortRange {
  uint32 start = 1;                // 含
  uint32 end = 2;                  // 含
}

message PortLease {
  string id = 1;
  string public_ip = 2;         // 分配维度
  string endpoint_id = 3;
  string owner_id = 4;          // 租用方 node_id
  string scheme = 5;            // tcp / udp
  uint32 port = 6;
  int64 expires_at_unix_ms = 7;
}

message NodeInfo {
  string node_id = 1;
  string network = 2;
  Role role = 3;
  string region = 4;
  string version = 5;
  repeated NodeAddr endpoints = 6;
  map<string, string> labels = 7;
  Capacity capacity = 8;
  bytes public_key = 9;   // Ed25519，用于校验 OPEN 的身份断言
  Transport transport = 10;
  Connectivity connectivity = 11;
  string attachment = 12; // passive 时的附着 proxy
  map<string, string> startup_params = 13; // 启动参数，供审计/排障
}

enum Role { ROLE_UNSPECIFIED = 0; ROLE_PROXY = 1; ROLE_ENDPOINT = 2; ROLE_ALL = 3; }
enum Transport { TRANSPORT_QUIC = 0; TRANSPORT_TCP_TLS = 1; TRANSPORT_AUTO = 2; }
enum Connectivity { CONNECTIVITY_ACTIVE = 0; CONNECTIVITY_PASSIVE = 1; CONNECTIVITY_AUTO = 2; }

// 注意：这里是节点的可达地址，不是 endpoint 角色
message NodeAddr {
  string addr = 1;
  string proto = 2;   // quic / tcp / udp
  bool public = 3;
}

message Capabilities {
  bool public = 1;    // 有公网入口
  bool transit = 2;   // 允许作为中间节点转发
  bool attach = 3;    // 允许 passive 节点附着
}

message Capacity {
  Capabilities caps = 1;
  uint32 bandwidth_mbps = 2;
  uint32 max_sessions = 3;
}

enum LbPolicy {
  LB_UNSPECIFIED = 0;
  LB_ROUND_ROBIN = 1;
  LB_LEAST_CONN = 2;
  LB_RING_HASH = 3;
  LB_NEAREST = 4;
}

message HealthCheck {
  string type = 1;          // tcp / http
  string path = 2;          // http 时使用
  uint32 interval_ms = 3;
  uint32 timeout_ms = 4;
}

message PolicySpec {
  string id = 1;
  string from = 2;          // 服务名或身份
  string to = 3;
  repeated string conditions = 4;  // CEL
  string action = 5;        // allow / deny
}

message ProviderSpec {
  string node_id = 1;
  string backend = 2;      // 例如 127.0.0.1:8080
  uint32 weight = 3;
  HealthCheck health = 4;
}

message ServiceSpec {
  string name = 1;
  string protocol = 2;     // tcp / udp / http
  uint32 port = 3;
  repeated ProviderSpec providers = 4;
  LbPolicy lb = 5;         // round_robin / least_conn / ring_hash / nearest
}

message Route {
  string host = 1;         // 可为空
  string path_prefix = 2;  // 可为空
  string service = 3;
}

message ListenerSpec {
  string id = 1;
  string node_id = 2;
  string proto = 3;
  string addr = 4;
  string service = 5;      // L4 1:1
  repeated Route routes = 6; // HTTP 1:N
  string policy_id = 7;
}

message LinkStat {
  string peer = 1;
  double rtt_ms = 2;
  double jitter_ms = 3;
  double loss_ratio = 4;
  uint64 bytes_per_sec = 5;
  string path_type = 6;  // direct / attach / transit
  int64  measured_at_unix_ms = 7;
}

message TopologySnapshot {
  uint64 version = 1;
  repeated NodeInfo nodes = 2;
  repeated LinkStat links = 3;
  map<uint32, string> node_index = 4;
  int64 generated_at_unix_ms = 5;
  repeated PolicySpec policies = 6;
  uint64 policy_version = 7;
  bool delta = 8;               // true 时只含变化的节点/边
}

message SetNodeConfig {
  Transport transport = 1;
  Connectivity connectivity = 2;
  repeated string attachments = 3;
  uint64 revision = 4;      // 幂等/回滚
}

message OpenRequest {
  uint64 session_id = 1;
  string service = 2;
  uint32 dst_node = 3;
  bytes  traceparent = 4;
  uint32 ttl = 5;
  repeated uint32 hop_list = 6;
  string src_identity = 7;      // 入口声明的源身份
  bytes  identity_assertion = 8; // COSE/JWT，出口验签
  uint32 hops = 9;              // hop_list 游标
}
```

### 16.2 REST 错误约定

```json
{
  "code": "POLICY_DENIED",
  "message": "source service web.frontend is not allowed to access payments.api:8080",
  "request_id": "req_01J...",
  "details": {"policy": "web-to-payments"}
}
```

HTTP 状态码：400 参数、401 未认证、403 无权限、404 不存在、409 冲突、429 限流、503 不可用。

---

## 17. 里程碑

| 阶段 | 周期 | 交付 | 验收标准 |
| --- | --- | --- | --- |
| **M0 骨架** | 2 周 | 仓库、proto、Registry 接口、mgr 最小 API、自建 CA + join token（手工签发）、单机转发、endpoint TCP、SDK Demo | 3 个进程跑通一次 TCP 转发；节点用证书接入 |
| **M1 跨云** | 4 周 | 全对探测、全局矩阵、QUIC/TCP link、源路由、中间转发、passive 模式、UDP、HTTP L7 | 三地部署（每地至少 1 个公网 proxy）；客户端经 endpoint 访问远端服务；passive 节点经附着 proxy 可被访问；UI 能看到全局 RTT 矩阵与选路结果 |
| **M2 安全与运维** | 4 周 | 自动轮转/CRL、策略（L4/L7）、审计、配置灰度、传输/连通模式 UI 切换、HA/leader 接管、Prometheus/OTel、Web UI 主体 | 安全评审通过；mgr 挂掉数据面不中断；配置 30s 内收敛 |
| **M3 生产化** | 4 周 | NAT 打洞、转发路径调度、优雅升级、压力测试、混沌测试、文档 | 200 节点全对 + 500 节点降采样；矩阵收敛；实际路径时延接近矩阵最优；新流切换 < 1s（检测后；QUIC close 立即） |
| **M4 增强** | 持续 | 多租户、L3 模式、K8s Operator、计费、国密 | 按业务需求排期 |

人员建议：2–3 名 Go 后端 + 1 名前端（M2 起）+ 0.5 名 SRE。

**建议先做 M0 的"纵向切片"**：不要先写完整 mgr 再做数据面，而是用一条 TCP 转发把 5 个组件全部串起来，尽早暴露协议与模型问题。

NAT 打洞不是 M1 的前置条件：M1 全部走中间转发也能跨云；打洞在 M3 优化。QUIC 迁移不纳入里程碑（结论见 7.7：它无法覆盖中间转发→直连）。

---

## 18. 容量与性能目标

| 指标 | v1 目标 | 说明 |
| --- | --- | --- |
| 单网络节点数 | 200 | 全对矩阵；200–500 为可选降采样 |
| 全对矩阵规模 | 200 节点 | 每张矩阵约 4 万个有向项；超过走 8.6 |
| 单网络服务数 | 5,000 | |
| 单 proxy 并发流 | 50,000 | 受内存水位约束 |
| 单 proxy 吞吐 | 5 Gbps | 开启 GSO/GRO；未开启约 1–2 Gbps |
| 端到端额外延迟 | 同区域 P99 < 2ms | 不含公网 RTT |
| 建连时间 | 同区域 P99 < 10ms | 含策略校验与算路 |
| 全量快照 | < 2 MB | 200 节点含矩阵；delta < 30 KB |
| 控制面写 QPS | < 50 | 稳态 |
| 内存占用 | proxy 1–2 GB（5 万并发流，活跃 10%，水位准入） | 缓冲按需分配 |

压测方法：`iperf3` 穿过隧道测吞吐；`wrk`/`k6` 测 HTTP；自研 `cloudnet-bench` 测建连/并发流；`tc netem` 注入延迟/丢包/乱序。

---

## 19. 风险

| 风险 | 概率 | 影响 | 缓解 |
| --- | --- | --- | --- |
| NAT 穿透成功率低 | 高 | 中 | 公网 proxy 必备；按区域部署；打洞与中间转发并行 |
| QUIC 在部分网络被封 | 中 | 高 | TCP/TLS 回退；443 端口；多端口探测 |
| quic-go 迁移能力不满足无缝切换 | 中 | 中 | 先接受断流；或自研双路径重排 |
| etcd 成为单点 | 低 | 高 | 3/5 节点；数据面 fail-static；快照备份 |
| 控制面被攻击 | 中 | 高 | 最小暴露、mTLS、限流、WAF、审计 |
| 寻路在大规模下震荡 | 中 | 中 | 滞后与惩罚、路径缓存、避免频繁切换 |
| UDP 大包分片放大攻击 | 低 | 中 | 限制分片速率、校验源、关闭不必要的分片 |
| 团队规模不足 | 高 | 高 | 砍范围：先 TCP + 中间转发 + 单区域 |
| 与现有云网络冲突（路由/MTU） | 中 | 中 | 只做应用层，不碰主机路由；文档说明 |
| 合规不通过 | 低 | 高 | 提前做等保差距分析；国密选项 |

---

## 20. 待确认问题

**已确认（2026-10-27 ~ 10-29）**：

- 全对矩阵 200 节点足够；更大规模走 8.6 降采样。
- relay / anchor 不是角色；附着点复用公网 proxy，不新增组件。
- passive 只描述入站方式，仍然承接转发。
- 探测周期默认 10s，放配置中心，可按 labels/节点组覆盖。
- v1 单租户；节点注册成功即加入网络，不做配额/计费。
- 裸机/VM 部署为主；不用 K8s。
- 数据面用 QUIC + quic-go，TCP 回退。
- 复用现有 etcd（独立前缀/权限/限额）。
- **L3 不做**：v1 只做 `node_id:port`，不分配 overlay IP。
- **etcd 暴露**：方案 A，L4 TLS 代理 + mTLS + 每节点 RBAC。
- **CA**：v1 由 mgr 持有（文件 0600，默认 join 模式，7d 证书）；static 作为离线/应急模式；token 只用于 Join，证书用于 etcd/peer mTLS。
- **collector**：v1 嵌在 mgr（`--collector`），后续可拆独立进程。
- 端口冲突：endpoint 权威校验，409 后 embed 重试；mgr 不分配端口。

**仍需确认**：

1. **公网 proxy 选择**：passive 节点优先附着到哪些公网 proxy？带宽配额多少？
2. **IPv6**：是否有 v6-only 节点？是否要求双栈直连？
3. **合规**：是否要求等保/国密/数据不出境？
4. **团队与时间**：几个人、几个月要看到什么？
5. **IP echo 服务**：只返回 IPv4 还是也返回 IPv6？token 是否需要轮转/限流？（建议 HTTPS + 短 token + 限流）
> 已确认：Join token 为一次性 JWT（sub/jti/exp/aud），mgr 消费 jti；CA 私钥放 mgr（0600），默认 join 模式。

---

## 附录 A：参考

- OpenZiti：<https://github.com/openziti/ziti>
- Skupper：<https://skupper.io/>
- Tailscale tsnet：<https://tailscale.com/docs/features/tsnet>
- Headscale：<https://github.com/juanfont/headscale>
- NetBird：<https://github.com/netbirdio/netbird>
- EasyTier：<https://github.com/EasyTier/EasyTier>
- Nebula：<https://github.com/slackhq/nebula>
- ZeroTier：<https://github.com/zerotier/ZeroTierOne>
- frp：<https://github.com/fatedier/frp>
- etcd：<https://etcd.io/docs/>
- Nacos：<https://nacos.io/docs/>
- quic-go：<https://github.com/quic-go/quic-go>
- RFC 9000（QUIC）：<https://www.rfc-editor.org/rfc/rfc9000>
- RFC 9221（QUIC Datagram）：<https://www.rfc-editor.org/rfc/rfc9221>
- SPIFFE：<https://spiffe.io/>

---

## 附录 B：IP echo 服务（nginx 示例）

节点只需要一个返回"调用方公网 IP"的 HTTPS 接口。最小实现：

```nginx
# 不要把 token 写进访问日志
log_format ipinfo '$remote_addr - $status $body_bytes_sent "$http_user_agent"';

map $arg_token $ipinfo_ok {
    default 0;
    "xxx.yyy.zzz" 1;
}

limit_req_zone $binary_remote_addr zone=ipinfo:10m rate=10r/s;

server {
    listen 443 ssl;
    http2 on;
    server_name ip.example.com;

    ssl_certificate     /etc/nginx/certs/ip.example.com.pem;
    ssl_certificate_key /etc/nginx/certs/ip.example.com.key;

    location = /ipinfo {
        if ($ipinfo_ok = 0) { return 403; }
        limit_req zone=ipinfo burst=20 nodelay;
        add_header Cache-Control "no-store" always;
        default_type text/plain;
        return 200 "$remote_addr";
    }

    access_log /var/log/nginx/ipinfo.log ipinfo;
}
```

注意：

- 如果前面有 LB/CDN，配置 `set_real_ip_from` + `real_ip_header`，否则拿到的是 LB 的 IP。
- token 放 query 会进日志/Referer；更稳的是用 `X-CloudNet-Token` 请求头，或 HMAC + 时间戳。v1 用 query + 限流 + 轮转即可。
- 只返回 IP，不返回端口；HTTP 的源端口是 TCP 临时端口，不能用于 QUIC 的 UDP 映射。
- IPv6 直接返回 `$remote_addr`（带冒号），节点按字符串解析，不要按 `host:port` 切分。

## 附录 C：变更记录

| 版本 | 日期 | 变更 |
| --- | --- | --- |
| v0.1 | 2026-10-21 | 初稿：调研、架构、五个组件、寻路、安全、里程碑 |
| v0.2 | 2026-10-21 | 按评审修订：明确 endpoint/proxy 同机契约；补 Provider/Listener/Route 模型；策略执行点与身份断言；拆分检测/决策/生效时延；leader 接管；Join 引导；embed 数据交接；链路拓扑与快照增量；删除 QUIC 迁移承诺 |
| v0.3 | 2026-10-27 | 按需求修正：改为全对时延探测 + 全局 link/path 矩阵 + 最小时延选路（取消"直连优先"）；节点 transport/connectivity 可配（quic/tcp-tls、active/passive）并支持 UI 热切换 |
| v0.4 | 2026-10-27 | 概念校正：relay/anchor 不是角色，改为 proxy 的 public/transit/attach 能力；passive 仅描述入站方式、仍可转发；探测默认 10s 且放配置中心；全对矩阵规模确认为 200 节点 |
| v0.5 | 2026-10-28 | 补寻址模型（underlay / node_id / overlay IP / 服务名四层）；节点启动加入网流程（对时→地址发现→注册）；复用现有 etcd 的隔离要求；确认单租户、裸机、QUIC/quic-go |
| v0.6 | 2026-10-28 | 确认 v1 不做 L3；移除 STUN，改为 HTTPS IP echo 服务取公网 IP；明确 HTTP echo 给不出 UDP 端口映射，公网端口用静态配置/端口保持假设 |
| v0.7 | 2026-10-28 | 按实际注册 schema 重写注册模型：`{id, group, inner{scheme, external_addr, internal_addr}, service[{scheme, port, port_range}]}`；`inner` 为网中网连接信息，`service` 为对外协议端口；Service/Provider 降为可选别名 |
| v0.8 | 2026-10-28 | `service` 改为 endpoint 外部代理能力 + `active_ports` 租约；新增端口租约流程、lease API、`ListenVia`；v1 只支持 tcp/udp，HTTP 作为 TCP 载荷；`group` 改为分类标签而非网络边界 |
| v0.9 | 2026-10-28 | `group` 改为 `labels` 多标签；`ports` 改为闭区间数组 `[[start,end],...]`；`service` 同时描述入站与出站；共享公网 IP 的端口由 mgr 按 `(public_ip, scheme, port)` 全局分配 |
| v0.10 | 2026-10-28 | 明确 `service.ports` 对出站是**源端口**许可范围；出站从范围内选源端口绑定；补充出站并发上限与端口分配待确认项 |
| v0.11 | 2026-10-28 | 端口选择改为**调用方（embed）选、endpoint 校验**；mgr 不再分配端口，只做鉴权/审计/汇总；源端口不可复用，冲突返回 409 |
| v0.12 | 2026-10-28 | 确认乐观并发：embed 先读注册快照选端口，endpoint 权威校验，冲突 409 后重试；mgr 不做软校验；快照秒级滞后是已知窗口 |
| v0.13 | 2026-10-29 | 控制面改为节点直连 etcd（lease/watch），mgr 降为 Web/管理面；补 etcd 公网暴露的 L4 代理、每节点 RBAC、限流与残余风险；矩阵由 leader collector 聚合 |
| v0.14 | 2026-10-29 | 确认 etcd 暴露方案 A（L4 + mTLS + 每节点 RBAC）；证书 v1 7d、CA 由 mgr 持有；collector 先嵌 mgr；明确 token=入网许可、证书=节点身份 |
| v0.15 | 2026-10-29 | Join token 改为一次性 JWT（sub/jti/exp/aud）；支持 join/static 两种证书模式；明确 ca.pem 可放节点、ca-key.pem 绝不放节点 |
| v0.16 | 2026-10-29 | 确认 CA 私钥放 mgr（0600），默认 join 模式；static 作为离线/应急模式 |
