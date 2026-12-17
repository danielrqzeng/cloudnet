# 配置、embed 注册、节点详情与 5 分钟会话统计 Implementation Plan

> **For agentic workers:** REQUIRED: Use superpowers:subagent-driven-development (if subagents available) or superpowers:executing-plans to implement this plan. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 把集群动态配置收敛为三个有 schema 的 key，让 embed 带名称注册并能在节点页查看，统一拓扑链路标签，并让终端 endpoint 按 5 分钟桶汇总 self/external 会话统计供 mgr 展示。

**Architecture:** `internal/config` 增加固定 key schema 和删除能力；mgr 的配置页/API 只允许这三个 key。`pkg/embed` 复用 `registry.Registry` 和 30 秒 lease 注册自身；mgr 合并注册节点与只有拓扑边的合成节点。会话统计使用新的 `internal/sessionstats.Collector`，由 endpoint 在桥接成功/关闭时记录，按创建时间归桶并批量写 `{prefix}/stat/...`；proxy 不再创建 SessionSink，旧 session API 保留兼容。

**Tech Stack:** Go 1.25、`net/http`、原生 HTML/JS、etcd（通过 `configstore.KV`/`registry.Registry` 抽象）、现有 `internal/endpoint` 和 `internal/mgr`。

---

## 文件结构

- Modify `internal/types/global.go`：增加 `ConfigDrainDefaultSecond`。
- Create `internal/config/schema.go`：三个配置的定义、默认值、范围校验、解析函数。
- Modify `internal/config/config.go`：`Delete`、`Seconds`/`Int` 使用 schema 校验。
- Modify `internal/mgr/server.go`：配置 DELETE 路由、`SetStat`、`/api/v1/stat` 路由。
- Modify `internal/mgr/api.go`：配置 key 校验、DELETE、节点列表合成节点、节点详情查询。
- Modify `internal/mgr/drain.go`：默认 grace 来自 `drain_default_second`。
- Modify `internal/mgr/pages.go`：固定配置表单、节点详情、会话统计页面。
- Create `internal/mgr/stat.go`：读取 `/stat/` 并聚合 API。
- Modify `pkg/embed/embed.go`、`pkg/embed/control.go`：Name/Registry/注册、动态探测间隔、CONNECT `created_at`。
- Create `pkg/embed/registration.go`：名称校验、注册与冲突检查。
- Modify `internal/mgr/topology.go`、`internal/mgr/assets/topology.js`、`internal/mgr/topology_ui.go`：链路表 `{type}-{id}`。
- Create `internal/sessionstats/collector.go`：会话增量/桶/批量写。
- Create `internal/sessionstats/collector_test.go`。
- Modify `internal/tunnel/control.go`：`ControlRequest.CreatedAt`、`IngressMeta.CreatedAt`。
- Modify `internal/endpoint/ingress.go`、`edge.go`、`udp_ingress.go`、`datagram.go`：TCP/UDP 统计点。
- Modify `internal/endpoint/endpoint.go`、`internal/app/endpoint/command.go`：collector、flusher、配置热更新。
- Modify `internal/matrix/distribute.go`：探测间隔热更新。
- Modify `internal/app/proxy/command.go`、`internal/proxy/proxy.go`：移除 SessionSink 装配/旧 tracker 上报。
- Create/modify tests alongside each file；更新 `docs/configuration.md`、`docs/mgr-operations.md`、`docs/mgr-topology.md`、`README.md`。

---

## Chunk 1: 配置 schema 与 mgr 配置页

### Task 1: 固定配置 schema 和 Store 删除

**Files:**
- Modify: `internal/types/global.go`
- Create: `internal/config/schema.go`
- Modify: `internal/config/config.go`
- Test: `internal/config/schema_test.go`, `internal/config/config_test.go`

- [ ] **Step 1: 写失败测试**

