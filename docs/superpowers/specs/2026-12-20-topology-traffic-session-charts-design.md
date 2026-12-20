# 拓扑三列、节点流量与会话柱图设计

日期：2026-12-20

状态：用户已确认设计（2026-12-20）；spec review 通过（2026-12-20）。

## 目标

- mgr 拓扑从左到右改为 `embed-能力`、`proxy`、`embed-外网`，隐藏 mgr 和没有 `externalTraffic` 的普通 embed。
- 流量页在选中的 5 分钟桶下增加“节点流量”柱图，同时展示每个节点的入站/出站字节数和包数，隐藏零流量节点。
- 会话页增加“节点会话”柱图，按已完成会话展示每个节点的产生数量和处理的会话数量。
- 保持现有 mgr 视觉风格、交互方式和数据面协议不变。

## 非目标

- 不修改 embed/proxy/mgr 的注册、探测、路由、转发、会话采集或 telemetry 写入协议。
- 不新增会话开始事件、不在数据面增加 session handled 计数器；会话柱图只统计已经结束的 telemetry 记录。
- 不改变会话页顶部“节点”下拉框对会话桶表的筛选语义。
- 不重做整体管理页面风格，不引入前端框架或新的图表库。

## 已确认的业务口径

### 节点角色

- 所有模式判断使用 effective mode：`ServiceCapability.EffectiveMode()` 为空时等同于 `listen`，与 `internal/types/config.go`、`pkg/embed` 的网关启动逻辑一致。现有 `internal/mgr/assets/topology.js` 的 `isGatewayNode` 只共享“空 mode 视为 listen”的默认语义；它的 Access 逻辑和角色分类不能复用，必须按下面的外网角色规则重新实现。
- `embed-能力`：声明了 `externalTraffic`，且所有 `externalTraffic` 服务的 effective mode 都是 `capability` 的 embed。
- `embed-外网`：声明了 `externalTraffic`，且至少有一个 `externalTraffic` 服务的 effective mode 是 `listen`（包括省略 `mode`）的 embed 网关。
- 没有 `externalTraffic` 的普通 embed 不出现在拓扑中。
- 一个 node 同时存在 capability 和 listen 服务时，在拓扑中只归为 `embed-外网`（listen 优先），并在节点上同时显示网关和能力标记，避免重复节点和重复连线。
- mgr 节点不显示在拓扑、图例、可点击节点、Mermaid 分组和拓扑统计中。

### 会话归属

- 产生节点：会话路径 `Nodes[0]`（入口网关）。
- 处理节点：会话路径 `Nodes[len(Nodes)-1]`（目标节点）。
- 路径只有一个节点时，该节点同时计一次产生和一次处理。
- 只统计已完成会话，按会话创建时间（`Start`）归入所选日期/小时。
- 流量柱图跟随选中 5 分钟桶；会话柱图跟随会话页现有的日期/小时筛选。

## 拓扑页设计

### 布局

从左到右固定三列：

1. `embed-能力`：能力声明节点，节点标记“外网能力”。
2. `proxy`：proxy 节点，节点保留现有 proxy 样式。
3. `embed-外网`：网关节点，节点标记“网关”；同时具备能力的节点额外带“能力”标记。

- 节点仍只显示数值 ID；完整名称由 `title`、点击后的详情和右侧明细表提供。
- 三列始终按上述顺序布局；没有节点的列仍保留列标题和空槽位。所有可见节点都为空时仍保留三列空槽，并在图表区域显示本地化“暂无可见节点”提示，不绘制边。
- 移除 mgr 分组、图例中的 mgr 颜色/项、mgr 节点和 mgr 相关合成节点。
- 顶部“节点数 / 可用边数 / 图中条数”和行详情只统计过滤后的可见节点与可见边。
- 保留现有同层连接不画线、点击节点后显示邻居卡片、RTT 数字贴边和按源类型着色的规则。新的列分组不等同于节点 type，连线分组按列角色计算。

### 后端拓扑数据

- 拓扑快照在生成 `topologySnapshot` 时按节点注册的 `externalTraffic`（`NodeRegistration.Service`）模式过滤节点；`internalTraffic` / `NodeRegistration.Access` 不参与拓扑列分类：

