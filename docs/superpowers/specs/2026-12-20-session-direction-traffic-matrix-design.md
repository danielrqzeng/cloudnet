# 会话方向记录、会话详情页与流量流向矩阵设计

日期：2026-12-20

状态：用户已确认设计（2026-12-20）；spec review 已通过（2026-12-20）。

## 目标

- 把拓扑页里的节点流量面板移到流量页，拓扑页只保留拓扑图和链路明细。
- 流量页在选中小时下增加 C 矩阵：5 分钟行 × Top 8 有向流向列，支持字节/包量切换、节点筛选，点击格子选中对应的 5 分钟桶。
- 会话按**方向目标节点**采集：外网请求由后端目标节点记 `in`，回包方向由入口节点记 `out`；两条记录共用业务 SessionID，由会话页按 SessionID 合并展示。
- 会话页从“逐节点扁平记录”改为会话列表 + 点击展开详情，展示会话如何产生、路径/节点、能力/端口、外部来源、耗时、两个方向记录及 5 秒级入/出流量稳定性。
- 保持现有页面视觉、i18n、时区和数据面路由/转发协议不变。

## 非目标

- 不修改 proxy 路由、隧道帧格式、`FlagIngress` 转交方式，不新增 FlowID/Call-ID 字段。
- 不把 manager 变成会话数据面；节点本地 SQLite 仍是会话记录权威，manager 只存索引/副本。
- 不做任意可配置采样频率；采样固定 5 秒。
- 不改变现有 5 分钟流量桶键格式（`{prefix}/traffic/...`）和会话桶统计（`sessionstats`）的写入格式。
- 不重做侧边栏、登录、认证或整体视觉风格；不引入新图表库。
- 不保留旧 `session_details` 表在会话页的展示；旧表保留但新方向模型不再读写它。

## 已确认的业务语义

### 方向与记录节点

- 一次业务会话由**入口节点**（例如 `embed-endpoint`）在接受外部请求时生成一个业务 SessionID；该 ID 随入口流/帧传递，所有节点使用同一个 ID，manager 不生成或改写。
- 每个方向只由该方向的**目标节点**记录一条：
  - 入向 `in`：外网请求 → 入口网关 → proxy → **后端目标**（例如 `embed-http-445`）。由后端目标记录它从入站流读到的包量/字节。
  - 出向 `out`：后端目标回包 → proxy → **入口节点**（例如 `embed-endpoint`）→ 外网。由入口节点记录它写到外网的包量/字节。
- 两条记录的 `SessionID` 相同；回包方向的记录节点是回包流量的目标节点（入口节点），不是固定挂在入口网关名下。
- 逻辑字段：

  | 字段 | in 记录（后端目标） | out 记录（入口节点） |
  | --- | --- | --- |
  | `node_id` | 后端目标 ID（写入者/本方向目标） | 入口节点 ID（写入者/本方向目标） |
  | `gateway_node_id` | 入口节点 ID | 入口节点 ID |
  | `target_node_id` | 后端目标 ID | 后端目标 ID |
  | `direction` | `in` | `out` |
  | 计数 | 后端从入站流读到的字节/读操作次数 | 入口节点写到外网的字节/写操作次数 |
  | 路径 `nodes` | 入口→…→后端 | 后端→…→入口（反向） |
  | 开始时间 | `IngressMeta.CreatedAt` | 入口连接接受时刻，同一值 |
  | 结束时间 | 后端入站连接关闭 | 入口外网连接关闭 |

- `nodes` 按该记录方向的实际行进顺序保存；没有 `Path` 时按入口/目标 IDs 回退为两种节点的路径，不伪造中间节点。
- 新记录正常情况下两条记录都取同一入口接受时刻作为 `start`；会话列表的 `start = min(record.start)`、`end = max(record.end)`（只取已完成记录，见下文 `present` 语义），耗时 = `end - start`。旧入口缺少 `CreatedAt` 时允许两侧 `start` 不同，仍按 `min`/`max` 汇总。
- 每个方向记录一条；不允许同一个 `(node_id, session_id, direction)` 并行写多条。若同一节点同时是入口和后端，允许同节点各有一条 `in` 和 `out`。
- 业务方保证 SessionID 在所有入口节点和所有时间上全局唯一（manager 用 SessionID 跨节点合并）；manager 和节点不额外生成二级随机 ID。冲突时按 `(node_id,session_id,direction)` 覆盖最新记录。

