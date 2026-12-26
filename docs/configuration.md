# 配置方式

mgr 和 proxy 两个常驻进程各只有一个配置参数；embed 是 SDK，通过 `embed.Config` 配置，没有独立进程或 YAML：

```bash
cloudnet-mgr      --config /etc/cloudnet/mgr.yaml
cloudnet-proxy    --config /etc/cloudnet/proxy.yaml
```

也支持 `--config-file`、`-c` 和单横线 `-config`。参数解析使用标准库 `flag`，配置读取使用 `viper`（YAML + `${ENV}` 渲染）。

## 规则

- 启动参数只有配置文件；
- mgr/proxy 的启动配置来自 YAML；embed 网关配置来自 `embed.Config`；
- 旧的启动 flag 已移除；
- `viper` 按 key 读取配置，未知 key 会被忽略；
- 配置加载前做 `${ENV}` 环境变量渲染。

## 服务发现与配置中心

当前控制面由 **mgr 统一承载**：节点只通过 mgr HTTPS 短轮询（`controlIntervalSecond`，默认 10 秒）同步节点快照、配置版本、命令和统计上传；节点不需要、也不应该收到 etcd/Redis 地址。

- **mgr SQLite（`controlDB`）**：节点持久身份（名称/ID/类型、控制 token、证书序列号）、join token、动态配置、drain 命令、流量/会话统计等权威记录；
- **Redis（仅 mgr）**：在线节点目录（完整注册信息：地址、描述、标签、region、service/access）、presence、拓扑边、队列/唤醒状态等临时数据；使用 sorted set 索引，TTL 45 秒，节点每次同步刷新；清空后可从节点下一次同步重建，不使用 SCAN；
- **节点 SQLite（`stateDB`）**：本地待上传 outbox 和上次控制面快照，断网期间不丢统计；
- **可选 mesh 通知**：mgr 通过现有云网发“尽快刷新”的轻量提示；它不是可靠通道，节点短轮询仍是保底。

```yaml
# 节点（proxy/embed）配置
mgr: "https://mgr.internal:8443"
mgrCA: "/etc/cloudnet/mgr-ca.pem"
controlTokenFile: "/etc/cloudnet/control-token"
stateDB: "/var/lib/cloudnet/node/node-state.db"
controlIntervalSecond: 10

# mgr 配置
redisAddr: "127.0.0.1:6379"
controlDB: "/var/lib/cloudnet/mgr/control.db"
controlURL: "https://mgr.internal:8443"
```

## mgr 登录与账号

```yaml
mgrAccounts:
  - username: "admin"
    password: "admin123"       # 示例密码，生产替换；或 passwordHash，只能二选一
    role: "admin"              # viewer / operator / admin
  - username: "ops"
    passwordHash: "$2a$10$..." # bcrypt
    role: "operator"
mgrTrustedProxies: ["10.0.0.0/8"] # 只信任这些代理的 X-Forwarded-For
```

- `mgrAccounts` 必须显式配置，为空时启动失败；不存在内置账号或“空=默认账号”的回退；
- 至少一个 admin；用户名唯一；每个账号必须且只能设置 `password`/`passwordHash`；
- 角色权限：`viewer` 只读；`operator` 额外可做节点 drain/undrain；`admin` 可管理节点、签发 join token、修改配置和吊销证书；
- 浏览器登录后会话 12 小时，cookie 为 HttpOnly/SameSite=Lax；`adminToken` 仍供 CLI/自动化使用；
- 示例中的账密仅用于首装演示，生产环境必须修改。

## 时区与语言

页面右上角可选语言（中文/English，cookie `mgr_lang`）和 IANA 时区（cookie `mgr_tz`，默认 `Asia/Shanghai`）。时区只影响 mgr 的日期/小时展示与流量 API 的 `day/hour` 解释，控制面存储中的时间戳仍是 UTC/Unix。

## 环境变量渲染

```yaml
adminToken: "${CLOUDNET_ADMIN_TOKEN}"   # 命令行/自动化的管理员 Bearer Token
mgrAccounts:                             # 必须显式配置；至少一个 admin
  - username: "admin"
    password: "${CLOUDNET_MGR_ADMIN_PASSWORD}"
    role: "admin"
mgrTrustedProxies: []                    # 例如 ["10.0.0.0/8"]
ntpServer: "${CLOUDNET_NTP_SERVER}"
externalIP: "${CLOUDNET_EXTERNAL_IP}"
```

