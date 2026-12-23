# 单实例 mgr 控制面设计：去掉 etcd，节点短轮询与网内通知

日期：2026-12-22

状态：用户已确认设计方向（2026-12-22）；spec review 待进行。

## 目标

- 彻底移除 CloudNet 运行期对 etcd 的依赖；mgr 是唯一控制面和权威控制数据源，不再向节点发放 etcd 地址、账号或密码。
- 节点（proxy、embed）只通过 mgr HTTP 控制接口进行短请求同步，不建立节点↔mgr 的控制长连接。
- mgr 仅使用 Redis 保存在线状态和带 TTL 的拓扑等临时控制状态；持久配置、成员注册、命令和统计都在 mgr 本地 SQLite。
- 节点把流量/会话统计先写入本地 SQLite，再每 5 分钟批量上报；mgr 写入 SQLite 并保留 7 天后清理。
- mgr 以 mgr 节点身份进入现有 CloudNet 网中网，复用一条 EdgeLink 发送轻量通知；通知只用于立即唤醒节点 sync，节点轮询始终能独立完成同步。
- 保持现有数据转发、路由算法、页面主要交互和视觉风格不变；删除 etcd 运行路径，不做 etcd 兼容模式。

## 非目标

- 不做 mgr 高可用、选主或 Raft；本设计采用单实例 mgr。mgr 故障期间数据面继续运行，控制面恢复后补同步/补传。
- 不把统计数据放入 Redis，不让 Redis 承担长期配额、统计或命令权威存储。
- 不改变 `tunnel.Frame` 的现有数据面帧语义，不改变 proxy 的路由算法和会话数据流；只增加一种控制通知帧及转发分支。
- 不重做页面视觉；只把现有节点、拓扑、流量、会话页面和 API 的数据源切到新存储，并增加必要的在线/离线展示。
- 不保留 etcd 双写、旧 etcd 配置兼容或在线数据迁移；升级后节点重新 join/配置控制 token。
- 不要求节点与 mgr 保持长连接；mgr 自身到入口 proxy 的 EdgeLink 是唯一网内链路，未建立时只关闭推送，轮询仍工作。
- 不改变每个节点的注册身份规则、ID 区间（embed 1–299、proxy 300–399、mgr 400–499）和能力/服务声明语义。

## 已确认的控制面语义