### SessionID 生成入口

- 入口网关在接入外部连接时生成默认 ID（在 7 天保留窗口和常规会话量下碰撞概率可忽略），并把 ID 写入 `tunnel.Frame.Session` 与 `IngressMeta` 对应的入站流，后端目标直接使用该 ID。默认回退生成器不能直接使用各节点独立从 1 开始的 `ingressSeq`：它改为 **nodeID（校验 ≤ 65535，高 16 位）+ 48 位随机数**（`uint64(nodeID)<<48 | random48`，非零），避免多网关和节点重启场景合并/覆盖旧会话。
- 同时提供 SDK 显式传入接口：`pkg/embed.Config` 增加可选的会话 ID 生成回调（名为 `SessionIDGenerator` 或等价配置项），入口网关接受连接时调用，入参包含入口节点 ID、协议、能力 ID、端口、外部来源、接入时间；返回非零 ID 时使用返回值，返回 0 时回退到上述默认全局唯一生成器。`gateway.Config` 提供对应回调，`pkg/embed` 负责把业务回调传入 gateway。
- 业务回调必须每次返回非零且在保留窗口内全局唯一的值；本迭代不使用目标侧 `SessionConn.SetSessionID` 做跨节点改名，入口生成值就是两条记录共用的最终 ID。
- 仍保留 `SessionConn.SetSessionID` 的现有本地 API；本地 `Recorder.Rename(old, new)` 对同一节点的**所有方向记录**原子改名（目标不存在或 new 已占用时失败且不修改），不传播到另一节点，也不作为本流程的业务 ID 来源。

### 采样

- TCP/UDP 入口会话的每个方向按固定 **5 秒**采样；样本是每个区间的增量（不是累计值），字段 `{at, packets, bytes}`，`at` 为区间结束的 Unix 秒。
- 会话存活期间每个 5 秒区间都记一个样本；无流量区间记 0，这样折线能反映会话是否稳定。连接关闭时补记最后一个不足 5 秒的区间（若该区间有数据）。
- 每个方向最多保留最近 720 个样本（1 小时）；超过时丢弃最旧样本。总包量/总字节和延迟分位不受样本上限影响。
- 采样不阻塞数据转发；样本在节点本地持久化并随完成的记录发布给 manager。

### 数据面覆盖范围

- TCP externalTraffic 入口（`FlagIngress`）和 UDP externalTraffic 入口都按相同方向模型记录：后端目标记 `in`，入口节点记 `out`。
- UDP 入口流在**双向均无数据报 60 秒**后关闭并结束两个方向的记录（任一方向的数据报重置空闲计时）；否则 UDP 会话只在租约/流关闭时才完成。
- 直接 `DialSession` 发起的 embed-to-embed 会话暂不使用新的逐会话方向记录；本迭代只覆盖 externalTraffic 入口会话。
- 现有 `sessionstats` 5 分钟会话桶的写入键和口径保持不变；新增方向记录不改变它的写入。

## 数据模型与存储

### 记录结构

`internal/sessiontelemetry.Record` 扩展为（字段名可按实现微调，JSON 语义必须保持）：

```go
type TrafficSample struct {
    At      int64  `json:"at"`
    Packets uint64 `json:"packets"`
    Bytes   uint64 `json:"bytes"`
}

type Record struct {
    SessionID    uint64
    NodeID       uint32   // 写入本记录的方向目标节点
    Direction    string   // "in" | "out"
    GatewayNodeID uint32  // 入口节点
    TargetNodeID  uint32  // 后端服务节点
    Protocol     string
    CapabilityID string
    Port         uint16
    Remote       string
    Start        int64
    End          int64
    Nodes        []uint32 // 按本方向行进顺序
    Packets      uint64
    Bytes        uint64
    Latency      Histogram // 本方向观测到的延迟
    Samples      []TrafficSample
    Revision     uint64    // 本地修改版本；发布/路径补丁递增
}
```