## 日志

mgr 和 proxy 两个常驻进程使用同一套日志配置，默认输出到控制台：

```yaml
logOutput: "console"   # console=控制台，file=文件，both=同时输出
logFile: "/var/log/cloudnet/proxy.log"
logLevel: "info"       # debug、info、warn、error
logMaxSizeMB: 128      # 单个文件最大 MB
logMaxBackups: 90      # 保留备份数
logMaxAgeDay: 7        # 备份保留天数
logCompress: true      # 是否压缩备份
```

- `console`：只写标准输出，适合容器和前台运行；
- `file`：只写 `logFile`，按大小自动轮转；
- `both`：同时写控制台和文件；
- `logFile` 在 `file`/`both` 下必填，目录会按需创建。

`logOutput` 或 `logLevel` 非法时进程直接报错退出，不会静默回退。

## 时间字段统一

所有时间配置只允许：

- 整数秒：字段名以 `Second` 结尾；
- 或整数毫秒：字段名以 `Millisecond` 结尾。

不允许 `"1m"`、`"10s"`、`"500ms"` 这类字符串。

当前字段：

```yaml
# 网关
httpTimeoutSecond: 30
ntpIntervalSecond: 60

# proxy
crlRefreshSecond: 3600
routeTTLSecond: 10
ntpIntervalSecond: 60

# mgr
ntpIntervalSecond: 60
```

`ntpServer` 是 mgr/proxy 的启动必要条件；未配置或首次对时失败会直接退出。embed 是 SDK，不做启动对时。

### 集群动态配置

节点本地 YAML 负责节点独有内容：节点 ID、名称、类型、区域、地址、流量能力、
TLS、日志、NTP、mgr 地址和节点本地状态路径等。这些内容不上传到 mgr。

mgr 的集群配置（浏览器/API 中显示为 `/cloudnet/mgr/config`，数据库中按 `{prefix}/config/<key>` 记录版本）只接受三个固定
集群配置 key，值为整数字符串（例如 `10`，不是 `"10s"`）：

| key | 消费者 | 含义 | 默认 | 校验 |
| --- | --- | --- | --- | --- |
| `probe_interval_second` | proxy、网关、embed | 链路探测间隔（秒） | 节点本地值或内置默认 30 | 1–3600 |
| `path_probe_interval_second` | proxy | 路径探测间隔（秒） | 节点本地值或内置默认 30 | 1–3600 |
| `drain_default_second` | mgr | 下线表单默认 N（秒） | 300 | 30–86400 |

- 合法集群值覆盖本地值；删除 key 后恢复本地值/默认值。
- `probe_interval_second` 和 `path_probe_interval_second` 运行中热更新，不重启节点；
  网关和 embed 也会按同步到的配置热更新。
- mgr 写入前校验，未知 key/非法值返回 400；mgr 写入后通知在线节点尽快同步。
- 第一版不做节点级配置覆盖；运行期动作（例如 drain）仍走节点动作接口。

## 节点注册元数据

节点身份和网络位置属于部署环境，示例配置统一从环境变量注入；`${ENV}`
会在 YAML 解析前渲染。节点通过 mgr 控制面注册到 SQLite，其他节点从同步快照获取：

```yaml
nodeID: ${CLOUDNET_NODE_ID}              # 数值节点 ID，路由和控制面使用
nodeName: "${CLOUDNET_NODE_NAME}"        # 可读节点名；省略时按类型生成
nodeType: "${CLOUDNET_NODE_TYPE}"        # mgr 或 proxy
region: "${CLOUDNET_REGION}"             # 地域，例如 hkg、deu
externalIP: "${CLOUDNET_EXTERNAL_IP}"    # 公网 IP（可选）
internalIP: "${CLOUDNET_INTERNAL_IP}"    # 内网 IP（可选）
```

启动前按进程角色导出，或由 systemd `EnvironmentFile` 提供：

```bash
export CLOUDNET_NODE_ID=300
export CLOUDNET_NODE_NAME=proxy-hkg-1
export CLOUDNET_NODE_TYPE=proxy
export CLOUDNET_REGION=hkg
export CLOUDNET_EXTERNAL_IP=203.0.113.10
export CLOUDNET_INTERNAL_IP=10.0.0.10
```