```go
func TestConfigSchema(t *testing.T) {
	valid := []struct{ key, raw string; want int }{
		{types.ConfigProbeIntervalSecond, "1", 1},
		{types.ConfigProbeIntervalSecond, "3600", 3600},
		{types.ConfigPathProbeIntervalSecond, "15", 15},
		{types.ConfigDrainDefaultSecond, "300", 300},
	}
	for _, tc := range valid {
		if got, err := Parse(tc.key, tc.raw); err != nil || got != tc.want {
			t.Fatalf("%s=%s: got %d, %v", tc.key, tc.raw, got, err)
		}
	}
	invalid := [][2]string{
		{"unknown", "1"},
		{types.ConfigProbeIntervalSecond, "0"},
		{types.ConfigProbeIntervalSecond, "3601"},
		{types.ConfigDrainDefaultSecond, "29"},
		{types.ConfigDrainDefaultSecond, "86401"},
		{types.ConfigDrainDefaultSecond, "1.5"},
	}
	for _, tc := range invalid {
		if _, err := Parse(tc[0], tc[1]); err == nil {
			t.Fatalf("accepted %s=%s", tc[0], tc[1])
		}
	}
}
```

另加 `TestStoreDelete`：写入 key、`Delete` 后 `Get` 返回 `ok=false`；再加 `TestStoreSecondsRejectsInvalidKnownValue`。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/config -run 'TestConfigSchema|TestStoreDelete' -count=1`
Expected: FAIL，`Parse`/`Delete`/`ConfigDrainDefaultSecond` 未定义。

- [ ] **Step 3: 实现**

在 `internal/types/global.go` 增加：

```go
ConfigDrainDefaultSecond = "drain_default_second"
```

在 `internal/config/schema.go` 定义：

```go
type Definition struct {
	Key        string
	Min        int
	Max        int
	Default    int
	HasDefault bool
}

var Definitions = map[string]Definition{
	types.ConfigProbeIntervalSecond:     {Key: types.ConfigProbeIntervalSecond, Min: 1, Max: 3600},
	types.ConfigPathProbeIntervalSecond: {Key: types.ConfigPathProbeIntervalSecond, Min: 1, Max: 3600},
	types.ConfigDrainDefaultSecond:      {Key: types.ConfigDrainDefaultSecond, Min: 30, Max: 86400, Default: 300, HasDefault: true},
}

func Lookup(key string) (Definition, bool)
func Parse(key, raw string) (int, error)
func Validate(key, raw string) error
```

`Parse` 只接受十进制整数；`Lookup` 对未知 key 返回 false；`Validate` 返回包含 key 和范围的错误。`config.Store` 增加：

```go
func (s *Store) Delete(ctx context.Context, key string) error {
	return s.kv.Delete(ctx, s.key(key))
}
```

`Seconds`/`Int` 对 `Definitions` 中的 key 用 `Parse`，非法值继续返回调用方默认值；未知 key 保留旧的整数解析兼容行为。

- [ ] **Step 4: 运行测试**

Run: `go test ./internal/config -count=1`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/types/global.go internal/config/schema.go internal/config/config.go internal/config/schema_test.go internal/config/config_test.go
git commit -m "feat(config): define fixed cluster config schema"
```

### Task 2: mgr 配置 API、删除、默认 drain N 和配置页

**Files:**
- Modify: `internal/mgr/api.go`, `internal/mgr/server.go`, `internal/mgr/drain.go`, `internal/mgr/pages.go`
- Test: `internal/mgr/config_test.go`, `internal/mgr/drain_test.go`, `internal/mgr/page_test.go`

- [ ] **Step 1: 写失败测试**

```go
func TestConfigAPIRejectsUnknownAndInvalid(t *testing.T) {
	s := newTestServer(t) // 复用现有 helper，并 SetConfig(config.New(mem,"/cloudnet"))
	// PUT /api/v1/config/unknown -> 400
	// PUT /api/v1/config/probe_interval_second with "0" -> 400
	// PUT valid "30" -> 200
	// GET -> {"value":"30","source":"cluster"}
	// DELETE -> 200; GET -> source default/unset
}
func TestDrainDefaultFromConfig(t *testing.T) {
	// 写入 drain_default_second=600，POST drain 空 body 得到 GraceSeconds=600
}
```

