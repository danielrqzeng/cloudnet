# 配置方式

三个模块的入口都只有一个配置参数：

```bash
cloudnet-mgr      --config /etc/cloudnet/mgr.yaml
cloudnet-proxy    --config /etc/cloudnet/proxy.yaml
cloudnet-endpoint --config /etc/cloudnet/endpoint.yaml
```

也支持 `--config-file`、`-c` 和单横线 `-config`。参数解析使用标准库 `flag`，配置读取使用 `viper`（YAML + `${ENV}` 渲染）。

## 规则

- 启动参数只有配置文件；
- 所有启动配置都来自 YAML；
- 旧的启动 flag 已移除；
- `viper` 按 key 读取配置，未知 key 会被忽略；
- 配置加载前做 `${ENV}` 环境变量渲染。

## 服务发现与配置中心

业务层只依赖两个领域接口：节点注册表（注册/保活、CRUD、watch）和配置存储
（get/put/delete/list/watch）。`backendType` 选择实现，默认 `etcd`；`memory`
仅用于测试。etcd 的租约、事务、选举和 RBAC 不进入通用接口，需要这些能力的
管理面通过可选能力单独获取。

当前生产部署仍必须配置 `etcd` 和 mTLS；接入其他后端时只需增加适配器并在
`internal/backend` 的门面里选择，不需要改 proxy/endpoint 的数据面代码。

```yaml
backendType: "etcd"   # 默认；memory 仅供测试
etcd: "http://10.0.0.5:2379"
```

## mgr 登录与账号

```yaml
mgrAccounts:
  - username: "admin"
    password: "replace-me"     # 或 passwordHash，只能二选一
    role: "admin"              # viewer / operator / admin
  - username: "ops"
    passwordHash: "$2a$10$..." # bcrypt
    role: "operator"
disableDefaultAccounts: false  # true 时必须配置 mgrAccounts
mgrTrustedProxies: ["10.0.0.0/8"] # 只信任这些代理的 X-Forwarded-For
```

- `mgrAccounts` 为空时使用内置 `admin/operator/viewer`；非空时**完全替换**默认账号；
- 至少一个 admin；用户名唯一；每个账号必须且只能设置 `password`/`passwordHash`；
- 浏览器登录后会话 12 小时，cookie 为 HttpOnly/SameSite=Lax；`adminToken` 仍供 CLI/自动化使用；
- 生产必须覆盖默认密码，建议启用 `disableDefaultAccounts`。

## 时区与语言

页面右上角可选语言（中文/English，cookie `mgr_lang`）和 IANA 时区（cookie `mgr_tz`，默认 `Asia/Shanghai`）。时区只影响 mgr 的日期/小时展示与流量 API 的 `day/hour` 解释，etcd 中的时间戳仍是 UTC/Unix。

## 环境变量渲染

```yaml
adminToken: "${CLOUDNET_ADMIN_TOKEN}"   # 命令行/自动化的管理员 Bearer Token
mgrAccounts: []                          # 空=内置账号；非空=替换默认列表
disableDefaultAccounts: false            # true 时必须配置 mgrAccounts
mgrTrustedProxies: []                    # 例如 ["10.0.0.0/8"]
ntpServer: "${CLOUDNET_NTP_SERVER}"
externalIP: "${CLOUDNET_EXTERNAL_IP}"
```

## 日志

三个进程使用同一套日志配置，默认输出到控制台：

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
# endpoint
httpTimeoutSecond: 30
ntpIntervalSecond: 60

# proxy
crlRefreshSecond: 3600
routeTTLSecond: 10
ntpIntervalSecond: 60