- `CLOUDNET_NODE_ID`：数值节点 ID；proxy 必填；mgr 的 nodeID 为零时不注册；缺失或非数字时配置加载直接失败。embed 使用 `SelfNodeID`/`GatewayNodeID`。
- 节点 ID 区间是全局约定：embed 网关`1-299`、proxy `300-399`、mgr `400-499`。`0` 保留为“未配置”。proxy/mgr 启动时会校验；embed 由 SDK 校验，越界直接失败。
- `CLOUDNET_NODE_NAME`：可选；为空时按节点类型和 ID 生成。
- `CLOUDNET_NODE_TYPE`：按常驻进程角色设置（`proxy`/`mgr`）；为空时使用进程默认类型，错误值会被拒绝。
- `CLOUDNET_REGION`：节点地域；为空时不写地域标签。
- `CLOUDNET_EXTERNAL_IP` / `CLOUDNET_INTERNAL_IP`：可选；只用于生成节点注册地址，为空时不发布可拨号地址。
- 除 `CLOUDNET_NODE_ID` 外，其余变量为空都是合法的；必需的 ID 不会回退到示例值。
- `cloudnet.externalTraffic`、`cloudnet.internalTraffic` 描述节点能力，仍直接写在 YAML 中，不使用环境变量。

embed 使用内嵌 SDK 的入参注册，不读取 YAML：设置 `Name` 后以该名称注册，省略时
名称回退为 `embed-<SelfNodeID>`。名称只允许字母、数字、`-`、`_`、`.`，不能包含
`/`。embed 注册填名称、编号、类型、实际使用的 `ProxyTransport` 协议、
`Region`/`Description`/`Tags` 业务目录字段，以及 `ExternalTraffic`/`InternalTraffic`
网络服务声明。`Description` 最长 256 个 Unicode code point，`Tags` 最多 32 项、
每项 64 个 code point，服务端按 trim、排序、去重后的规范形式保存；它们只用于能力发现，
不影响路由。
注册通过 mgr 的节点同步完成；节点在 presence 中保持在线，超过 TTL 未心跳即从拓扑和选路中移除。
如果同名节点已被其他编号/类型占用，启动失败。


## 拓扑发布与选路

每个节点只上报“自己出发”的有向边，不替对端发布，键仍是 `{prefix}/topology/matrix/{from}/{to}`：

值包含 `rtt_ms`、`loss`、`jitter`、`cost` 和 `updated`。节点每个探测周期把边随控制面同步上传，mgr 把它写入 Redis（带 `3 × 探测间隔` 的有效期）；正常退出会尽快清理，进程崩溃时由有效期淘汰。节点再从 mgr 同步到自己的矩阵视图。

需要选路的 proxy 定期刷新本地有向图，再用 `Weight = RTTms + Loss*1000 + Jitter*0.5 + Cost` 选下一跳。网关不逐跳转发，所以只上报自己的边；mgr 只在控制面聚合展示，不进入数据面。

这条链路不依赖常驻中心数据库：mgr 或 Redis 临时不可用时，proxy 继续使用已同步的路由与本地探测数据；mgr 恢复后节点重新同步边。`mgr` 页面只读当前在线节点的边。

`embed.Config.ExternalTraffic` 描述 embed 的网外网络能力：每一项都有稳定的
`id`、协议、方向、本地端口和 `mode`。`mode: listen`（省略时默认）表示该
embed 是网关，可以承接业务通过 `Listen` 申请的 `LISTEN`；`mode: capability`
只做服务声明，供其他 embed 发现/申请使用，本节点不启动网关、也不绑定
外部端口。即使 `mode: listen`，启动时也不会自动绑定端口，只有业务通过
`Listen` 申请 `LISTEN` 后，内置网关才按这项能力创建监听器。控制面设计见
[反向入口与出口能力](reverse-ingress-egress.md)。