页面测试断言 `GET /config` 含三个固定字段、没有 `ckey`/`cval` 任意编辑器；`GET /api/v1/config/unknown` 返回 400。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/mgr -run 'TestConfigAPI|TestDrainDefault|TestConfigPage' -count=1`
Expected: FAIL，DELETE 路由和 schema 校验尚不存在。

- [ ] **Step 3: 实现**

- `internal/mgr/server.go` 增加 `DELETE /api/v1/config/{key}`；保留现有 `GET/PUT /api/v1/config/{key}`；配置写入/删除使用 admin 角色。
- `getConfig` 先 `config.Lookup(key)`；未知 key 返回 400。存在值返回 `{"key":key,"value":raw,"source":"cluster"}`；未写入返回 schema 默认值（仅 `drain_default_second` 有 `default`）或 `{"value":"","source":"unset"}`；非法存量值返回 `source:"invalid"` 并带原值，不假装有效。
- `putConfig` 先 `config.Validate(key, raw)`，失败 400；再调用已有 Store.Put。
- 新增 `deleteConfig`，已知 key 调用 Store.Delete，返回 200。
- `drainNode` 的 `grace == 0` 分支读取 `s.config.Int(ctx, types.ConfigDrainDefaultSecond, 300)`（`s.config == nil` 时 300）；显式请求值仍覆盖。保持 30–86400 校验。
- `pages.go` 的 `configUI` 只渲染 `probe_interval_second`、`path_probe_interval_second`、`drain_default_second` 三行，显示说明、当前值/来源、保存和删除按钮；保留 Join Token/吊销证书。移除任意 key/value 表单。

- [ ] **Step 4: 运行测试**

Run: `go test ./internal/mgr -count=1`
Expected: PASS；同时运行 `go test ./internal/config -count=1`。

- [ ] **Step 5: 提交**

```bash
git add internal/mgr/api.go internal/mgr/server.go internal/mgr/drain.go internal/mgr/pages.go internal/mgr/config_test.go internal/mgr/drain_test.go internal/mgr/page_test.go
git commit -m "feat(mgr): validate and manage fixed cluster config"
```

---

## Chunk 2: embed 注册、节点详情和拓扑标签

### Task 3: embed Name 与 lease 注册

**Files:**
- Modify: `pkg/embed/embed.go`
- Create: `pkg/embed/registration.go`
- Test: `pkg/embed/registration_test.go`

- [ ] **Step 1: 写失败测试**

```go
func TestEmbedRegistersByName(t *testing.T) {
	reg := registry.NewMemory()
	n, err := New(Config{
		Name: "tts", SelfNodeID: 200, ProxyIngress: "127.0.0.1:1",
		ProxyTransport: "quic", Registry: reg,
	})
	if err != nil { t.Fatal(err) }
	got, err := reg.GetNode(context.Background(), "tts")
	if err != nil || got.ID != "tts" || got.Index != 200 || got.Type != types.NodeTypeEmbed {
		t.Fatalf("registration: %+v, %v", got, err)
	}
	_ = n.Close()
	if _, err := reg.GetNode(context.Background(), "tts"); !errors.Is(err, registry.ErrNotFound) {
		t.Fatalf("registration not released: %v", err)
	}
}
```

另加：空 Name 回退 `embed-200`；`Name: "a/b"` 返回错误；同名但不同 Index/Type 返回冲突错误；`SelfNodeID==0` 跳过注册。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./pkg/embed -run 'TestEmbedRegister' -count=1`
Expected: FAIL，`Config.Name`/`Registry` 和注册逻辑未定义。

- [ ] **Step 3: 实现**

- `embed.Config` 增加 `Name string` 和 `Registry registry.Registry`；`Name` 为空且 `SelfNodeID != 0` 时使用 `embed-<SelfNodeID>`。
- 新增 `registration.go`：
  ```go
  var validName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
  func registrationName(cfg Config) (string, error)
  func (n *Node) register(ctx context.Context) error
  ```
  `New` 在 backend 打开后设置 `cfg.Registry = owned.Registry()`（若调用方未提供）；用 `registry.GetNode` 检查同名节点的 Index/Type，相同才更新；`registry.Register(ctx, model.NodeRegistration{ID: name, Index: SelfNodeID, Type: types.NodeTypeEmbed, Inner: model.Inner{Scheme: proxyTransport}}, 30*time.Second)`，保存返回的 `registry.Registration` 句柄。`ProxyTransport` 为空用 `quic`，并校验为 quic/tcp/ws。