- 删除新记录对旧 `External*`/`Self*` 双计数字段的依赖；旧字段不再进入新方向 API。实现可以用显式转换函数把旧调用方迁移到 `Packets/Bytes`，但不能让两条记录重复计算同一方向。
- `Latency` 用现有直方图类型，保留 TP50/TP75/TP90/TP99 的计算。`in` 记录使用后端入站分块观测值；`out` 记录使用入口现有的**反向分块直方图**（目标写出→入口读到的观测值），不新增外部连接写耗时埋点，并在页面标注为“观测延迟”。
- `CapabilityID`/`Port` 来自入口租约和本地监听租约：入口记录取 gateway `lease.cap.ID`/`lease.port`，目标记录取本地 listener/packetListener 的 capability 与 port；`Remote` 来自 `IngressMeta.Remote`（入口用外部连接地址）；`GatewayNodeID` 目标从 `Frame.SrcNode` 取，入口为自身；`TargetNodeID` 目标为自身，入口初始为 lease.owner 并在目标路径报告中校正为路径末节点。
- 入口记录在收到目标路径报告后把 `nodes` 反转为回包方向；目标记录始终保存它收到的入向路径。允许路径报告先于/晚于 finish，后到仍更新并标脏；若记录已从内存 evict（但仍在本地 SQLite 保留期内），`MergeReport` 从本地 SQLite 按 `(node_id,session_id,"out")` 重建记录、更新路径与目标节点并递增 `Revision`，没有本地记录则忽略。

### 本地与 manager 存储

- 本地 Recorder 的内存 map 从 `map[sessionID]*Record` 改为按 `(session_id, direction)` 存键；`Begin/Count/Finish/AddLatency` 等方法明确携带 direction（或接收完整键）。同一节点可以同时有同一 SessionID 的 `in` 和 `out`。
- 节点本地 SQLite 使用新表 `session_directions`：
  `PRIMARY KEY (node_id, session_id, direction)`，值列为 JSON 记录；旧 `session_details` 表保留但不读写，避免升级时把旧网关单记录误当成方向记录。新表为空是正常状态。
- manager SQLite 使用同结构新表；`Put` 按 `(node_id,session_id,direction)` upsert。`List` 读取记录；`Find(sessionID)` 返回该 SessionID 的所有方向记录；聚合查询按 SessionID 分组。
- `OpenStore` 只创建新表，不做旧数据迁移。测试用新临时 DB 验证；文档说明旧历史记录不会出现在新会话页。
- 节点发布：目标节点和入口节点的 Recorder 都按现有 `ManagerURL`/`publishTelemetry` 发布已结束记录；每条记录带完整方向和样本 JSON。每条记录维护递增 `Revision`，publisher 只发送确认版本之前的记录，成功后记录确认版本，失败则按现有循环指数退避重试；路径补丁等更新使 `Revision` 增加并重新发布。每次循环可取有限条记录（建议最多 32 条）**逐条 POST 单条记录**（仍由下方单条 POST API 接收，单条 body 上限 4 MiB），避免每 2 秒重发全部历史会话。
- 本地 SQLite 记录行同时持久化 `revision` 与 `published_revision`（或等价的未发布/已确认状态），使节点重启后不会把已确认记录全部重发，且保留期内可继续处理晚到的路径报告。
- 保留策略：内存 Recorder 在记录发布确认后移除已完成记录；本地 SQLite 与 manager SQLite 保留最近 7 天（可按时间或记录数清理），清理不删除尚未发布成功的本地记录；详情 API 仍按需读取。
- `session-nodes` 的 `AggregateNodes` 改为**每个已完成 SessionID 只计一次**：优先使用 `in` 记录，`entry=gateway_node_id`、`target=target_node_id`；只有 `out` 记录时用相同字段。旧记录（无方向字段）跳过，避免把两条方向记录重复计入“产生/处理”。

### Manager API