# mgr
ntpIntervalSecond: 60
```

`ntpServer` 是三个进程的启动必要条件；未配置或首次对时失败会直接退出。

### 集群动态配置

节点本地 YAML 负责节点独有内容：节点 ID、名称、类型、区域、地址、流量能力、
etcd/TLS、日志、NTP 和 mgr 本地账号等。这些内容不上传到 mgr。

etcd 的 `{prefix}/config/<key>`（浏览器/API 中显示为 `/config`）只接受三个固定
集群配置 key，值为整数字符串（例如 `10`，不是 `"10s"`）：

| key | 消费者 | 含义 | 默认 | 校验 |
| --- | --- | --- | --- | --- |
| `probe_interval_second` | proxy、endpoint、embed | 链路探测间隔（秒） | 节点本地值或内置默认 | 1–3600 |
| `path_probe_interval_second` | proxy | 路径探测间隔（秒） | 节点本地值或内置默认 | 1–3600 |
| `drain_default_second` | mgr | 下线表单默认 N（秒） | 300 | 30–86400 |

- 合法集群值覆盖本地值；删除 key 后恢复本地值/默认值。
- `probe_interval_second` 和 `path_probe_interval_second` 运行中热更新，不重启节点；
  endpoint 和 embed 也会监听 `probe_interval_second`。
- mgr 写入前校验，未知 key/非法值返回 400。外部直接写入的非法值会被消费者忽略，
  继续使用本地值并限频记录警告。
- 第一版不做节点级配置覆盖；运行期动作（例如 drain）仍走节点动作接口。

## 节点注册元数据

节点身份和网络位置属于部署环境，示例配置统一从环境变量注入；`${ENV}`
会在 YAML 解析前渲染。配置 etcd 后写入 `/cloudnet/nodes/<nodeName>`，
其他节点通过 etcd watch 获取：

```yaml
nodeID: ${CLOUDNET_NODE_ID}              # 数值节点 ID，路由和 etcd 使用
nodeName: "${CLOUDNET_NODE_NAME}"        # 可读节点名；省略时按类型生成
nodeType: "${CLOUDNET_NODE_TYPE}"        # mgr、proxy 或 endpoint
region: "${CLOUDNET_REGION}"             # 地域，例如 hkg、deu
externalIP: "${CLOUDNET_EXTERNAL_IP}"    # 公网 IP（可选）
internalIP: "${CLOUDNET_INTERNAL_IP}"    # 内网 IP（可选）
```

启动前按进程角色导出，或由 systemd `EnvironmentFile` 提供：

```bash
export CLOUDNET_NODE_ID=10
export CLOUDNET_NODE_NAME=endpoint-hkg-1
export CLOUDNET_NODE_TYPE=endpoint
export CLOUDNET_REGION=hkg
export CLOUDNET_EXTERNAL_IP=203.0.113.10
export CLOUDNET_INTERNAL_IP=10.0.0.10
```

- `CLOUDNET_NODE_ID`：数值节点 ID；endpoint/proxy 的 etcd 必填；mgr 的 nodeID 为零时不注册；缺失或非数字时配置加载直接失败。
- 节点 ID 区间是进程级约定：endpoint `1-99`、proxy `100-199`、embed `200-299`、mgr `300-399`。`0` 保留为“未配置”，所以 endpoint 从 1 开始。proxy/endpoint/mgr 启动时会校验，越界直接退出。
- `CLOUDNET_NODE_NAME`：可选；为空时按节点类型和 ID 生成。
- `CLOUDNET_NODE_TYPE`：按进程角色设置，endpoint/proxy/mgr 会校验；为空时使用进程默认类型，错误值会被拒绝。
- `CLOUDNET_REGION`：节点地域；为空时不写地域标签。
- `CLOUDNET_EXTERNAL_IP` / `CLOUDNET_INTERNAL_IP`：可选；只用于生成 etcd 注册地址，为空时不发布可拨号地址。
- 除 `CLOUDNET_NODE_ID` 外，其余变量为空都是合法的；必需的 ID 不会回退到示例值。
- `cloudnet.externalTraffic`、`cloudnet.internalTraffic` 描述节点能力，仍直接写在 YAML 中，不使用环境变量。

embed 使用内嵌 SDK 的入参注册，不读取 YAML：设置 `Name` 后以该名称注册，省略时
名称回退为 `embed-<SelfNodeID>`。名称只允许字母、数字、`-`、`_`、`.`，不能包含
`/`。embed 注册只填名称、编号、类型和实际使用的 `ProxyTransport` 协议，不上报
region、内外网 IP 或 `cloudnet` 监听配置；注册带 30 秒 lease，`Close` 时释放。
如果同名节点已被其他编号/类型占用，启动失败。只注入自定义内存 KV 而没有
registry 的模式不强制注册，也不参与节点表。


## 拓扑发布与选路

每个节点只发布“自己出发”的有向边，不替对端发布：

```text
/cloudnet/topology/matrix/{from}/{to}
```

值包含 `rtt_ms`、`loss`、`jitter`、`cost` 和 `updated`。所有键都挂在 etcd 租约上，TTL 为 `3 × 探测间隔`：节点每个探测周期续租，正常退出主动 `Revoke`，进程崩溃后 etcd 会在 TTL 到期时自动删除，不需要读取方猜测是否过期。只有不支持租约的 KV 后端才退回按 `updated` 过滤。

需要选路的 proxy 定期 `List` 这个前缀，重建本地有向图，再用 `Weight = RTTms + Loss*1000 + Jitter*0.5 + Cost` 选下一跳。endpoint 不逐跳转发，所以只发布自己的边；mgr/collector 不是数据面依赖。

这条链路不依赖 mgr 或 collector。mgr 仍可选地运行 `EtcdCollector`，把 per-edge 键合并成一个 `/cloudnet/topology/matrix` 快照，供调试/管理面读取；数据面不需要它。

`cloudnet.externalTraffic` 描述 endpoint 自己的网外网络能力，不是单纯的
入站声明：每一项都有稳定的 `id`、协议、方向和本地端口。它仍然不会在
endpoint 启动时自动绑定端口；只有 embed 通过控制面申请 `LISTEN` 后，
endpoint 才按这项能力创建监听器。控制面设计见
[反向入口与出口能力](reverse-ingress-egress.md)。

```yaml
cloudnet:
  externalTraffic:
    - id: "http-80"       # endpoint 内唯一，lease/CONNECT/日志都引用它
      protocol: "http"     # tcp / udp / http
      direction: "in"      # in=可被 LISTEN；out=可作本地出口；both=两者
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