- **唯一权威**：mgr 的 SQLite 是注册、配置、命令、下线和统计的权威；Redis 只保存带 TTL 的临时状态，丢失后可重建。
- **mgr 不在数据面中转**：mgr 的节点 ID 可以出现在节点列表和拓扑图中，但 proxy 不得把 mgr 的 mesh 会话放进 `links`、数据面探测图或路由候选；发往 mgr 节点的数据流量不通过这条控制链路。
- **节点控制 token**：节点 join 时由 mgr 签发节点控制 token，mgr 只保存哈希；节点后续 sync、统计上传和会话明细上传都带该 token。token 以节点 ID 为身份，不信任请求体里的节点 ID。
- **无控制长连接**：节点按 `controlIntervalSeconds`（默认 10 秒，带抖动的短 HTTP 请求）调用 `POST /api/v1/node/sync`；配置/拓扑/命令通过版本化快照返回。
- **网内通知**：mgr 以节点类型 `mgr` 连接到入口 proxy 的一条 EdgeLink；状态变化时向目标节点发送一个 `TypeNodeNotice` 帧。节点收到后立即发起一次 sync。通知不携带权威配置，不要求回复或可靠队列；失败由下次轮询补齐。
- **探测与拓扑**：探测仍在节点 EdgeLink 上进行；每个节点在 sync 请求中上报本节点当前的有向测量边（完整集合）。mgr 将边写入 Redis 并设置 TTL（`edge_ttl_seconds`，建议 3×探测间隔，限制在 30–600 秒）；节点停止上报后边自动过期。mgr 只聚合并向节点分发拓扑，不参与路由计算或数据转发。
- 拓扑快照只保留**两端节点都仍在线（presence 存在）**的边；节点离线后即使边键尚未到期，也不分发、不显示。节点上报边的来源必须是 token 对应的节点，不能替其他节点伪造边。
- **配置**：动态配置仍使用现有键（`probe_interval_second`、`path_probe_interval_second`、`drain_default_second` 等），存 mgr SQLite；每次修改递增 `config_revision`，节点 sync 时按版本取完整配置。节点本地持久化最后有效快照，mgr 不可用时按旧配置运行。
- **优雅下线**：mgr 的 drain/undrain 操作生成持久命令（`kind=drain|undrain`、请求 ID、本次 N、`close_at`、`exit_at`）；节点 sync 拉取未确认命令，在本地执行原计时逻辑：drain 生效后节点进入 draining、不再接收新流量且对端路由排除该节点，到 N 关闭已有会话，到 2N 自动退出。命令按 ID 幂等并 ack；节点持久化执行中的 drain 状态，重启后继续计时。
- **全局下线可见性**：drain 不是只影响目标节点的本地状态。mgr 在 sync 响应的 `draining` 列表中向所有节点下发当前有效的下线节点及时间窗口；proxy 在选下一跳时排除这些节点，入口节点和网关据此拒绝新流量，保证对端不会继续把新会话路由到 draining 节点。该列表随 drain/undrain 立即变化并通知所有节点。
- **流量/会话统计**：每个节点在 5 分钟桶结束时把增量写成带唯一 `id` 的本地 SQLite outbox 行；上传器批量发送；mgr 在事务内按 `(node_id, row_id)` 去重并累加统计；节点只在 mgr 成功响应后删除本地上报行。mgr SQLite 保留 7 天并定期清理。会话明细（逐会话 telemetry）沿用现有本地 SQLite + 上报模型，改用 node token 鉴权并写入 mgr SQLite 索引，保留 7 天；其上报节奏保持现有实时模型，不受 5 分钟桶规则限制。

## 存储与数据模型

### mgr SQLite

mgr 使用本地 SQLite（`controlDB`，默认 `{stateDir}/control.db`）保存：

- `nodes`：`id`（可读名，主键）、`index`（UNIQUE）、`type`、`region`、`external_ip`、`internal_ip`、`labels`（JSON）、`inner`（JSON）、`service`/`access`（JSON）、`cert_serial`（当前证书序列号）、`created_at`、`updated_at`、`revoked_at`。节点 join/metadata sync 时 upsert；`index`/`type` 一经首次注册即绑定节点 ID，不能被后续 sync 修改。
- `node_tokens`：`node_id` 主键、`token_hash`（SHA-256，唯一）、`issued_at`、`revoked_at`、`last_used_at`。明文 token 只在签发响应中出现一次。token 记录同时绑定该节点首次注册的 `index/type`（通过 node_id 引用），rotate/rejoin 时替换该行，旧 token 立即失效。
- `config`：`key` 主键、`value`、`updated_at`；`meta` 表保存 `config_revision`。
- `commands`：`id`（request ID）主键、`node_id`、`kind`、`params`（JSON，含 N/close_at/exit_at）、`created_at`、`acked_at`、`result`、`expires_at`。
- `traffic`：`(node_id, bucket, direction, from_node, to_node)` 主键，`packets`、`bytes`；`session_stats`：`(node_id, bucket, kind)` 主键，按现有 `session`/`self`/`external` 形状保存计数；`stat_ingest`：`(node_id, row_id)` 主键，保存已接收的上传行 ID，保证重试幂等。
- `join_tokens`/`join_used`：join token 的一次性 JTI 及使用状态（替代 etcd token store）；`revocations`：证书吊销序列号、吊销时间，并按 `cert_serial` 关联节点。`POST /api/v1/revoke`（仍按序列号调用）除写入 CRL 外，还要吊销关联节点的 `node_tokens`、清理该节点的 Redis presence/边，使其无法继续 sync/拉命令/上传；另可提供按节点 ID 吊销 token 的管理操作。现有 join token/CRL 接口形状不变。
- 会话明细沿用现有 `session_directions`/session samples 表（现有 `sessionTelemetryDB` 或同一 SQLite 文件），mgr 保留 7 天清理；上传端仍以 `(node_id, session_id, direction)` 幂等。