- `POST /api/v1/session-telemetry`：接收单条**已完成**方向记录，校验 `session_id != 0`、`node_id != 0`、`direction ∈ {in,out}`、`end > 0`（校验失败 400）；节点不发布活动记录。节点上报时 `session_id` 使用 JSON number；保持现有无 API 认证的节点上报方式。
- `GET /api/v1/session-telemetry`（认证）把记录按 SessionID 合并后返回会话摘要列表，支持现有查询形态并明确：
  - 响应为 `{"sessions": [<摘要>...]}`；每项摘要的字段如下。**GET 响应中所有 `session_id`（摘要和详情 `records[]`）都必须序列化为 JSON string**（Go `json:",string"`/等价方式），因为默认 ID 可超过 JS `Number.MAX_SAFE_INTEGER`；页面用该字符串显示、拼详情 URL 和做 q 前缀查询。节点 POST 的请求体仍是 number。
  - `limit` 默认 10、最大 200，按**会话**数量截断；按 `start` 倒序。
  - `q` 匹配 SessionID 数字前缀或协议（沿用现有大小写不敏感行为）。
  - `node` 匹配任一记录的 `node_id`、`gateway_node_id` 或 `target_node_id`。
  - `since`/`until` 按会话 `start`（Unix 秒）过滤，区间为 `[since, until)`（`since` 含、`until` 不含）；`protocol` 可新增等值过滤。manager 必须先在 Store 层按 SessionID 分组、合并（`min(start)`、`max(end)`、优先 `in` 的路径），再在 Go 层做 q/node/since/until/protocol 过滤，最后按会话 `limit` 截断；不能先对原始记录 SQL `LIMIT` 再分组。
  - 只合并至少有一条 `end > 0` 方向记录的会话；未完方向不进入 manager，`*_present` 只在对应方向存在**已完成**记录时为 true。摘要字段包含 `session_id,start,end,duration_ms,protocol,remote,gateway_node_id,target_node_id,capability_id,port,nodes,in_present,out_present,in_packets,in_bytes,out_packets,out_bytes,record_count`。`nodes` 优先取 `in` 记录方向；无 `in` 时取 `out` 记录的反向（转回入口→目标）。缺少某方向时对应计数为 0 且 `*_present=false`，页面显示 `—`，不能伪造为真实零记录。
- `GET /api/v1/session-telemetry/{id}`（认证）返回 `{session: <摘要>, records: [<完整方向记录含 samples>]}`；`id` 按十进制字符串解析为 uint64，非法 400，不存在 404。详情不受列表 `limit` 影响；记录按 direction 排序（in 在前、out 在后），再按 node_id。每条方向记录除了 `latency` 直方图外，详情 API 另给出 `p50,p75,p90,p99`（manager 用现有 `LatencyBounds` 计算，单位 ms），页面直接展示这些百分位。响应中的 `session_id` 同样是 JSON string。
- `session-nodes` 的聚合改为按 SessionID 去重；API 形状保持不变。
- manager 列表/详情的节点名不在 JSON 中固化：页面用现有 `/api/v1/nodes` 的注册名按 index 解析，未注册时回退数字 ID。节点列表加载失败不阻断会话功能。

## 数据采集流程

### 入口节点（out 记录）

1. 入口网关 `forwardIngress`（TCP）或 `forwardUDP`（UDP）接受外部连接/UDP 流，生成或调用业务 SessionID；入口节点 Recorder 开始一条 `direction=out` 记录，`node_id=gateway_node_id=入口`、`target_node_id=lease.owner`，路径暂存入口→目标，开始时间为入口接受时刻。
2. 转发请求期间入口只统计**写往外网连接**的字节/写操作（TCP 的 edge→external 回调；UDP 回写到 external packet conn），用这些计数更新 out 记录的计数和 5 秒样本。请求方向的入站计数不再记到入口记录。
3. 入口记录结束于外网连接/流关闭；收到目标路径报告时把路径设置为反向，并把 `target_node_id` 校正为路径末节点。

### 后端目标（in 记录）

1. embed 目标收到 `FlagIngress` 的 `TypeOpen` 并解出 `IngressMeta` 后，在本节点 Recorder 开始 `direction=in` 记录：
   `session_id=f.Session`、`node_id=target_node_id=自身`、`gateway_node_id=f.SrcNode`、`protocol/capability_id/remote/created_at` 来自元数据；`port` 取本地 listener/packetListener 的实际端口；`nodes=frameRouteNodes(f)`。
