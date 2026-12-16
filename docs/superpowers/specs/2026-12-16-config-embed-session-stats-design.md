# 配置、embed 注册、节点详情与 5 分钟会话统计设计

日期：2026-12-16

## 目标

这一批改动解决四件事：

1. 明确 **节点本地 YAML** 和 **集群级动态配置** 的边界，让 mgr 的配置页只管理少量、有明确 schema 的集群配置；
2. embed 增加一个可读名称，并像 proxy/endpoint 一样带 lease 注册到节点表；
3. 拓扑链路明细不再重复数字编号和节点名，From/To 统一显示 `{type}-{id}`；
4. 会话统计改为由**终端 endpoint**按 5 分钟桶汇总，区分自生流量和网外流量，mgr 从 etcd 读取展示。

本次也会补上节点详情和会话统计页，使这些数据在 mgr 中可见。

## 非目标

- 不把节点完整本地 YAML 上传到 mgr；etcd 密码、TLS 私钥、NTP 配置等不出现在控制面。
- 不提供通用 etcd key/value 编辑器，也不做节点级临时配置覆盖。
- 不把 5 分钟会话桶、会话保留天数做成动态配置；第一版只保留已经确定的固定值。
- 不保存逐会话记录，也不迁移旧的 proxy 会话摘要到新统计。
- 不改变 `drain` 的语义：优雅下线仍是节点动作，不是配置项。
- 第一版不做会话统计的 etcd TTL 或自动清理；容量和保留策略后续单独设计。

## 1. 配置分层

### 1.1 节点本地 YAML

继续由各节点自己的 YAML 管理节点独有内容：

- 节点 ID、名称、类型、区域、外部/内部 IP；
- `cloudnet.externalTraffic`、`cloudnet.internalTraffic`、`egressPolicy`；
- etcd 地址、TLS 证书、日志、NTP；
- mgr 的账号、会话数据库等本地状态。

这些内容不上传到 mgr。节点详情只展示节点启动时通过 `NodeRegistration` 上报的注册字段，不读取或回传完整 YAML。

### 1.2 集群级动态配置

etcd 的 `{prefix}/config/<key>` 只允许下表三个固定 key，不再接受任意 key。未写入时沿用节点当前本地配置或内置默认值；写入合法值后覆盖所有消费该 key 的节点。

| key | 消费者 | 含义 | 默认 | 校验 |
| --- | --- | --- | --- | --- |
| `probe_interval_second` | proxy、endpoint、embed | 节点链路探测间隔（秒） | 未设置时沿用各节点当前默认值 | 整数，1–3600 |
| `path_probe_interval_second` | proxy | proxy 路径探测间隔（秒） | 未设置时沿用当前默认值 | 整数，1–3600 |
| `drain_default_second` | mgr | 优雅下线表单默认的 N（秒） | 300 | 整数，30–86400 |

行为规则：

- 集群值存在且合法时优先于节点本地值和内置默认值；删除该 key 后恢复本地值/默认值。
- `probe_interval_second` 需要新增 endpoint 和 embed 的 watch，使它们不必重启就能更新探测间隔；proxy 沿用现有 watch 能力。
- 配置写入前由 mgr 校验并返回 400；如果外部直接写入了非法值，消费者忽略它、继续使用本地值，并记录一次限频警告。
- `drain_default_second` 只影响 mgr 表单的默认 N；每次 POST 仍可显式覆盖，endpoint/proxy 的执行语义不变。
- `/api/v1/config/{key}` 对未知 key 返回 400；mgr 配置页只显示上表的字段，不再提供任意 key/value 输入框。
- 后续新增集群配置时必须同时增加 schema、校验、消费者 watch、测试和文档，不能通过“随便写一个 key”生效。

### 1.3 节点临时配置

第一版不做节点级临时覆盖。运行期状态变化通过已有动作接口完成，例如 `POST /api/v1/nodes/{id}/drain`；不要把这些动作塞进 `/config`。

## 2. embed 名称与注册

### 2.1 名称

`pkg/embed.Config` 增加可选字段 `Name`：

- 名称非空时作为注册名称，例如 `Name: "tts"`；
- 名称为空时回退为 `embed-<SelfNodeID>`；
- 只允许安全字符（字母、数字、`-`、`_`、`.`），不能包含 `/`；
- 不增加 region、外部/内部 IP、`cloudnet` 监听配置或新的网络身份。

### 2.2 节点注册

当 embed 使用 etcd 后端（`EtcdEndpoints` 或可提供 registry 的后端）且 `SelfNodeID` 合法时，启动时注册 `{prefix}/nodes/<Name>`：