- `in`：允许 embed 申请监听；`ports` 是 endpoint 的本地监听端口，
  `bindIP` 是监听地址，为空时默认 `0.0.0.0`。
- `out`：允许 embed 指定远端目标，由 endpoint 用本地源端口连出；
  `ports` 是**本地源端口范围**，不是远端目标端口；`bindIP` 是本地源地址，
  为空时由系统路由选择。
- `both`：同一组本地端口既可监听，也可作为出口源端口。
- 远端目标地址和端口由 embed 在 `CONNECT` 请求中指定，不写在
  `externalTraffic` 里；`egressPolicy` 在 endpoint 侧校验目标，支持
  IP、CIDR、IP:port、CIDR:port，`deny` 优先，`allow` 为空表示不限制。
- `id` 必填且在同一 endpoint 内唯一；重复或非法会在启动时被拒绝。

### internalTraffic 的 direction 语义

- `in`：允许其他 CloudNet 节点连入；必须声明 `ports`，并会为每个端口启动监听。
  `bindIP` 是监听绑定地址，为空时默认 `0.0.0.0`。
- `out`：本节点主动连出；不启动监听，`ports` 可省略，`bindIP` 必须留空。
- `both`：同时允许连入和连出；必须声明 `ports`，并会为每个端口启动监听，
  `bindIP` 是监听绑定地址，为空时默认 `0.0.0.0`。

端口范围是**闭区间且全部展开**：例如 `18010~18012` 会绑定 `18010`、
`18011`、`18012` 三个端口。对端可以按自己的 RTT、丢包和并发需要，
决定建立多少条连接、使用哪些端口；通常一对节点保留一条主连接即可。

endpoint 的默认值刻意错开：

| 流量 | 协议 | 默认端口 | 行为 |
|---|---|---|---|
| 网外入口 | `http` | `80`、`443` | 声明能力；embed `LISTEN` 后才绑定 |
| 网外入口 | `tcp` | `20000~20999` | 声明能力；embed `LISTEN` 后才绑定 |
| 网外出口 | `tcp`/`udp` | `30000~49999` | 声明本地源端口；embed `CONNECT` 时使用 |
| 网中 | `tcp` | `18010~18012` | 每个端口启动 TCP 监听，默认 `bindIP: 0.0.0.0` |
| 网中 | `quic` | `18020~18022` | 每个端口启动 QUIC 监听，默认 `bindIP: 0.0.0.0` |
| 网中 | `ws` | `18030~18032` | 每个端口启动 WS 监听，默认 `bindIP: 0.0.0.0` |

`externalTraffic` 中同一个协议可以写多条能力，靠 `id` 区分；每条都会原样
进入 etcd 的 `service` 列表，不会合并端口。它也不与 `internalTraffic`
争抢端口，因为前者在启动时不绑定套接字；真正 `LISTEN` 时若端口冲突会拒绝。

endpoint 推荐同时使用常驻 `EdgeLink`：