2. 目标把应用读到的入站字节/读操作计入 in 记录（TCP 在 `ingressConn.Read` 计数；UDP 在 `readPacketStream` 收到并投递给应用的 datagram 计数），同时按 5 秒采样。目标写回的回包字节不计入 in 记录。
3. 目标入站连接/流关闭时结束 in 记录，并仍把观察到的路径（以及现有必要的延迟报告）发回入口节点；目标自身把 in 记录持久化并发布到 manager。目标不再只做“给入口记录补延迟/路径”的角色。

### 时序与兼容

- out 和 in 记录的 `start` 应使用入口 `CreatedAt`；若旧入口未带 `CreatedAt`（0），目标用自身接受时刻，入口用接受时刻。
- `IngressMeta` 当前已有 `LeaseID/CapabilityID/Protocol/Remote/CreatedAt/Telemetry`；本迭代不新增帧字段。目标通过本地 listener/packetListener 取 capability/port，通过 `f.SrcNode` 取入口。
- 任何一侧未配置 telemetry 时只显示存在的方向记录；页面提示缺失方向是“无记录”而不是零流量。
- 记录数量随 5 秒采样增长；Store/Recorder 的列表和聚合查询增加新表字段查询，详情接口返回样本；避免在 list API 返回样本导致列表过大。

## 流量页设计

### 面板迁移

- 从 `internal/mgr/topology_ui.go` / `internal/mgr/assets/topology.js` 移除节点流量面板、`flowPanel`、`flowRange`、`flowRequest`、`topology:select` 触发加载逻辑等；拓扑页点击节点只保留图内高亮和同层邻居卡片，不再请求 `/api/v1/traffic/flow`。
- 把同一节点流量面板及其 SVG/HTML 渲染器迁到流量页（可放在 `traffic_ui.go` 或共享 JS），继续调用现有 `GET /api/v1/traffic/flow?node=&window=&tz=`，保留现有时间窗选项（5m/1h/hour/day）和节点中心图布局。
- 流量页增加节点选择入口：面板内的节点下拉框列出当前选中小时有流量或已知节点（显示注册名/数字 ID）；点击流量页节点柱图中的节点行也可切换面板节点。面板没有选择节点或没有数据时显示引导/空状态，不请求无效 node=0。
- 节点的流量面板使用它自己的时间窗选择器，不强制跟随 5 分钟桶；节点柱图和流向矩阵跟随选中的 5 分钟桶（见下）。

### 流向矩阵（C）

- 放在选中小时的 5 分钟桶按钮下方、节点流量柱图上方；标题带小时范围。
- 行 = 所选小时的 5 分钟桶（按时间正序，最多 12 行）；列 = Top 8 **有向流向** `from→to`，按所选指标在整小时的合计从高到低排序；相同值按 from、to 升序。流向只聚合 `direction=="out"` 的节点行（一跳由源节点 out 行唯一计数，`in` 是同一跳的目标侧观测，不能与 `out` 相加）；`from==0` 或 `to==0` 的外部观测不进入节点流向矩阵。节点流量柱图仍分别使用该节点的 `in`/`out` 行。
- 指标切换：“字节”（默认）/“包量”；切换只重排/重算矩阵，不重新请求小时数据。矩阵始终使用有向流向，不受页面顶部“总量/入站/出站”热力图切换影响。
- 节点筛选：矩阵旁提供“节点”下拉，选项为当前小时规范流向中出现过的节点（含“全部节点”）；选定节点后只保留 `from==node || to==node` 的流向，再按该过滤后的 Top 8。默认“全部节点”。切换节点筛选时保留当前选中的 5 分钟桶。
- 每个单元格显示该 5 分钟桶该流向的字节（按现有 `fmtBytes`）或包量（整数），并以所选指标做颜色强度；0 值显示淡色/0，不画假数据。单元格带 `title`/tooltip 给出完整数值和流向名。
- 点击单元格或行标签将 `selSlot` 设为该 5 分钟桶，更新选中高亮、节点流量柱图和 5 分钟明细表；不改变顶部的小时筛选。矩阵自身不触发 `/api/v1/traffic` 额外请求。
- 小时数据加载失败时清空矩阵并显示该小节错误；该小时没有流向时显示“该小时没有流向流量”；节点筛选在该小时重新加载后若节点不存在，重置为“全部节点”。
- 日期/小时/时区切换沿用现有 `loadHour` 路径重新加载；矩阵与节点柱图共用同一 `hourData`。移动端矩阵在自己的滚动容器内横向滚动，不造成页面级溢出。
- 节点名使用现有 `/api/v1/nodes` 的注册名映射，注册名缺失时回退数字 ID；矩阵图例/列头显示 `name→name`。