- `Node` 持有 `registration registry.Registration`；`Close` 在其他清理之后、关闭 backend 之前调用 `registration.Close()`；注册失败时 `New` 返回错误并关闭已打开的 backend。
- 仅注入 KV 没有 Registry 且没有自有 etcd backend 时不注册，不报错；`SelfNodeID==0` 也不注册。

- [ ] **Step 4: 运行测试**

Run: `go test ./pkg/embed -count=1`
Expected: PASS；不要破坏现有 `TestEmbed...`。

- [ ] **Step 5: 提交**

```bash
git add pkg/embed/embed.go pkg/embed/registration.go pkg/embed/registration_test.go
git commit -m "feat(embed): register named node with lease"
```

### Task 4: 节点列表合并合成 embed 和详情面板

**Files:**
- Modify: `internal/mgr/api.go`, `internal/mgr/pages.go`
- Test: `internal/mgr/node_detail_test.go`

- [ ] **Step 1: 写失败测试**

```go
func TestNodeListIncludesEdgeOnlyEmbed(t *testing.T) {
	// registry 只有 proxy-100；topology matrix 有 200->100 边
	// GET /api/v1/nodes -> 包含 synthetic embed-200（不重复 Index 200）
	// GET /api/v1/nodes/embed-200 -> 200 且 type=embed
}
```

页面测试：`/nodes` 含详情入口；详情请求只返回注册字段，不包含 `password`/`private_key`。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/mgr -run 'TestNodeListIncludes|TestNodeDetailPage' -count=1`
Expected: FAIL，`/api/v1/nodes` 不包含合成节点。

- [ ] **Step 3: 实现**

- 在 `api.go` / `topology.go` 复用拓扑节点合成逻辑，生成按 Index 去重的节点列表；返回结构保留原有 `model.NodeRegistration` 字段，并附加 `synthetic: true` 标记（只在合成节点上出现）。`embed` 已注册时优先使用 registry 记录，不重复追加。
- `getNode` 找不到 registry 记录时，用同一合成逻辑按 ID 查找并返回最小字段；仍找不到才 404。
- `pages.go` 每行增加“详情”按钮；点击用 `GET /api/v1/nodes/{id}` 展示：Index、ID、Type、Region、ExternalIP、InternalIP、Inner.Scheme/地址、Service、Access、Labels；空字段跳过。合成节点只显示已有字段，不伪造 IP/Region。
- 不改节点 PUT 写入语义，不在 API 中加密钥字段。

- [ ] **Step 4: 运行测试**

Run: `go test ./internal/mgr -run 'TestNodeList|TestNodeDetail|TestNodes' -count=1`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/mgr/api.go internal/mgr/pages.go internal/mgr/node_detail_test.go
git commit -m "feat(mgr): show node details and embed discovery"
```

### Task 5: 拓扑链路明细使用 `{type}-{id}`

**Files:**
- Modify: `internal/mgr/topology.go`, `internal/mgr/topology_ui.go`, `internal/mgr/assets/topology.js`
- Test: `internal/mgr/topology_test.go`

- [ ] **Step 1: 写失败测试**

```go
func TestTopologyEdgeLabels(t *testing.T) {
	// 节点 endpoint-1 / proxy-100，边 1->100
	// GET /api/v1/topology 的 edge 带 from_label="endpoint-1"、to_label="proxy-100"
}
```