| 节点 | 是否可见 | 角色 |
| --- | --- | --- |
| proxy | 是 | `proxy` |
| embed，有 listen（含省略 `mode`）服务 | 是 | `gateway` |
| embed，只有 capability 服务 | 是 | `capability` |
| embed，有 listen（含省略 `mode`）和 capability | 是 | `gateway`，附带 capability 标记 |
| embed，没有 `externalTraffic` | 否 | — |
| mgr | 否 | — |

- 无节点注册记录、无法判断外网模式的合成 embed 节点不显示；proxy 节点仍需有注册记录或已有拓扑链路信息时才显示。
- 一条边只有在 `From` 和 `To` 都在可见节点集合中时才保留；指向 mgr、普通 embed 或不可见合成节点的边被过滤。
- 服务端使用统一角色判定函数（`capability` / `proxy` / `gateway` / `hidden`）过滤节点和生成 Mermaid；前端按注册节点的 `service` 模式计算列角色，不再仅按 ID 段猜测 embed 列。保留现有 `NodeRegistration` JSON 结构，不新增额外角色字段；`capability` 徽标根据服务模式计算。
- 前端必须新增只按 `service[].effective mode` 判定的角色函数，不能直接复用当前 `isGatewayNode`（它把 `access` 也算作网关，且 `isCapabilityNode` 在网关节点上为 false，会错误隐藏 Access-only embed 和双标记节点）。`topology_ui.go` 的 `layerOf`/计数、`topology.js` 的列布局和 `pair.same` 都必须改用该角色函数。
- 同时有监听和能力标记的节点在节点右上角使用一行标签 `网关·能力`（或等价的不重叠排布），不得把两个标签画在同一坐标；普通网关只显示 `网关`，纯能力节点只显示 `能力`。
- API 的 `edges` 保留可见节点之间的全部原始边（包括失败方向和同列边）；页面标题计数和右侧明细表继续沿用现有规则，只显示成功的跨列边，同列边通过点击节点的邻居卡片展示。`linkStyle` 颜色仍按节点 `type`（embed/proxy），不因列角色改变。
- `Version`、`GeneratedAt`、`Edges` JSON 结构和排序保持稳定，便于现有表格和测试复用。

### Mermaid Markdown

- 使用三个分组：`g_capability`（`embed-能力`）、`g_proxy`（`proxy`）、`g_gateway`（`embed-外网`）。
- 节点基础标签仍是数字 ID；gateway 同时具备能力时通过 Mermaid `classDef`/`class` 附加 `gateway` 与 `capability` 样式，不把角色文字拼进节点 ID，避免标签歧义。
- 不生成 mgr 分组、mgr 节点、mgr 边或普通 embed 分组。
- 保留每条有向边的 RTT 标签、`linkStyle` 源类型颜色和失败方向不标耗时的现有规则。

### 交互

- 点击节点仍高亮相邻链路并淡化其余链路/标签，点击空白或再次点击取消。
- 点击节点后同列连接改为邻居小卡片，其他列连接保留；分类按角色列而不是旧 `type` 分组。
- 移动端保持现有的横向滚动容器，不产生页面级横向溢出。

## 流量页设计

### 位置与触发

- 在现有流量页的选中小时区域中，位于 5 分钟桶按钮下方、5 分钟明细表上方，增加“节点流量”小节。
- 小节标题带选中日期与时间范围，例如 `节点流量 · 2026-12-20 12:00–12:05`。
- 默认选中最新有数据的 5 分钟桶；点击其他 5 分钟桶按钮时，明细表和节点柱图同步刷新。
- 顶部“总量/入站/出站”切换继续控制热力图和 5 分钟桶按钮的指标配色；节点柱图始终同时展示入站/出站数据，不受该切换影响。
- metric 切换必须保留当前 `selSlot`，只用已加载的当前小时数据重新渲染热力图/5 分钟按钮；不得调用会重置 `selSlot` 的 `loadHour()`，否则节点柱图会无提示跳回另一个 5 分钟桶。

### 数据与图表