### 现有节点流量柱图与明细

- 继续保留现有“节点流量”小节：跟随选中的 5 分钟桶，按节点显示字节/包量入/出柱（此前已实现）。矩阵在它上方，二者都使用注册名映射和同一选中桶。
- 5 分钟明细表继续保留在下方，保持现有方向和节点标签格式；点击矩阵格子后同步过滤/选中对应桶的明细。
- 顶部“总量/入站/出站”只影响热力图和 5 分钟桶按钮的指标配色；矩阵有自己的字节/包量开关，节点柱图始终显示两种指标。

## 会话页设计

### 保留部分

- 顶部日期/小时/节点筛选、节点会话柱图、5 分钟会话桶表保持现有位置、统计口径和刷新行为。
- 顶部“节点”下拉只筛选 5 分钟会话桶表，不传入 `/api/v1/session-nodes`；节点会话柱图仍显示该时间窗所有产生/处理节点。
- 时区切换仍按共享导航的整页 reload 行为处理。

### 新会话列表

- 把当前“逐会话详情”的扁平节点记录表替换为“会话记录”列表；列表上方保留/调整搜索、起止时间、条数和查询控件，增加“刷新”按钮。
- 一行一个业务 SessionID（按列表 API 合并），按 `start` 倒序、受 `limit` 限制；列包括：会话 ID、开始时间、耗时、协议、外部来源、入口网关、目标节点、能力/端口、经过节点、入向包/字节、出向包/字节。文件较大列允许表格内部横向滚动。
- 列表查询：现有搜索/时间/条数控件操作列表；查询只刷新列表并收起当前详情；列表加载失败显示错误行/提示，不破坏上方节点桶表和节点会话柱图。
- 行可点击；选中行高亮。点击一行加载该会话详情；再次点击同一行关闭详情。列表刷新后选中行消失则关闭详情。
- 页头“刷新”重新加载节点会话柱图、5 分钟桶表和会话列表；若当前有选中会话，也在列表成功后重新请求详情；详情失败只显示详情错误，不清空列表。顶部筛选“查询”仍只作用于节点柱图/会话桶表；列表自己的“查询”只作用于列表/详情（与现有独立筛选约定一致）。
- 空列表显示“该时间段没有会话”；页头/列表加载中显示加载态；顶部筛选和列表筛选互不覆盖。

### 会话详情面板

- 详情在列表下方展开；包含：
  1. **会话摘要**：SessionID、开始/结束/耗时、协议、外部来源、入口网关、目标节点、能力/端口；显示一句产生说明（入口节点接受外部连接时生成 SessionID，路径节点与方向记录见下）。
  2. **经过节点**：分别显示 `in` 路径（入口→…→后端）和 `out` 路径（后端→…→入口），用节点注册名（/数字 ID）和箭头；无对应方向记录时显示“无 in/out 记录”，不伪造路径。
  3. **方向记录表**：每行一个方向记录，列为方向（入向/出向）、记录节点、入口节点、目标节点、开始/结束/耗时、包量/字节、延迟 TP50/75/90/99、样本数；缺失方向不显示行。样本数可提示“按 5 秒采样”。
  4. **流量稳定性**：入向和出向各一张独立折线图（或共享时间轴的上下两图），显示每个 5 秒样本的字节/包量。图上方提供“字节/包量”切换（默认字节）；无对应记录隐藏该图并显示说明；有记录但无样本显示空状态。图使用原生 SVG，含图例、时间 x 轴、y 轴最大值/值标签（至少 hover/title 显示完整值）；不引入图表库。
  5. 若某方向存在但计数为零，显示 0；若整条方向记录不存在，显示 `—`/无记录，不混同。