- `NodeRegistration.ID = Name`，`Index = SelfNodeID`，`Type = embed`；
- `Inner.Scheme` 使用实际使用的 `ProxyTransport`（默认 `quic`），其余地址、Region、ExternalIP、InternalIP、Labels、Service、Access 保持为空；
- 注册带 30 秒 lease 和 keepalive；正常 `Close` 主动释放；进程崩溃后由 etcd lease 删除；
- 如果同名节点已存在且 Index/Type 不同，启动失败并返回明确错误；同一节点重复注册则更新同一记录；
- 仅注入自定义 KV、没有 registry 的模式不强制注册，但文档说明这种模式不参与节点表。

节点表会出现 Type 为 embed 的节点。mgr 节点表把注册节点和只有链路数据的合成节点合并，避免重复显示。

## 3. 节点详情

`/nodes` 页面增加“详情”入口，展示节点上报的注册/生效字段：

- 数字节点 ID（`Index`）、名称（`ID`）、类型；
- 区域、外部/内部 IP、Inner 地址与协议；
- Service、Access 能力列表和 Labels；
- 当前注册状态。

embed 只显示节点 ID、名称、类型，以及确实存在的字段；空字段不强行渲染成 `-`。节点详情不展示本地 YAML 里的 etcd 密码、TLS 私钥、NTP 等敏感或节点本机内容。

节点名称统一按现有模型解释：`Index` 是节点编号，`ID` 是可读名称，节点详情分别显示，避免和拓扑图里的“只显示编号”混淆。

## 4. 拓扑链路明细

拓扑图仍只显示数字节点 ID，分组和箭头/数字规则不变。右侧链路明细表的 From/To 改为单个 `{type}-{id}` 标识：

- `endpoint-1`
- `proxy-100`
- `embed-200`（即使 embed 的名称是 `tts`，链路表仍使用 type-id）
- `mgr-300`

类型优先取节点注册记录；没有注册记录时按节点 ID 区间推断。表格不再同时显示数字和名称两列。Markdown 输出和 API 的语义保持兼容，页面展示负责生成该标签。

## 5. 5 分钟会话统计

### 5.1 权威统计点与分类

会话统计只在**终端 endpoint**上完成，proxy 和 embed 不写会话计数。

每个会话的字节按来源分成两类：

- `self`（自生流量）：由 embed 产生并进入会话的字节。例如 445 入口场景中，embed 的响应从 embed 发回外部的一端；
- `external`（网外流量）：由外部网络产生并进入会话的字节，例如同一条 445 会话中外部请求进入 endpoint/embed 的一端。

同一会话可以同时有 `self` 和 `external`；每个字节只归一类，不重复计数。分类与方向无关，按字节的来源判断。

`packets` 表示一次成功转发的**数据块**：TCP/HTTP 按 endpoint 桥接成功的读写块计数，UDP 按数据报计数；它不是 IP 层抓包数量。`bytes` 是应用数据字节数，不包含 CloudNet 帧头或 mTLS 开销。

### 5.2 会话边界

- 外部到 embed 的 TCP/HTTP 会话：endpoint 接受外部连接并成功建立到 embed 的流后，计为一次会话；
- embed 到外部、或 embed 指定外部目标的会话：CONNECT 成功并建立桥接后，计为一次会话；
- UDP：按 endpoint 的一个流/五元组生命周期计为一个会话；
- 建立失败、租约申请失败或未建立数据通道的尝试不计数；
- 会话关闭（正常 EOF、错误、超时、lease 释放、draining 关闭）时累计一次 `closed`。

### 5.3 创建时间与桶

桶按 UTC 的 5 分钟对齐：

```text
bucket = floor(created_at / 300) * 300
```

`bucket` 以 Unix 秒写入 key。会话期间发生的流量、关闭事件都更新**创建时间所属的桶**，不随当前时间滚到新桶。

- embed 发起 CONNECT 时在控制请求里带上 `created_at`（Unix 秒）；
- endpoint 接受外部入站连接时生成 `created_at`，并随入站流元数据传给 embed；
- proxy 只转发控制/流元数据，不写统计；
- 缺少 `created_at` 的旧客户端使用 endpoint 当前时间；
- `created_at` 明显晚于 endpoint 当前时间（超过 5 分钟）时视为不可信并回退到当前时间。

所有节点的 NTP 对时仍是启动前提；桶使用 UTC，展示时按 mgr 的时区设置显示。

### 5.4 etcd key 与值

key：

```text
{prefix}/stat/{bucket}/{nodeID}/{type}
```

- `nodeID` 是终端 endpoint 的数字 ID；
- `type` 只能是 `session`、`self`、`external`；
- `session` 值：`{"created": number, "closed": number}`；
- `self`、`external` 值：`{"packets": number, "bytes": number}`。

示例：

```text
/cloudnet/stat/1765900800/1/session   {"created":3,"closed":2}
/cloudnet/stat/1765900800/1/self      {"packets":12,"bytes":8192}
/cloudnet/stat/1765900800/1/external {"packets":10,"bytes":4096}
```