### mgr Redis

mgr 是唯一 Redis 客户端。新增依赖 `github.com/redis/go-redis/v9`，配置至少包含 `redisAddr`（必需）、`redisPassword`、`redisDB`、`redisTLS`；缺少 `redisAddr` 时 mgr 拒绝启动控制面。Redis 已配置但连接失败时 mgr 仍启动 HTTP/SQLite，按下一节降级。

- 在线：`cloudnet:presence:<nodeID>`，值为包含节点 ID、更新时间的最小 JSON，TTL 由 mgr 的 `presenceTTLSeconds`（默认 45 秒）决定；每次 sync 刷新。mgr 自身的节点可本地写 presence 并周期刷新。
- 拓扑边：`cloudnet:topology:edge:<from>:<to>`，值为 `{from,to,rtt_ms,loss,jitter,cost,updated_at}` 的 JSON，TTL 为节点上报的 `edge_ttl_seconds`。
- 拓扑快照：mgr 定期（建议每 2 秒及每次变更后）从 Redis `SCAN` presence/edge 前缀、结合 SQLite 节点元数据构建快照并计算内容 hash（`topology_version`）。Redis 中不要求固定索引键；快照只作为缓存，不存长期统计。
- Redis 不可用时：mgr 仍启动 HTTP/SQLite，`/readyz` 失败；`/api/v1/node/sync` 返回 503，节点保留缓存和 outbox；UI 在线/拓扑显示不可用；统计上传和已有 SQLite 数据仍可工作。

### 节点本地 SQLite 与缓存

遍历每个 proxy/embed 节点新增本地状态库（例如 `stateDB`，位于节点证书/telemetry 状态目录；默认由实现从现有状态目录推导）：

- `traffic_outbox`：`row_id` 主键（随机 128-bit hex）、`bucket`、`direction`、`from_node`、`to_node`、`packets`、`bytes`、`created_at`。
- `session_outbox`：`row_id` 主键、`bucket`、`kind`（session/self/external）、`created`、`closed`、`packets`、`bytes`、`created_at`。
- `active_commands`：命令 ID、kind、params、收到时间、完成状态，用于节点重启后恢复 drain 计时；`control_cache`：配置、拓扑、proxy 候选的最后有效快照及 revision。
- 现有逐会话 telemetry 本地库保留；节点统计 outbox 与其可以独立文件，均使用 SQLite。

节点 5 分钟收集器只在内存保留当前未满桶（按现有 `trafficstats`/`sessionstats` 行为）；每个 flush 周期把可见增量写成新的 outbox 行并分配唯一 `row_id`。节点崩溃最多丢失当前未 flush 的一个 5 分钟桶；已写入 outbox 的行重启后继续上传。

## 节点接入与控制协议

### 加入与配置

保留现有 join（一次性 join token + CSR + 证书签发）和 renew/CRL 流程，但 join 响应不再包含 etcd 字段，新增：

```json
{
  "cert": "...",
  "ca": "...",
  "control_url": "https://mgr.example:18443",
  "control_token": "<一次性显示的节点控制 token>",
  "control_interval_seconds": 10
}
```