- 详情接口加载失败显示本地化错误并保留列表；关闭详情清除选中和图表；打开另一会话先清空旧详情再加载，避免旧图残留。
- 样本最多 720 点；详情显示说明“每 5 秒采样，数值为该区间增量；超过 1 小时的样本只保留最近 720 个点”。

### i18n 与视觉

- 新增中英文文案：矩阵标题/指标/节点筛选/空状态、节点流量面板迁移提示、会话列表列名、会话详情标签、无方向记录、样本说明、加载/错误/空状态等；静态 HTML 用 `localizeHTML` 文案对，JS 动态文案用 `window.__MGR_LANG__` 三元。
- 保持现有浅色 framed-sheet/表格 token、teal 入站/amber 出站配色；不引入外部依赖。
- 增加稳定 `id`/class/aria 标签，便于页面测试与浏览器验收。

## 影响文件（实现计划参考）

- `internal/sessiontelemetry/store.go`（及新文件）：`TrafficSample`、`Record` 扩展、新表、方向键、`Recorder` 双方向/采样/限长、List/Find/Session 查询、`AggregateNodes` 按 SessionID 去重、测试。
- `internal/gateway/ingress.go`、`internal/gateway/udp_ingress.go`、`internal/gateway/engine.go`、`internal/gateway/lease.go`：入口 out 记录、方向计数、路径反向、业务 SessionID 回调/默认 ID。
- `pkg/embed/control.go`、`pkg/embed/packet_listen.go`、`pkg/embed/embed.go`、`pkg/embed/gateway.go`：目标 in 记录、TCP/UDP 计数与采样、入口回调适配、目标路径报告。
- `internal/mgr/telemetry.go`、`internal/mgr/session_nodes.go`、`internal/mgr/server.go`：新 ingest/list/detail API、聚合去重、样本 body 上限、i18n。
- `internal/mgr/topology_ui.go`、`internal/mgr/assets/topology.js`、`internal/mgr/traffic_ui.go`、`internal/mgr/pages.go`、`internal/mgr/ui.go`、`internal/mgr/i18n.go`：迁移节点流量面板、C 矩阵、会话列表/详情/稳定性图、刷新契约和样式。
- `docs/session-telemetry.md`、`docs/mgr-topology.md`、`docs/mgr-operations.md`、`README.md` 及相关测试。
- 新测试：sessiontelemetry 方向键/采样/新表/聚合去重；manager ingest/list/detail/过滤/样本；gateway/embed 方向记录 e2e；topology 不再含 flow panel；流量矩阵与节点筛选、点击选中；会话详情图表；390/768 无页面级横向溢出；`node --check` 与全量/race 测试。

## 验收标准

1. 拓扑页不再显示节点流量面板、不再请求 `/api/v1/traffic/flow`；点击拓扑节点只做图内交互。
2. 流量页可看到节点流量面板并通过节点柱图/下拉选择节点；C 矩阵显示选中小时 5 分钟行 × Top 8 流向，默认字节，可切包量、按节点筛选，点击格子选桶且节点柱图/明细同步；空状态/错误/移动端正常。
3. 用两个 embed 测试：外部请求经 `embed-endpoint`（入口/网关）通过 proxy 到 `embed-http-445`（后端目标）；后端记录 `in`，入口记录 `out`，两条共用同一业务 SessionID；返回内容正确。
4. 会话页列表一行一个 SessionID；详情展示产生信息、路径、能力/端口、方向记录、5 秒采样稳定性图；缺方向/缺样本/空状态明确；两个方向记录不会被当作两个会话。
5. 页面和 API 测试通过，`go test ./...`、`go test -race` 涉及包、JS 语法检查、浏览器验收通过；现有 `/api/v1/session-telemetry` 改为新形状后与所有页面/调用方一致。