```yaml
cloudnet:
  externalTraffic:
    - id: "http-80"       # 网关内唯一，lease/CONNECT/日志都引用它
      protocol: "http"     # tcp / udp / http
      direction: "in"      # in=可被 LISTEN；out=可作本地出口；both=两者
      mode: "listen"       # listen=实际网关；capability=仅服务声明
      bindIP: "0.0.0.0"    # in 的监听地址；out 可留空，由路由选择源地址
      ports:
        - start: 80
          end: 80

    - id: "udp-egress"
      protocol: "udp"
      direction: "out"
      bindIP: ""           # 留空表示使用系统路由选择的本地源地址
      ports:
        - start: 30000
          end: 49999       # 本地源端口范围，不是远端目标端口

  egressPolicy:            # 可选：限制 out 方向 CONNECT 的目标
    allow: ["10.0.0.0/8:443", "192.0.2.10:53"]
    deny: ["10.1.2.3:443"] # deny 优先；allow 为空表示不限制

  internalTraffic:         # 网中流量：in/both 会绑定，out 只声明连出
    - protocol: "tcp"
      direction: "in"
      bindIP: "0.0.0.0"
      ports:
        - start: 18010
          end: 18012
    - protocol: "quic"
      direction: "in"
      bindIP: "0.0.0.0"
      ports:
        - start: 18020
          end: 18022
    - protocol: "ws"
      direction: "in"
      bindIP: "0.0.0.0"
      ports:
        - start: 18030
          end: 18032
```

### externalTraffic 的 direction 与端口

- `mode`：`listen` 让当前 embed 启动网关并接受 `LISTEN`；`capability` 只把
  能力写入节点注册，供其他 embed 选择，不启动网关、不侦听端口。省略时
  为兼容旧配置按 `listen` 处理。
- `in`：允许 embed 申请监听；`ports` 是 embed 网关的本地监听端口，
  `bindIP` 是监听地址，为空时默认 `0.0.0.0`。
- `out`：允许 embed 指定远端目标，由 网关用本地源端口连出；
  `ports` 是**本地源端口范围**，不是远端目标端口；`bindIP` 是本地源地址，
  为空时由系统路由选择。
- `both`：同一组本地端口既可监听，也可作为出口源端口。
- 远端目标地址和端口由 embed 在 `CONNECT` 请求中指定，不写在
  `externalTraffic` 里；`egressPolicy` 在 网关侧校验目标，支持
  IP、CIDR、IP:port、CIDR:port，`deny` 优先，`allow` 为空表示不限制。
- `id` 必填且在同一 网关内唯一；重复或非法会在启动时被拒绝。

### internalTraffic 的 direction 语义

- `in`：允许其他 CloudNet 节点连入；必须声明 `ports`，并会为每个端口启动监听。
  `bindIP` 是监听绑定地址，为空时默认 `0.0.0.0`。
- `out`：本节点主动连出；不启动监听，`ports` 可省略，`bindIP` 必须留空。
- `both`：同时允许连入和连出；必须声明 `ports`，并会为每个端口启动监听，
  `bindIP` 是监听绑定地址，为空时默认 `0.0.0.0`。

端口范围是**闭区间且全部展开**：例如 `18010~18012` 会绑定 `18010`、
`18011`、`18012` 三个端口。对端可以按自己的 RTT、丢包和并发需要，
决定建立多少条连接、使用哪些端口；通常一对节点保留一条主连接即可。

embed 网关的能力默认值刻意错开：

| 流量 | 协议 | 默认端口 | 行为 |
|---|---|---|---|
| 网外入口 | `http` | `80`、`443` | 声明能力；embed `LISTEN` 后才绑定 |
| 网外入口 | `tcp` | `20000~20999` | 声明能力；embed `LISTEN` 后才绑定 |
| 网外出口 | `tcp`/`udp` | `30000~49999` | 声明本地源端口；embed `CONNECT` 时使用 |
| 网中 | `tcp` | `18010~18012` | 每个端口启动 TCP 监听，默认 `bindIP: 0.0.0.0` |
| 网中 | `quic` | `18020~18022` | 每个端口启动 QUIC 监听，默认 `bindIP: 0.0.0.0` |
| 网中 | `ws` | `18030~18032` | 每个端口启动 WS 监听，默认 `bindIP: 0.0.0.0` |

`externalTraffic` 中同一个协议可以写多条能力，靠 `id` 区分；每条都会原样
进入控制面注册记录的 `service` 列表，不会合并端口。它也不与 `internalTraffic`
争抢端口，因为前者在启动时不绑定套接字；真正 `LISTEN` 时若端口冲突会拒绝。

网关推荐同时使用常驻 `EdgeLink`：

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
      direction: "in"
      bindIP: "0.0.0.0" # in/both 的监听地址；out 必须留空
      ports:
        - start: 18020
          end: 18022