- 使用现有 `GET /api/v1/traffic?tz=...&day=...&hour=...` 返回的 `buckets`，复用 `loadHour` 已按本地分钟归入的 `slots`；选中桶的点集合取 `slots[selSlot].points`（每个点自带 bucket），再按 `Node` 汇总 `Direction=in/out` 的 `Packets` 和 `Bytes`。日期、小时边界继续由现有 API 按请求时区解释，跨夏令时日期/小时的处理沿用现有行为，不在本次扩大范围。
- 面板并排两张横向柱图：
  - 左图：字节数（`Bytes`）。
  - 右图：包数（`Packets`）。
- 每张图每个节点一行，包含入站和出站两组横向柱；入站使用现有 teal，出站使用现有 amber，图例明确标注。
- 每根柱末端显示格式化后的数值（字节使用现有 `fmtBytes`，包数显示整数）；保留 `<title>` 或等价 tooltip 提供完整数值。
- 节点显示名使用注册表 `NodeRegistration.ID`（按 `index` 映射）；流量页在加载时请求 `/api/v1/nodes` 取得该映射，只使用 `registered === true` 的节点（忽略 `synthetic` 合成节点），取不到注册表、节点未注册或名字为空时回退数值 ID。该映射只用于新增的节点流量图，现有 5 分钟明细表的 `node_label` 保持不变；同一节点在两张图中保持相同顺序。会话节点柱图使用同一规则，由 `/api/v1/session-nodes` 的 `node_label` 返回注册表 ID，未注册或节点名缺失时回退数值 ID。
- 过滤规则：`inBytes + outBytes === 0 && inPackets + outPackets === 0` 的节点不显示。
- 图表按总字节数从高到低排序，相同值按节点 ID 升序；桶内没有节点流量时显示空状态“该 5 分钟桶没有节点流量”，不绘制空坐标轴。
- 两图独立缩放（字节图按最大字节数、包图按最大包数），不共享纵轴数值。
- 在 768px 以下两张图纵向堆叠；1440px 保持并排；图表内部使用响应式宽度，不引入页面级横向滚动。
- 加载与错误状态：仅在 `/api/v1/traffic?hour=...` 请求在途时显示“节点流量”加载中；点击 5 分钟桶是从已加载的 `hourData` 同步重绘，不伪造加载态或闪烁。当前桶没有节点流量时显示空状态；`/api/v1/traffic` 请求失败时清空旧柱图，并在该小节显示本地化加载失败信息，不能让上一桶的柱子残留。它不影响热力图/5 分钟明细各自已有的错误展示。

## 会话页设计

### 位置与筛选

- 在会话页顶部筛选条件之后、5 分钟会话桶表之前增加“节点会话”图表小节。
- 图表跟随顶部日期（`day`）和小时（`hour`）筛选；`hour` 为空表示所选日期全天，`hour=0..23` 表示该小时。
- 顶部“节点”下拉框继续只筛选下方的会话桶表，不传入节点柱图 API；柱图始终展示该时间窗所有产生/处理节点，保证 `embed-201` 这类目标节点也能显示。
- 刷新契约：
  - 页面首次加载：初始化顶部日期/小时/节点筛选，加载会话桶表和节点会话柱图；逐会话明细按自身筛选条件独立加载。
  - 点击顶部“查询”或页头“刷新”：用当前顶部日期/小时重新请求会话桶表和节点会话柱图；不得重置或重新加载逐会话明细自身的搜索、起止时间和结果。
  - 点击逐会话明细自己的“查询”或“刷新”：只刷新逐会话明细表，不改变顶部筛选、会话桶表或节点会话柱图。
  - 节点会话柱图不依赖逐会话明细请求是否成功；会话桶表和柱图各自显示错误，不清空明细，也不让明细错误遮住柱图。
  - 时区切换沿用共享导航的现有行为：`mgrSetTZ` 写入时区 cookie 后整页 `location.reload()`，会话页重新初始化顶部筛选、并按 URL/默认值重新加载会话桶表、节点会话柱图和逐会话明细；本次不修改共享 nav widget，也不要求跨 reload 保留明细筛选或结果。

### 统计口径

- 只使用已经结束的逐会话 telemetry 记录（跳过 `End == 0`），使用会话 `Start`（创建时间）筛选时间窗口。
- 对每条记录：
  - 记录 JSON 解码失败、`End == 0`、`Nodes` 为空、或 `Nodes[0]` / `Nodes[len-1]` 为 0 时整条跳过，不让整个聚合失败。
  - `Nodes[0]` 的创建计数 `created += 1`。
  - `Nodes[len-1]` 的处理计数 `handled += 1`。
  - 若首尾节点相同，两者各加 1。