```yaml
nodeID: ${CLOUDNET_NODE_ID}
etcd: "http://10.0.0.5:2379"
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

- 配置 etcd 时，endpoint 从代理注册的 `internalIP`/`externalIP` 与
  `internalTraffic` 的协议、端口组合出候选地址：同一个协议先试内网地址，
  连不上再试公网地址；对端返回的 HelloAck 节点 ID 必须与发现记录一致。
- endpoint 对发现到的每个代理建立一条 mTLS QUIC 常驻链路；
- 代理在 Hello 中识别 `endpoint`/`embed`，保存反向流入口，并把该节点作为直连叶子加入路由；
- endpoint 每个业务流选择当前 RTT 最低的可用代理；代理负责计算到目的节点的后续路径；
- `internalTraffic` 中 `quic`/`tcp`/`ws` 的 `in`/`both` 会启动真正的网中监听器；
  `udp` 仍表示 UDP 业务会话能力，实际通过上述链路成帧传输，不是独立可靠传输层，
  因此不能作为 endpoint 的网中监听协议。

- `externalTraffic` 描述 endpoint 的网外能力；启动时不绑定端口，embed `LISTEN` 后才按能力创建监听器。省略时只是不声明网外能力。
- `internalTraffic` 省略时不声明网中能力，也不启动网中监听器；
  配置了 `in`/`both` 时必须同时配置 `meshCert`/`meshKey`/`meshCA`。
- `internalTraffic` 的每一项都有自己的 `bindIP`：`in`/`both` 用它绑定本机网卡，
  为空时默认 `0.0.0.0`；`out` 不监听，必须留空。`bindIP` 只在节点
  本地使用，不写入 etcd。proxy 和 mgr 的监听地址也由 `internalTraffic` 推导，
  不再使用 `listen`/`wsListen`/`transport` 等旧字段。
- `externalIP`/`internalIP` 用于生成 etcd 注册地址和网中候选地址；通配地址不会发布。
  启用 etcd 的 endpoint 可以只发布服务声明而不发布可拨号地址。
- 配置层的 `externalTraffic` / `internalTraffic` 写入 etcd 时，分别映射为
  已有的 `service` / `access` 字段，发现逻辑和旧记录保持兼容。
- proxy 发现只接受 `nodeType: proxy` 的节点，并按 etcd 记录中的 `access`
  过滤可主动拨号的传输方式；没有 `access` 的旧记录保持兼容。
- endpoint/proxy 的 etcd 必填；endpoint 的 `CLOUDNET_NODE_ID` 必填，且必须配置 EdgeLink mTLS（`meshCert`/`meshKey`/`meshCA`）；mgr 的 `nodeID` 为零时不注册。
- 当前已实现的网中链路协议是 QUIC、TCP、WS；UDP 是业务会话类型，通过上述
  链路成帧传输。不要在 `internalTraffic` 里声明未实现的 `http3`、KCP 等。
- `http` 是网外声明能力，不代表 endpoint 在本机启动了七层网关。
- 当前没有 HTTP/3 实现；`quic` 是 CloudNet 自定义 ALPN `cloudnet/1`
  的数据面传输，不是 HTTP/3。

### proxy 的网中监听

proxy 同样只从 `cloudnet.internalTraffic` 推导监听和 etcd `access`：

```yaml
cloudnet:
  externalTraffic: []   # 只做网外能力声明，不绑定端口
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
- 跨区域中转通过标签 `transit=true` 表达，不再使用独立布尔字段；
- proxy 不再有 `peer`、`ingress`、`endpointSocket`：对端和客户端都通过 etcd 发现，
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
该条目同时写入 etcd 的 `access`，其他节点按 TCP 访问管理 API。

### embed 没有 YAML

embed 是 SDK，不是独立进程，但作为 leaf 节点参与拓扑；它没有
`externalTraffic`/`internalTraffic` 配置文件，只有 `embed.Config` 入参：

- `NodeID`：`Dial` 的目标节点；
- `Name`：可选注册名称；为空时使用 `embed-<SelfNodeID>`；
- `SelfNodeID`：embed 自己的节点 ID，`Listen`/`DialVia` 用作 owner/source；
- `EndpointNodeID`：承载 `externalTraffic` 能力的 endpoint；
- `ProxyIngress`/`ProxyIngresses`、`TLSClient`；
- `ProxyTransport`：`quic`（默认）、`tcp` 或 `ws`，决定 `Listen` 使用的常驻
  多流 EdgeLink；
- `EtcdEndpoints`：非空时 SDK 自己连 etcd 并发布 `topology/matrix/{SelfNodeID}/*`；
  `EtcdCAFile`/`EtcdCertFile`/`EtcdKeyFile`/`EtcdUsername`/`EtcdPassword`
  是可选认证参数；
- `KV`：也可以由调用方注入现成的 `matrix.KV`，与 `EtcdEndpoints` 二选一；
  两者同时设置时 `KV` 优先。
- `Registry`：可选地注入节点注册表；使用 `EtcdEndpoints` 打开自有 backend 时
  自动使用它的 registry，启动时注册到 `/cloudnet/nodes/<Name>`。

`Dial`/`DialSession` 仍可直连 proxy 的 TCP `internalTraffic`；`Listen`、
`ListenPacket`、`DialVia`、`DialPacketVia` 复用 embed 的 `ProxyIngress`。
endpoint 在 `LISTEN` 前不绑定任何外部端口。TCP/WS 使用 CNMUX 多流复用，
TCP 在 accept 侧自动识别 `CNMUX1` 魔数，WebSocket 使用
`cloudnet-mux` 子协议。

## 示例

- [endpoint.yaml](../configs/endpoint.yaml)
- [proxy.yaml](../configs/proxy.yaml)
- [mgr.yaml](../configs/mgr.yaml)
- [.env.example](../configs/.env.example)

生产环境必须覆盖示例里的证书、地址、token、NTP 等值。