- `control_url` 由 mgr 的 `controlURL` 配置，未配置时按请求 scheme/host 推导。
- 节点控制 token 为随机 256-bit 值（base64url），mgr 存 SHA-256 哈希；节点在 join 状态目录写 `control-token`（0600）或由应用传入。
- `control_url` 在生产环境必须使用 HTTPS（节点配置使用现有 `mgrCA` 校验）；控制 token 不得通过明文 HTTP 发送。仅本机回环开发环境可临时关闭 TLS。
- join 仍由 mgr SQLite 校验一次性 token，并由 CA 签发证书；吊销写入 SQLite。加入后节点注册信息由 SQLite 保存，不再依赖 etcd 租约。证书续期不重新签发控制 token；token 丢失或需要轮换时由管理员重新 join/轮换。
- `POST /api/v1/renew` 签发新证书时必须在同一 SQLite 事务中把该节点的 `cert_serial` 更新为新序列号，并与按序列号吊销的操作串行化（先续期后吊销时吊销新序列号；先吊销后旧序列号续期必须拒绝）。这样运营永远只需用节点当前证书序列号吊销即可同时停掉控制 token；续期失败不得改动原序列号。
- 节点配置：
  - proxy：沿用 `mgr`/`mgrCA` 作为控制 URL/CA（生产必填）；新增 `controlTokenFile`（默认证书目录下 `control-token`）、`controlIntervalSecond`（默认 10）、`stateDB`（默认证书目录下 `node-state.db`）。
  - embed SDK `Config`：移除 `KV`、`EtcdEndpoints`、`Etcd*`、`Registry`；保留 `ManagerURL` 并新增 `ControlToken`、`ControlTokenFile`、`ControlInterval`、`StateDB`。`ManagerURL` 同时用于 sync、统计上传和会话明细上传；设置 ManagerURL 时必须能读取 token。未启用管理控制的独立 SDK 仍可只使用 `ProxyIngress` 运行数据面，但不注册、不产生统计上报。
  - 新增的节点控制客户端建议放在 `internal/controlclient`（供 proxy app 和 embed SDK 共用），负责 HTTP sync、重连、token、通知唤醒、本地快照缓存和 outbox 上传；mgr 不需要节点控制客户端。
- 节点不再读取 etcd；proxy 的 `node.NewAgent`/`node.NewDiscoveryCandidates*` 与 embed 的 `Registry` 注册路径由 control client 取代。proxy 不再从注册表 watch，改从 sync 的 topology/成员快照更新 peer 候选和移除。

### `POST /api/v1/node/sync`

认证：`Authorization: Bearer <control_token>`。mgr 从 token 解析节点 ID，忽略请求中不同的节点身份。请求（JSON）：

```json
{
  "node": { "id": "proxy-300", "index": 300, "type": "proxy", "...": "..." },
  "config_revision": 7,
  "topology_version": "sha256:...",
  "state": { "draining": false },
  "edge_ttl_seconds": 90,
  "edges": [
    { "from": 300, "to": 200, "rtt_ms": 1.2, "loss": 0, "jitter": 0, "cost": 0, "updated": 1760000000 }
  ],
  "acks": [
    { "command_id": "...", "ok": true, "result": "" }
  ]
}
```

- `node` 可只在首次/元数据变化时发送；mgr 以 token 节点 ID 校验 `index`/`type` 必须与该节点首次注册值一致（不符返回 409，不能重新绑定或抢占其他节点的 index）、其余元数据不越界并 upsert `nodes`。`edges` 必须每次发送本节点完整集合；mgr 以来源节点替换该节点在 Redis 中的边（不再出现的边删除），再以 `edge_ttl_seconds` 给每条边设置 TTL。`acks` 在响应前按命令 ID 幂等处理。
- `edges` 允许为空数组；空数组表示该来源节点当前没有可上报边，mgr 删除它之前上报的边。配置/命令上传写 SQLite；presence/边写 Redis 失败时 sync 返回 503，不得返回成功让节点以为权威状态已更新。
- 响应：