- 时间范围按请求时区解释：
  - 指定小时：`[day hour:00, day hour+1:00)`。
  - 未指定小时：`[day 00:00, day+1 00:00)`。
- 按节点聚合后只返回 `created > 0 || handled > 0` 的节点；每个节点同时带两种计数。
- 这是“已完成会话”口径：尚未关闭的会话不会进入柱图；页面必须显示说明，避免和上方实时会话桶表的创建/关闭数字产生误解。

### 服务端聚合

在 `internal/sessiontelemetry` 的 `Store` 增加节点会话聚合能力，避免复用 `List(ctx, limit)` 的 200 条上限导致统计被截断：

```go
type NodeSessionCount struct {
    NodeID   uint32
    Created  uint64
    Handled  uint64
}

func (s *Store) AggregateNodes(ctx context.Context, since, until int64) ([]NodeSessionCount, error)
```

- 查询 `session_details` 中 `Start` 落在 `[since, until)` 的 JSON 记录；SQL 过滤必须同时保护 `json_valid(record)`（例如 `json_valid(record) AND CAST(json_extract(record,'$.start') AS INTEGER) >= ?`），并在 Go 侧跳过解码失败或非法记录，避免一条坏 JSON 让整次聚合报错。当前 telemetry 表没有 `Start` 索引，预期日数据量在数千到数万条内可接受整日扫描；实现不修改表结构，若后续数据规模明显增长再单独评估索引或预聚合，不在本次范围内。
- 返回按 `NodeID` 升序的结果；无记录返回空切片。
- 不改变现有表结构、写入逻辑和 `List`/`Find` 契约。
- 新增 mgr API（与现有 API 相同鉴权）：

```http
GET /api/v1/session-nodes?tz=Asia%2FShanghai&day=2026-12-20&hour=12
```

- `tz` 缺省使用页面默认时区；`day` 必填且必须为 `YYYY-MM-DD`，缺失或非法返回 400；`hour` 可省略或为空字符串（视为全天，响应省略 `hour`），非空时必须为 `0..23`，非法值返回 400。
- 响应示例：

```json
{
  "timezone": "Asia/Shanghai",
  "day": "2026-12-20",
  "hour": 12,
  "rows": [
    {"node_id": 200, "node_label": "embed-http-445", "created": 3, "handled": 0},
    {"node_id": 201, "node_label": "embed-endpoint", "created": 0, "handled": 3}
  ]
}
```

- `hour` 省略时响应不包含 `hour` 字段。
- `node_label` 使用注册表 `NodeRegistration.ID`（按 `index` 查找）；注册表不可用、节点未注册或名字为空时回退到数值节点 ID。与流量节点柱图使用同一显示名规则；mgr 的 `/api/v1/session-nodes` handler 在请求时读取同一 KV 节点注册数据解析，失败不影响数值回退。
- telemetry store 未配置时返回 503；页面显示空状态而不是阻断整个会话页。
- 新增路由挂在现有 API 鉴权中间件下，不改变管理写接口的权限要求。

### 图表展示

- 一张横向分组柱图：每个节点一行，包含“产生”（teal）和“处理”（amber）两根柱，柱末显示整数计数。
- 节点顺序按 `created + handled` 从高到低，相同值按 `node_id` 升序。
- 过滤 `created + handled == 0` 的节点。
- 标题为 `节点会话 · <日期/小时>`；下方显示口径说明：“仅统计已完成会话；产生=路径首节点，处理=路径末节点；按会话开始时间归桶。”
- 没有记录时显示“该时间段没有已完成会话”，不绘制空坐标轴；加载失败时显示错误信息，但会话桶表和逐会话明细仍可独立显示。
- 移动端柱图保持可读，节点标签不截断到无法识别；在窄屏改为每节点两行或自适应宽度，避免页面横向溢出。

## i18n 与视觉