页面资源测试断言表格使用 `from_label`/`to_label` 或等价的 `{type}-{id}` JS 函数，并断言不再拼接 `names[id]`。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/mgr -run 'TestTopologyEdgeLabels' -count=1`
Expected: FAIL，edge 没有 label 字段。

- [ ] **Step 3: 实现**

- `topologyEdge` 增加 `FromLabel string json:"from_label,omitempty"`、`ToLabel string json:"to_label,omitempty"`；`topologySnapshot` 在返回前按节点 `Type`（缺失时 `topologyNodeType(id)`）填 `type-id`。
- `topologyMermaid` 继续使用数字 ID 节点，不把这些展示标签写进 Markdown 节点 ID。
- `topology.js` 右侧明细表优先用 `e.from_label`/`e.to_label`，缺失时退回 `typeFromID(id)-id`；不再显示 `id name` 两列/拼接。
- 保持图只显示数字节点 ID、分组和流量规则不变。

- [ ] **Step 4: 运行测试**

Run: `go test ./internal/mgr -run 'TestTopology' -count=1`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/mgr/topology.go internal/mgr/topology_ui.go internal/mgr/assets/topology.js internal/mgr/topology_test.go
git commit -m "feat(mgr): label topology links as type-id"
```

---

## Chunk 3: endpoint 会话统计

### Task 6: `internal/sessionstats` 收集器

**Files:**
- Create: `internal/sessionstats/collector.go`
- Create: `internal/sessionstats/collector_test.go`

- [ ] **Step 1: 写失败测试**

```go
func TestCollectorGroupsByCreationBucket(t *testing.T) {
	now := time.Unix(600, 0).UTC()
	c := NewCollectorWithClock(1, func() time.Time { return now })
	s := c.Start(300)
	s.AddSelf(2, 100)
	s.AddExternal(1, 40)
	s.Close()
	// Flush(now=time.Unix(600)) -> key /cloudnet/stat/300/1/session = {"created":1,"closed":1}
	// /cloudnet/stat/300/1/self = {"packets":2,"bytes":100}
	// /cloudnet/stat/300/1/external = {"packets":1,"bytes":40}
}
```

另加：now/bucket 边界、缺失/未来 `created_at` 回退、空桶不写、写入失败保留增量、已有 key 累加、晚到 close 回写旧桶、Close 幂等。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/sessionstats -count=1`
Expected: FAIL，包不存在。

- [ ] **Step 3: 实现**

```go
type Collector struct {
	nodeID uint32
	now    func() time.Time
	mu     sync.Mutex
	// pending 以 bucket 为键保存三类的未写增量；
	// 独立于 active，晚到 close 可以再次标记旧 bucket。
}

func NewCollector(nodeID uint32) *Collector
func NewCollectorWithClock(nodeID uint32, now func() time.Time) *Collector
func (c *Collector) Start(createdAt int64) *Session
func (s *Session) AddSelf(packets, bytes uint64)
func (s *Session) AddExternal(packets, bytes uint64)
func (s *Session) Close()
func (c *Collector) Flush(ctx context.Context, kv configstore.KV, prefix string, now time.Time) error
func RunFlusher(ctx context.Context, c *Collector, kv configstore.KV, prefix string)
```

- `Start` 按 `createdAt` 归一化（<=0 或超过 now+300 使用 now），`bucket=createdAt/300*300`；立即增加 `session.created`；`Close` 只执行一次并增加 `session.closed`，始终写会话创建桶。
- `AddSelf/AddExternal` 在会话未关闭时把 `packets/bytes` 累加到创建桶；每个桥接成功数据块/数据报调用一次（调用方传 `(1,n)`）。
- `Flush` 只处理 `bucket < floor(now/300)*300` 的脏桶；每个 key 先读已有 JSON 再累加，Put 成功后才扣除对应快照；任一 Put 失败返回错误并保留该 key 及后续增量。key 为 `{prefix}/stat/{bucket}/{nodeID}/{type}`，值字段严格为 `created/closed` 或 `packets/bytes`。
- `RunFlusher` 等到下一个 UTC 5 分钟边界调用 `Flush`，退出时再尽力刷新已结束的脏桶。

- [ ] **Step 4: 运行测试**

Run: `go test ./internal/sessionstats -count=1 && go test -race ./internal/sessionstats -count=1`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/sessionstats
git commit -m "feat(sessionstats): aggregate endpoint sessions by creation bucket"
```