```json
{
  "server_time": 1760000010,
  "sync_after_seconds": 10,
  "config": { "revision": 8, "values": { "probe_interval_second": "30", "...": "..." } },
  "topology": {
    "version": "sha256:...",
    "nodes": [ ...在线节点注册信息... ],
    "edges": [ ...当前 Redis 拓扑边... ]
  },
  "draining": [
    { "node_id": 301, "close_at": 1760000300, "exit_at": 1760000600 }
  ],
  "commands": [
    { "id": "...", "seq": 7, "kind": "drain", "params": { "grace_seconds": 300, "close_at": 1760000300, "exit_at": 1760000600 } }
  ]
}
```

- `config` 仅在 mgr `config_revision` 大于节点携带版本时返回；`topology` 仅在 `topology_version` 不同且快照可构建时返回，包含所有在线节点（含 mgr 自身）及当前有向边；proxy 从 `nodes` 中筛出在线 proxy 作为候选，embed 从同一快照取得首跳候选和矩阵/拓扑视图。`draining` 始终附带当前有效 drain 集合（即使 topology 版本未变也要检查变化），proxy/网关/入口节点据此排除目标节点和拒绝新流量；mgr 在 drain 创建、undrain 和节点退出后保持该集合至少到节点 presence 过期，避免 2N 退出后仍在 TTL 内被选为下一跳。`commands` 返回该节点所有未 ack 的命令，按 `seq` 升序。
- 节点收到响应后原子应用并持久化：配置更新现有 probe/path/drain 默认值；拓扑替换本地路由/候选；命令按 `seq` 和 ID 幂等后执行。**ack 表示节点已收到并持久化命令，不是表示 drain 已执行完毕**：节点收到 drain/undrain 后应尽快在后续 sync 的 `acks` 中确认（不要等到 N 或 2N，否则节点退出时来不及 ack）；drain 计时在本地按绝对时间继续执行。节点处理失败时返回 `acks ok=false` 并保留命令重试；未知版本/格式返回 400。HTTP 5xx/网络错误继续使用缓存，按退避重试。
- mgr 在每次成功 sync 时写 Redis presence（TTL），并更新节点 `last_seen`/在线状态；未 sync 的节点 presence 自动过期。
- 节点控制请求只发往 mgr，不向节点/etcd 暴露控制端口；mgr 现有多实例 etcd 共享状态能力删除。

### 通知帧与 mgr 网内链路

- 新增 tunnel 帧类型 `TypeNodeNotice = 18`（载荷可为 `{"reason":"config|topology|command"}`），`DstNode` 为目标节点，`SrcNode` 为 mgr 节点 ID，`Flags=FlagHopByHop`，`TTL=topology.MaxHops`。不改变任何已有帧的语义。
- mgr 的 `mesh` 配置（`meshProxyIngress`、`meshProxyTransport`、`meshCert`、`meshKey`、`meshCA`，均可选；与 mgr 管理 HTTPS 的 `tlsCert/tlsKey` 分开）非空时，mgr 启动 `internal/meshclient`（复用现有 transport/Hello 握手，Hello Payload 为 `mgr`）建立一条到入口 proxy 的 EdgeLink；它不是每个节点的连接，也不注册为数据面 proxy。
- 配置/拓扑/命令变化时，mgr 只为目标节点发送 notice（新建逻辑流写一帧后关闭）。若当前无 EdgeLink，直接跳过；节点轮询仍能以 `sync_interval` 内完成同步。
- drain/undrain 改变全局 `draining` 集合时，mgr 向所有当前在线节点广播 notice 以尽快刷新路由排除表；通知丢失时最多在一个同步周期内补齐。拓扑版本变化通知应合并/限频，避免每次探测更新都向所有节点广播。
- proxy 收到 `TypeNodeNotice`：`DstNode` 为自身时调用通知回调（唤醒本节点 sync），否则走现有 `forwardFrame` 的逐跳转发；`pkg/embed.Node.dispatchFrame` 和 `gateway.Engine.handleEdgeStream` 在收到 `DstNode` 为自身的 notice 时只触发本地 sync 唤醒，不把它交给数据面。mgr 的 mesh client 收到 Ping 回 Pong，其他入站帧安全丢弃。
- **mgr 的 mesh 会话只承载控制通知**：proxy 收到 payload=`mgr` 的 Hello 后只完成 HelloAck，不把该会话写入 `p.links`、不启动节点探测、不贡献本地路由图；后续每条通知是 mgr 新建的一条 stream，首帧为 `TypeNodeNotice`，proxy 按首帧处理并转发/本地投递。mgr 不接收或转发 Open/Data，也不出现在 proxy 候选和路由图中。
- manager 自己不作为统计/数据面节点；只维护节点注册信息和自身 presence。`TypeNodeNotice` 只做提示，不重试、不排队、不代表命令已完成。