- 新增文案必须同时提供中文和英文映射：三列标题、能力/网关标记、节点流量标题与图例、节点会话标题与图例、空状态、完成会话口径说明、加载失败提示。
- 静态 HTML 页面文案通过 `internal/mgr/i18n.go` 的 `localizeHTML` 文案对提供中英文；JS 动态生成的图表标签/空状态/错误文案沿用现有 `window.__MGR_LANG__ === 'en' ? ... : ...` 三元方式（与 `topology.js`/`traffic_ui.go` 一致）。
- 继续使用现有 framed-sheet/浅色表格视觉 token（`--accent`/`--chart-1` 等）和原生 SVG/HTML/CSS，不引入新依赖。
- Go 和 JS 的角色判定分别实现；Go 使用表驱动测试覆盖省略 mode、listen、capability、listen+capability、仅 internalTraffic、mgr、未知节点；JS 关键分支（Access-only embed、双标记节点、隐藏 mgr、为空的三列）使用无头 Chrome 脚本化验收并在截图中检查，不新增 JS 测试运行器；`node --check` 只作为语法检查。
- 图表元素加入稳定的 `id`/class，便于页面测试和无障碍标签（`aria-label` 或标题）。

## 涉及文件（实现计划参考）

- `internal/mgr/topology.go`：可见节点/角色过滤、边过滤、Mermaid 三组、节点响应字段。
- `internal/mgr/assets/topology.js`：三列顺序、隐藏 mgr、角色着色/标记、同层/跨层交互与计数。
- `internal/mgr/topology_ui.go`：角色驱动的 `layerOf`/摘要计数与同层边过滤（不能再按 ID 段 `topologyType` 计算）。
- `internal/mgr/traffic_ui.go`：节点流量小节、当前桶状态、双指标横向柱图、响应式布局和 i18n 文案。
- `internal/mgr/pages.go`：会话页节点会话小节、筛选联动、查询与错误/空状态。
- `internal/mgr/session_nodes.go`（或同包等价文件）与 `internal/mgr/server.go`：新增 `/api/v1/session-nodes` 路由及 handler。
- `internal/sessiontelemetry/store.go`：`NodeSessionCount`、`AggregateNodes`。
- `internal/mgr/i18n.go`：新增中英文文案对。
- 对应 `_test.go`：拓扑/API/会话聚合/页面测试。

## 边界与失败处理

- 没有 `externalTraffic` 或只有 `internalTraffic` 的普通 embed 不出现在拓扑；`internalTraffic` 不改变外网角色分类。
- 节点刚注册但尚无探测边时仍按角色显示在拓扑中（proxy/能力/网关）；若注册记录缺失，无法推断角色则不显示。
- 旧/残留 etcd 中已经没有可见节点的边不会出现在图、明细、计数或 Mermaid 中。
- 流量桶点里的节点 ID 不在节点列表时，流量柱图使用数值 ID 回退，不丢失该流量。
- 会话 telemetry 的 `Nodes` 为空或非法时跳过该记录，不让整个聚合失败。
- 时间边界统一使用半开区间，避免零点/整点重复计数；跨时区请求以请求时区解释日期和小时。
- 本次不修复或改变已有会话链路健康检查、stale EdgeLink 重连等问题；只处理页面统计与拓扑展示。

## 验收

1. 拓扑在桌面端从左到右严格为 `embed-能力` → `proxy` → `embed-外网`；mgr 和普通 embed 不出现；能力/网关标记正确。
2. 同一节点同时有 listen 和 capability 时只出现在 `embed-外网` 列且带双标记；指向隐藏节点的边和计数被移除。
3. Mermaid Markdown 只有三组、无 mgr/普通 embed，并与页面可见节点一致。
4. 流量页点击不同 5 分钟桶时，字节和包数两张节点柱图同步更新；零流量节点隐藏；入站/出站合计与明细表一致。
5. 会话页产生/处理按路径首尾节点统计，仅包含已完成会话，按创建时间和时区归桶；节点下拉筛选不影响柱图；超过 200 条已结束会话仍能完整统计。
6. 空状态、加载失败、英文界面、1440/768/390 宽度均可用且无页面级横向溢出。
7. `go test ./...`、相关 `-race` 测试、`node --check` 和页面截图验证通过；新增测试覆盖拓扑过滤、Mermaid、会话聚合、时间边界和 API 参数校验。