### Task 7: 控制消息和 endpoint 统计接入

**Files:**
- Modify: `internal/tunnel/control.go`
- Modify: `pkg/embed/control.go`
- Modify: `internal/endpoint/endpoint.go`, `internal/endpoint/ingress.go`, `internal/endpoint/edge.go`, `internal/endpoint/udp_ingress.go`, `internal/endpoint/datagram.go`
- Modify: `internal/app/endpoint/command.go`
- Test: `internal/endpoint/session_stats_test.go`, `internal/tunnel/control_test.go`

- [ ] **Step 1: 写失败测试**

```go
func TestIngressSessionCountsSelfAndExternal(t *testing.T) {
	// endpoint ingress: embed 返回 n 字节 -> self bytes/packets
	// external -> embed n 字节 -> external bytes/packets
	// 确认 session created=1, closed=1，创建桶是入站时刻的桶
}
func TestControlCreatedAtCompatibility(t *testing.T) {
	// 旧 JSON 无 created_at 可解码；新的 CONNECT/IngressMeta 带 created_at
}
```

另加 TCP CONNECT、UDP ingress、UDP CONNECT 分类和失败不计数测试；通过 `sessionstats.NewCollectorWithClock` 注入时钟读取 key。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/endpoint -run 'TestIngressSession|TestUDP.*Session' -count=1`
Expected: FAIL，控制元数据和统计字段未接入。

- [ ] **Step 3: 实现**

- `ControlRequest` 和 `IngressMeta` 增加 `CreatedAt int64 json:"created_at,omitempty"`；旧客户端缺省为 0。
- embed `dialVia` 的 CONNECT 请求填 `CreatedAt: n.now().Unix()`；endpoint ingress 在建立 edge stream 时用端点时钟生成 `CreatedAt` 并放入 `IngressMeta`；缺失/未来超过 300 秒由 `sessionstats.Start` 回退当前时间。
- `endpoint.Config` 增加 `SessionStats *sessionstats.Collector`；App command 创建 `sessionstats.NewCollector(nodeID)`，启动 `go sessionstats.RunFlusher(ctx, stats, be.Config(), types.DefaultPrefix)`，并赋给 `SessionStats`。
- TCP ingress：edge stream 建立后启动 session，`defer Close()`；`bridgeStats(conn, edge, ...)` 的 `onOut`（embed→external）调用 `AddSelf(1,n)`，`onIn`（external→embed）调用 `AddExternal(1,n)`。
- TCP CONNECT：`bridgeStats(stream, conn, ...)` 的 `onOut`（external→embed）调用 `AddExternal(1,n)`，`onIn`（embed→external）调用 `AddSelf(1,n)`；只有 `Connect`/桥接成功后才 `Start`。
- UDP：`udpFlow` 建立首个包后启动 session，TCP 同理由；外部→edge 每个数据报 `AddExternal(1,len)`，edge→外部 `AddSelf(1,len)`；流关闭/lease release/drain 调用 `Close`。`serveDatagramStream` 的低层收发处使用同一分类规则。
- 会话归创建桶，不按关闭时间滚桶；失败/未建立数据通道的尝试不创建 session。
- 保留现有 `Traffic` (5 分钟本地入站/出站) 统计，不合并两套数据。

- [ ] **Step 4: 运行测试**

Run: `go test ./internal/endpoint ./internal/tunnel ./pkg/embed -count=1`
Expected: PASS（现有测试按需更新，不得跳过新场景）。

- [ ] **Step 5: 提交**

```bash
git add internal/tunnel/control.go internal/endpoint pkg/embed/control.go internal/app/endpoint/command.go
git commit -m "feat(endpoint): record self and external session telemetry"
```

### Task 8: mgr `/api/v1/stat` 和 `/sessions` 页面

**Files:**
- Create: `internal/mgr/stat.go`
- Modify: `internal/mgr/server.go`, `internal/mgr/pages.go`, `internal/app/mgr/command.go`
- Test: `internal/mgr/stat_test.go`

- [ ] **Step 1: 写失败测试**

```go
func TestStatAPIReadsBucketsAndFilters(t *testing.T) {
	// KV 写入 /stat/300/1/session、self、external 和 /stat/600/1/...
	// GET /api/v1/stat?node=1&type=self&day=... -> 只返回对应记录，按 bucket 排序
}
func TestSessionsPageUsesStatAPI(t *testing.T) {
	// GET /sessions 不含旧 /api/v1/sessions 逐会话请求，含 /api/v1/stat
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/mgr -run 'TestStat|TestSessionsPage' -count=1`
Expected: FAIL，`SetStat`/`stat` handler 不存在。

- [ ] **Step 3: 实现**

- `Server` 增加 `statKV configstore.KV`、`statPrefix string`、`SetStat(kv,prefix)`；`internal/app/mgr/command.go` 调用 `SetStat(be.Config(), types.DefaultPrefix)`。
- 新增 `GET /api/v1/stat`（登录后可读）；解析 `{prefix}/stat/{bucket}/{nodeID}/{type}` 和 JSON，`type` 只能是 session/self/external；支持 `from`/`to`/`day`/`hour`/`node`/`type`。按 UTC 桶聚合，按请求时区展示时间；响应包含 `timezone` 和 `buckets`，每项含 `bucket`、`time`、`node_id`、`type`、`created`/`closed` 或 `packets`/`bytes`。
- `sessionsUI` 改用新页面：日期/小时筛选（沿用流量页时区交互）、节点和类型过滤、5 分钟桶表格；列显示时间、endpoint、session created/closed、self packets/bytes、external packets/bytes。无数据时显示空状态。保留旧 `/api/v1/sessions` 和旧 SQLite API，不删除。
- 页面中的 endpoint 显示用 `endpoint-<id>`；节点过滤可从 `/api/v1/nodes` 获取。

- [ ] **Step 4: 运行测试**

Run: `go test ./internal/mgr -count=1`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/mgr/stat.go internal/mgr/server.go internal/mgr/pages.go internal/app/mgr/command.go internal/mgr/stat_test.go
git commit -m "feat(mgr): show endpoint session buckets"
```

---

## Chunk 4: 探测间隔热更新、旧会话停写与验收

### Task 9: endpoint/embed 观察 `probe_interval_second`

**Files:**
- Modify: `internal/matrix/distribute.go`
- Modify: `internal/endpoint/endpoint.go`
- Modify: `pkg/embed/embed.go`, `pkg/embed/control.go`
- Test: `internal/endpoint/endpoint_test.go`, `pkg/embed/embed_test.go`, `internal/matrix/distribute_test.go`

- [ ] **Step 1: 写失败测试**

```go
func TestEndpointProbeIntervalConfigWatch(t *testing.T) {
	// KV 写入 /cloudnet/config/probe_interval_second=7
	// endpoint.Run / helper watch 后 ProbeInterval()==7s
}
func TestEmbedProbeIntervalConfigWatch(t *testing.T) {
	// 同上，Node 配置 watcher 更新探测间隔
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/endpoint ./pkg/embed -run 'ProbeIntervalConfigWatch' -count=1`
Expected: FAIL，没有 config watcher。

- [ ] **Step 3: 实现**

- `matrix.Reporter` 增加 `SetInterval(time.Duration)` 和可唤醒计时器；更新后 `leaseTTL=3*interval`，下次租约申请使用新值。保留 `NewReporter` 签名兼容。
- `endpoint.Config` 使用现有 `KV` 创建 `config.Store`（`config.New(cfg.KV, cfg.Prefix)`），`Endpoint` 持有 `probeInt *probe.Interval`；`runEdges` 改为基于 `probeInt.Wake()` 的定时器循环；`watchConfig` 监听 `probe_interval_second`，合法值调用 `probeInt.Set` 并更新 reporter。
- `pkg/embed` 用 `cfg.KV`（自有 etcd 后端打开后）创建 config store；`Node` 持有 `probeInt` 和 reporter；HelloAck 后使用 `probe.NewDynamic` 和 `matrix.NewReporter`；watcher 更新两者。非法存量值忽略并限频警告。
- `matrix.NewReporter` 的调用方保持兼容，新增加 `SetInterval` 方法用于热更新。

- [ ] **Step 4: 运行测试**

Run: `go test ./internal/endpoint ./pkg/embed ./internal/matrix -count=1`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/matrix/distribute.go internal/endpoint/endpoint.go pkg/embed/embed.go pkg/embed/control.go internal/endpoint/endpoint_test.go pkg/embed/embed_test.go internal/matrix/distribute_test.go
git commit -m "feat: hot-reload probe interval for endpoint and embed"
```

### Task 10: 停掉 proxy 会话摘要写入，更新文档并做全量验收

**Files:**
- Modify: `internal/app/proxy/command.go`, `internal/proxy/proxy.go`
- Modify: `docs/configuration.md`, `docs/mgr-operations.md`, `docs/mgr-topology.md`, `README.md`, `configs/mgr.yaml`（如已有对应注释）
- Test: `internal/proxy/proxy_test.go`, `docs` checks, browser/e2e

- [ ] **Step 1: 写失败测试/回归断言**

在 proxy 测试中断言默认 command/config 不注入 `SessionSink`，应用会话不会写 `/stat`；新增测试确保设置 `SessionSink` 为 nil 时 `handleClientOpen` 不创建 tracker（可用现有 bridge 测试 hooks）。

- [ ] **Step 2: 实现**

- `internal/app/proxy/command.go` 删除 `session.NewHTTPSink` 创建和 `cfg.SessionSink = sink`。
- `internal/proxy/proxy.go` 的 `handleClientOpen` 删除 `session.Tracker` 创建与 `AddOut/AddIn` 调用；保留旧 `recordSession`/`/api/v1/sessions`/SQLite 作为兼容诊断路径，不把旧摘要写进 `/stat`。若现有测试依赖默认 sink，更新为测试显式注入或移动到旧兼容测试。
- 文档写明：本地 YAML 负责节点独有配置；etcd 三个 key 是集群动态配置；embed Name 注册字段；拓扑 label；endpoint 5 分钟 `/stat` schema、self/external 分类和旧会话兼容边界。

- [ ] **Step 3: 运行全量验证**

```bash
go test ./...
go test -race ./internal/config ./internal/mgr ./internal/endpoint ./internal/sessionstats ./pkg/embed
go test ./test/e2e -count=1
make verify
```

Expected: 全部 PASS。若 `make verify` 受当前运行中的本地栈端口影响，先停止测试栈再重跑，不把环境占用当作代码失败。

- [ ] **Step 4: 浏览器验收**

启动 mgr + 3 proxy + 3 endpoint + embed（含 `Name` 与现有测试配置），登录后确认：

- `/config` 只有三个配置字段，保存合法值/删除后来源变化；非法值显示错误；
- `/nodes` 出现 `tts`/`embed-200` 及详情，且不显示敏感 YAML；
- `/topology` 右侧明细 From/To 为 `endpoint-1`、`proxy-100`、`embed-200`，图节点仍只有数字；
- 产生 TCP 445/UDP 会话后 `/sessions` 读 `/api/v1/stat`，出现创建桶的 created/closed 和 self/external 字节/包数，旧逐会话列表不再被页面读取。

- [ ] **Step 5: 提交**

```bash
git add internal/app/proxy/command.go internal/proxy/proxy.go docs/configuration.md docs/mgr-operations.md docs/mgr-topology.md README.md configs/mgr.yaml
git commit -m "chore: stop proxy session sink and document new telemetry"
```

---

## 最终检查

- [ ] `git diff --check` 无输出。
- [ ] `git status --short` 中没有本次任务之外的意外文件被 stage。
- [ ] 所有新测试、现有测试和 `make verify` 通过；记录实际命令输出。
- [ ] 检查 `/stat` key 只由 endpoint 写，mgr 不从旧 `/sessions` 填充新页面。
- [ ] 确认浏览器三语言/时区仍正常（配置/节点/会话/拓扑页面不破坏已有 auth/i18n 行为）。