### 配置、下线与命令

- 配置写入 `PUT/DELETE /api/v1/config/{key}` 继续更新 SQLite 并递增 revision；mgr 配置页无需改版。节点 sync 应用后缓存；配置变更发送 notice。
- `POST /api/v1/nodes/{id}/drain` 生成 drain 命令并返回现有 drain 视图；`DELETE` 生成 undrain 命令。命令 ID 为 request ID，每节点维护单调递增的 `seq`，`close_at = now + N`、`exit_at = close_at + N`（默认 N 来自配置的 `drain_default_second` 或请求 `grace_seconds`，范围保持 30–86400 秒）。mgr 的 drain GET/节点页显示命令状态（待执行/已执行/失败/已取消）。全局 `draining` 集合以该节点最新 drain/undrain 命令的 seq 为准；节点按 seq 升序应用，晚到的 undrain 必须能覆盖先前的 drain。
- 节点执行 drain 使用现有计时语义；收到 `undrain` 后取消本地计时并恢复接新流量。命令携带 mgr 计算的绝对 `close_at/exit_at`；节点若在 N 之后才首次拉到命令，立即执行已到期的关闭/退出阶段，不重新从当前时间加 N。节点进程在 N/2N 之间重启时从本地 `active_commands` 恢复剩余时间；节点到 2N 主动退出。mgr 不可用不影响已接收命令在节点上的本地计时。
- 命令未 ack 会在后续 sync 重复返回；节点按命令 ID 幂等、按 seq 顺序应用，不能因重放乱序把 undrain 覆盖回 drain。mgr 保留已 ack 命令供 UI 查询，过期后清理参数/结果或保留审计摘要；不在 Redis 中排队。join 对已有节点 ID 重新签发时原子替换 node_tokens 并校验原 index/type，旧 token 立即失效。

## 统计与会话详情

### 节点统计 outbox 与上传

- 现有 `trafficstats.Collector`/`sessionstats.Collector` 的 `Flush` 改为写入本地 SQLite outbox（不再调用 configstore.KV）：每个 flush 快照生成一行或多个行，写入成功后才从内存扣减；交通/会话桶口径、5 分钟 bucket 和字段保持现有 API 语义。
- 新增节点上传循环（默认 5 分钟或 flush 后尽快）从 outbox 取批量行，调用 `POST /api/v1/node/stats`（Bearer token）。请求示例：
  ```json
  { "rows": [
    { "id": "uuid", "kind": "traffic", "bucket": 1760000000, "direction": "in", "from_node": 200, "to_node": 300, "packets": 3, "bytes": 120 },
    { "id": "uuid2", "kind": "session", "bucket": 1760000000, "type": "self", "packets": 2, "bytes": 80 }
  ] }
  ```
  mgr 事务内按 `(node_id,id)` 查 `stat_ingest`：新行才累加到 `traffic`/`session_stats` 并记录 ID；重复行直接视为成功。批量限制建议 5000 行或 4 MiB。