不写逐会话 ID、起止时间或关闭原因。

### 5.5 聚合与上报

- endpoint 在内存中维护每个创建桶的待写增量和活跃会话；数据到达时立即累计，不逐包写 etcd。
- 每个整 5 分钟边界处理所有已经结束的桶；正常只写刚结束的桶。没有变化的桶不写。
- 如果长会话在更晚的时间关闭，`closed` 和最后流量仍加到创建桶；该旧桶重新标脏，在下一个边界合并回写。
- 写 key 时先读已有值再累加，只累加本节点增量，不覆盖已有值；失败保留增量等下次重试。
- key 不设置 etcd TTL。进程崩溃可能丢失当前内存桶，第一版接受这一点；正常退出可尽力刷新已结束的脏桶。
- 一个 endpoint 进程是它自己 `nodeID` 下所有 stat key 的唯一写者。

### 5.6 旧会话链路的处理

新统计不依赖旧的 proxy 逐会话采样链路：

- proxy 应用不再创建/注入 `SessionSink`，也不再用 `session.Tracker` 上报会话摘要；新的 `/stat` 不受 proxy 影响；
- 旧 SQLite 会话摘要、`session_paths` 和 `/api/v1/session-batches` 不做数据迁移，保留用于既有路径诊断/兼容，不计入新 `/sessions` 页面；embed 的路径诊断上报也不写入 `/stat`；
- `/sessions` 页面改为读取 `/stat`，不再展示逐会话列表；
- 旧的 `/api/v1/sessions` 查询接口保留兼容，但页面和新统计不依赖它。

## 6. mgr API 与页面

### 6.1 配置

- `GET /api/v1/config/{key}`：只允许三个已知 key，返回值和来源；
- `PUT /api/v1/config/{key}`：校验后写入，未知 key 或非法值返回 400；
- `DELETE /api/v1/config/{key}`：删除后恢复本地/默认值；
- `/config` 页面显示这三个字段的当前值和说明，不再渲染任意 key/value 表单；Join Token、吊销证书等运维操作继续保留在该页。

### 6.2 节点详情

- 节点列表每行增加详情入口；详情显示注册字段；
- 复用已有 `GET /api/v1/nodes/{id}`，不在节点 JSON 中增加密钥字段。

### 6.3 会话统计

- `GET /api/v1/stat` 支持时间范围（或 day/hour）、节点、type 过滤，返回按桶聚合的结果和当前时区；
- mgr 从 `{prefix}/stat/` 读取，不需要后台 collector 或新数据库；
- `/sessions` 页面显示 5 分钟桶统计，至少包含：时间、endpoint、session created/closed、self packets/bytes、external packets/bytes；
- 默认按当前时区展示，日期/小时筛选沿用现有流量页交互。

## 7. 失败边界

- etcd 配置写入失败时 mgr 返回错误，不假装成功；
- 节点读取到非法集群配置时继续使用本地值，不影响数据面启动；
- embed 注册失败（名称冲突、lease 创建失败、SelfNodeID 非法）在启用注册时启动失败；
- 会话 stat 写入失败不阻塞数据面，增量留在内存重试；进程退出可能丢失未写增量；
- 会话关闭晚到时旧桶可回写，因此 mgr 展示的历史桶值允许随后增加；
- 旧会话数据不会被新 `/sessions` 页面误显示。

## 8. 测试与验收

### 配置

- 三个 key 的默认值、有效值、边界值、非法值、删除和热更新；
- endpoint/embed 能观察 `probe_interval_second` 变化；
- `drain_default_second` 改变 mgr 表单默认值但单次请求可覆盖；
- 未知 key 返回 400，配置页不再提供任意 key 输入。

### embed 与节点

- 带名称注册、空名称回退、lease 过期/正常关闭移除；
- 名称冲突和非法名称错误；
- 节点表/详情显示 embed，且不显示敏感本地 YAML；
- 拓扑表格 From/To 为 `endpoint-1`、`proxy-100` 等，不重复数字/名称。

### 会话统计

- 445 入口会话：`external` 计外部请求字节，`self` 计 embed 响应字节；
- 出口会话和 UDP 会话分类正确；
- 跨 5 分钟边界的长会话：数据/关闭都归创建桶，晚到 close 回写旧桶；
- 空桶不上报、写入失败重试、已有 key 累加不覆盖；
- proxy 不写 stat；mgr 按桶、节点、type 聚合，时区正确。

### 回归

- `go test ./...`、mgr 定向测试、e2e（含 445 入口/出口）、`go test -race`；
- 浏览器验证节点详情、配置页、`/sessions` 统计和拓扑表格；
- 不复用旧会话数据。