```

- 配置 mgr 后，网关从控制面下发的节点快照中的代理 `internalIP`/`externalIP` 与
  `internalTraffic` 的协议、端口组合出候选地址：同一个协议先试内网地址，
  连不上再试公网地址；对端返回的 HelloAck 节点 ID 必须与发现记录一致。
- 网关对发现到的每个代理建立一条 mTLS QUIC 常驻链路；
- 代理在 Hello 中识别 `网关`/`embed`，保存反向流入口，并把该节点作为直连叶子加入路由；
- 网关每个业务流选择当前 RTT 最低的可用代理；代理负责计算到目的节点的后续路径；
- `internalTraffic` 中 `quic`/`tcp`/`ws` 的 `in`/`both` 会启动真正的网中监听器；
  `udp` 仍表示 UDP 业务会话能力，实际通过上述链路成帧传输，不是独立可靠传输层，
  因此不能作为 embed 网关的网中监听协议。

- `externalTraffic` 描述 embed 的网外服务；`mode: listen`（默认）才让当前节点作为网关，启动时不绑定端口，embed `LISTEN` 后才按服务声明创建监听器；`mode: capability` 只做服务声明，不启动网关。省略配置时只是不声明网外服务。
- `internalTraffic` 省略时不声明网中能力，也不启动网中监听器；
  配置了 `in`/`both` 时必须同时配置 `meshCert`/`meshKey`/`meshCA`。
- `internalTraffic` 的每一项都有自己的 `bindIP`：`in`/`both` 用它绑定本机网卡，
  为空时默认 `0.0.0.0`；`out` 不监听，必须留空。`bindIP` 只在节点
  本地使用，不上报到控制面。proxy 和 mgr 的监听地址也由 `internalTraffic` 推导，
  不再使用 `listen`/`wsListen`/`transport` 等旧字段。
- `externalIP`/`internalIP` 用于生成控制面节点注册地址和网中候选地址；通配地址不会发布。
  网关可以只发布服务声明而不发布可拨号地址。
- 配置层的 `externalTraffic` / `internalTraffic` 上报到控制面时，分别映射为
  `service` / `access` 字段。
- proxy 发现只接受 `nodeType: proxy` 的节点，并按同步记录中的 `access`
  过滤可主动拨号的传输方式。
- proxy 的 `mgr` 必填；embed 网关的 `SelfNodeID` 必填，且必须配置 EdgeLink mTLS（`meshCert`/`meshKey`/`meshCA`）；mgr 的 `nodeID` 为零时不注册。
- 当前已实现的网中链路协议是 QUIC、TCP、WS；UDP 是业务会话类型，通过上述
  链路成帧传输。不要在 `internalTraffic` 里声明未实现的 `http3`、KCP 等。
- `http` 是网外声明能力，不代表 embed 网关在本机启动了七层网关。
- 当前没有 HTTP/3 实现；`quic` 是 CloudNet 自定义 ALPN `cloudnet/1`
  的数据面传输，不是 HTTP/3。

### proxy 的网中监听

proxy 同样只从 `cloudnet.internalTraffic` 推导监听和控制面 `access`：

```yaml
cloudnet:
  externalTraffic: []   # 只做网外服务声明，不绑定端口
  internalTraffic:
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

- 每个 `in`/`both` 条目按端口范围启动独立监听器，TCP、QUIC、WS 可以同时存在；
- 旧字段 `transport`、`preferTransport`、`passive`、`wsListen`、`wsExternal`、
  `wsInternal`、`internal`、`transit` 已删除，严格 YAML 会直接拒绝；
- 只主动拨号的 proxy 只声明 `direction: out`，不启动监听；
- `region` 仅作位置元数据，不参与发现或选路；
- proxy 不再有 `peer`、`ingress`、`网关Socket`：对端和客户端都通过控制面发现，
  数据面统一走对方 `internalTraffic` 的监听；proxy 之间自动建链，embed 直接连接
  proxy 的 `internalTraffic`，没有本地 Unix socket 投递通道。

### mgr 的管理监听

mgr 的管理 API 只接受一个 TCP 入口，必须由 `internalTraffic` 中恰好一条
`protocol: tcp` 且 `direction: in`/`both` 的声明提供：