- 节点收到 2xx 后才删除对应 outbox 行；失败/超时保留并重试（指数退避），不因 mgr 暂时离线丢数据。Collector 写入本地 outbox 失败时不得扣减内存中的未刷增量，应保留到下次 flush 重试。mgr SQLite 定时清理 7 天前统计；节点清理 7 天前未上报完的极端积压行（或按容量上限，保留至少 7 天）。
- `stat_ingest` 去重记录与统计桶按相同的保留期清理（至少覆盖 7 天及所有未过期统计桶），避免去重表无限增长；清理不得早于统计行，否则旧行重传会被重复累加。
- 现有流量/会话统计页面 API（`/api/v1/traffic`、`/api/v1/traffic/flow`、`/api/v1/stat`）保持响应形状，只把 KV 读取换成 SQLite 查询；对节点统计的节点 ID/类型仍按现有规则解释。
- 会话明细保持逐会话方向的现有模型：节点本地 SQLite 记录、mgr `POST /api/v1/session-telemetry` 写入现有 mgr SQLite，增加 node token 鉴权和 writer 节点校验；上传成功后按现有 MarkPublished 语义标记，mgr 保留 7 天。会话明细的上报不被 5 分钟统计桶延迟。

### 在线状态与节点/拓扑/页面

- `GET /api/v1/nodes` 返回 SQLite 注册节点 + Redis 在线状态；注册节点离线时带 `online:false`（页面可在节点页展示离线标记，拓扑/路由快照只含在线节点）。删除/吊销节点可清理注册与 token；现有节点详情、drain、网关/服务标签字段保持。管理页面的用户态认证与节点 token 认证必须分开：节点 token 只能调用节点 sync/统计/明细上传接口，不能访问管理 API 或 UI 写操作。
- `GET /api/v1/topology`、`/api/v1/topology/markdown` 和拓扑页从 Redis 拓扑快照 + SQLite 节点元数据生成，保持现有字段、能力/网关/服务分类和 Mermaid 输出；节点掉线后边随 TTL 消失，在线节点列表来自 presence。
- `GET /api/v1/traffic`、`/api/v1/stat`、`/api/v1/session-nodes`、会话明细 API 从 mgr SQLite 读取；7 天保留与现有页面筛选一致。
- mgr 的管理 API 认证、节点 UI 登录、i18n、时区和页面 DOM/JS 路由保持；只调整新增在线状态、命令状态显示的数据来源。`mgr` 自身节点注册信息写入 SQLite，presence 本地写入。

## etcd 依赖清理

删除运行期 etcd 路径，不保留双写或兼容分支：

- 删除/替换：`internal/backend`、`internal/configstore/etcd.go`、`internal/etcdrbac`、`internal/etcdutil`、`internal/matrix/etcd.go`、`internal/pki/etcd_token.go`、`internal/registry/etcd.go`、`internal/app/mgr/etcd_bootstrap.go`；删除 `go.mod/go.sum` 中 etcd 依赖（`go.etcd.io/...`）。
- 移除 proxy `openProxyBackend`/注册/发现/配置 watch 的 etcd 使用；移除 embed `KV`/`EtcdEndpoints`/`Etcd*`/`Registry` 和自建 etcd backend；移除 mgr `backendType`/`etcd*`/`collector`/`etcd-bootstrap` 启动要求；移除 join 响应中的 etcd 字段和 etcd 凭据文件。
- `internal/mgr` 的 KV 挂载（topology/drain/traffic/stat/config）改由 control store/Redis 提供；`setConfig` 等兼容方法可以保留签名但接 SQLite 实现，最终避免运行期 `configstore.KV` 被当成 etcd 使用。节点配置和示例 YAML/文档删除 etcd 项并补 Redis/controlDB/control token/mesh 项。
- 保留 tunnel 数据面、路由、探测、统计桶/会话 telemetry 的业务逻辑；不保留旧 etcd 测试基础设施，测试使用 SQLite + 测试 Redis（如 miniredis）或真实 Redis 集成。

## 故障行为（实现验收口径）

- 节点掉线：presence/边按 TTL 过期；mgr 节点页显示离线，拓扑不再包含掉的节点/边；注册和待下发命令仍保留。
- mgr 掉线：节点数据面继续；使用本地缓存的配置/拓扑/proxy 候选；统计写入本地 outbox 并保留；恢复后 sync 拉取新版本、上传补传。
- Redis 掉线：mgr `/readyz` 失败；node sync 返回 503，节点使用缓存队列；统计上传仍可写入 SQLite（HTTP 可用时）；mgr 重连 Redis 后恢复 presence/拓扑。
- mgr 重启：SQLite 保留注册、token、配置、命令、统计；Redis 临时状态由节点后续 sync 重建 presence 和边；mgr 自身重新写 presence/mesh。
- 通知丢失/无 mgr EdgeLink：节点下一轮 sync 必然补齐配置/拓扑/命令；不依赖通知做计时或重试。
- 4xx token/校验错误：节点不无限重试同一无效 token（记录并对配置告警，依赖人工重新 join/纠正）；5xx/网络错误持续退避重试。

## 实施顺序

1. 控制面存储和认证基础：SQLite control store（节点/token/config/commands/ingest stats/join token/revocation）、Redis 存储，节点 token 签发与 join 响应改造；单元测试覆盖 schema、token、revocation 和幂等。
2. 节点控制客户端和 proxy/embed 接入：新增 `internal/controlclient`，替换节点 etcd 注册/发现/config watch，sync 配置/拓扑快照、持久化缓存；proxy 候选更新；embed 移除 etcd backend；mgr 节点注册/在线状态和节点页切换。
3. 拓扑与配置/下线：节点 sync 上报边、mgr Redis 拓扑快照/版本、配置 revision、命令/ack；drain/undrain 改为命令；mgr 拓扑/配置 API 改数据源。
4. 统计：traffic/session outbox SQLite、mgr 上传接口和 SQLite 查询、7 天清理；会话明细鉴权/保留。
5. 网内通知：新增 `TypeNodeNotice`、mgr meshclient、proxy/embed/gateway 处理与唤醒 sync；通知失败回归轮询。
6. 清理与验证：删除 etcd 代码/依赖/配置/文档/测试；运行全量测试、race、e2e（无 etcd，真实 Redis+SQLite+proxy+embed），验证 445 HTTP 请求、会话路径、节点 drain/undrain、mgr/Redis 故障与恢复。

## 测试与验收重点

- SQLite：节点/token/config/commands/stat_ingest 的唯一键与事务；mgr 重启后持久数据；7 天清理；join token 一次性/吊销。
- 协议：token 身份、节点元数据校验、config/topology revision 只有在变化时返回；重复 ack/重复上传幂等；孤儿/错误版本、过期 token、401/503 行为；sync 请求大小/批量限制。
- Redis：presence/边 TTL 自动消失；节点离线后拓扑/节点页；Redis 断连期间 sync 503、上传仍可用；恢复后重建快照。
- 节点控制：mgr 不可用时使用缓存；恢复后补同步；mgr 通知帧经 proxy 转发到 embed/embed 网关/proxy；通知丢失仍轮询成功；mgr 无 mesh EdgeLink 时仍可用。
- 统计：节点本地 outbox 写入、批量上传成功删除、响应丢失后重试去重、7 天清理；流量/会话页面读数与现有口径一致；会话 telemetry 写入 mgr 且即时可见。
- drain：命令持久、节点 N 停止新流量/关闭会话、2N 退出（或本地测试时钟）、undrain、节点重启恢复计时。
- 数据面回归：无需 etcd 的 3 proxy + embed 网关 + 445 外部 HTTP 请求、会话路径/统计/拓扑页面；`go test ./...`、`go test -race ./...`、`make verify`。
- 路由隔离：模拟 mgr mesh Hello 与通知，确认 proxy 不把 mgr 放入路由候选/探测图；只要 mgr 在线但其他 proxy 不可用，数据面不会选 mgr 作为下一跳。