```yaml
cloudnet:
  externalTraffic: []   # mgr 不代理数据面
  internalTraffic:
    - protocol: "tcp"
      direction: "in"
      bindIP: "0.0.0.0"
      ports:
        - start: 8443
          end: 8443
```

mgr 不再有顶层 `listen`；端口范围必须展开后只有一个端口，否则启动时报错。
该条目同时写入控制面的 `access`，其他节点按 TCP 访问管理 API。

### embed 网关没有 YAML

embed 是 SDK，不是独立进程，但作为 leaf 节点参与拓扑；它不读 YAML，能力仍通过
`embed.Config` 声明：

- `NodeID`：`Dial` 的目标节点；
- `Name`：可选注册名称；为空时使用 `embed-<SelfNodeID>`；
- `SelfNodeID`：embed 自己的节点 ID，`Listen`/`DialVia` 用作 owner/source；
- `NodeIDFile`：mgr join 分配的节点 ID 文件；`SelfNodeID` 为零且配置了 `ManagerURL` 时读取（默认与 `ControlTokenFile` 同目录的 `node-id`）；
- `Description` / `Tags` / `Region`：节点目录字段，供 `GetEmbedList` 发现与 mgr 节点页展示；
- `GatewayNodeID`：承载外部入口能力的网关节点；未配置且声明了 `ExternalTraffic` 时默认使用 `SelfNodeID`；
- `ExternalTraffic`/`InternalTraffic`：embed 自己作为网关时的服务声明，格式与
  `embed.Config.ExternalTraffic`/`InternalTraffic` 的结构一致；非空时 SDK 在进程内
  启动内置网关，并复用与 proxy 的同一条 EdgeLink，不会注册第二个节点。
  配置了 `ExternalTraffic` 且未指定 `GatewayNodeID` 时，默认使用 `SelfNodeID`；
  其他 embed 可以把 `GatewayNodeID` 指向这个网关，再通过 `Listen` 申请服务监听。
- `EgressPolicy`：网关节点上 `CONNECT` 的出口策略。
- `ProxyIngress`/`ProxyIngresses`、`TLSClient`：手动首跳地址仅作为配置回退，不配置时由 `ManagerURL` 从 mgr 同步在线 proxy 列表后自动选择；
- `ProxyTransport`：`quic`（默认）、`tcp` 或 `ws`，决定 `Listen` 使用的常驻
  多流 EdgeLink；为空时按 manager 下发的候选协议尝试；
- `ManagerURL`：mgr 控制面地址（例如 `https://mgr.internal:8443`）；节点通过短轮询同步节点/配置/命令/在线 proxy 候选并上传统计；
- `ControlToken` / `ControlTokenFile`：join 签发的节点控制 token（明文只在 join 响应出现一次）；
- `ControlInterval`：同步间隔，默认 10 秒；mgr 可在 sync 响应中下发；
- `StateDB`：节点本地控制快照与统计 outbox SQLite，默认在 token 同目录的 `node-state.db`；
- `TelemetryDB` / `Telemetry`：逐会话明细的节点本地 SQLite、可选注入记录器；`ManagerURL` 同时用于把明细上报到 mgr；明细口径见
  [逐会话遥测](session-telemetry.md)。
- `GetEmbedList`、`ListenNode`、`DialNode` 业务能力接口与参数见
  [Embed 业务能力发现](embed-discovery.md)。

`Dial`/`DialSession`、`Listen`、`ListenPacket`、`DialVia`、`DialPacketVia` 会优先使用
从 `ManagerURL` 同步到的在线 proxy 地址；配置了 `ProxyIngress`/`ProxyIngresses` 时仅作为
manager 不可用或独立运行的显式回退。
作为网关的 embed 启动后会主动保持到 proxy 的 EdgeLink，不依赖第一次 `Listen`。
embed 网关在 `LISTEN` 前不绑定任何外部端口。TCP/WS 使用 CNMUX 多流复用，
TCP 在 accept 侧自动识别 `CNMUX1` 魔数，WebSocket 使用
`cloudnet-mux` 子协议。

## 示例

- embed 网关示例：[examples/embed/main.go](../examples/embed/main.go)
- [proxy.yaml](../configs/proxy.yaml)
- [mgr.yaml](../configs/mgr.yaml)
- [.env.example](../configs/.env.example)

生产环境必须覆盖示例里的证书、地址、token、NTP 等值。
