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
`Store.Delete` 必须把底层 `KV.Delete` 的错误原样返回；`TestStoreDelete` 还要覆盖
不存在的 key（删除幂等、无错误）。`Store.Seconds`/`Int` 对 `Definitions` 中的三个
已知 key 使用 `Parse`；缺失、空值或非法值返回调用方给的默认值。未知 key 保留旧的
`strconv.Atoi` 兼容解析（现有 `TestStoreInt` 的 `max_hops` 用例必须继续通过），
不能因未知 key 改成 schema 默认值而破坏兼容。`WatchSeconds` 只接受 `Lookup` 命中的
key；未知 key 调用 `onInvalid` 后不启动 watch，避免把任意 key 当配置。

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
func WatchSeconds(ctx context.Context, store *Store, key string, fallback time.Duration,
	onChange func(time.Duration), onInvalid func(raw string, err error))
```

`Parse` 只接受十进制整数；`Lookup` 对未知 key 返回 false；`Validate` 返回包含 key 和范围的错误。
`WatchSeconds` 是 proxy、endpoint、embed 共用的配置观察器：

- 启动时先用 `Store.Seconds(ctx,key,fallback)` 应用当前合法值（缺失/非法则 fallback）；
- 订阅后，合法值立即回调；删除事件 `raw == ""` 必须回调 `fallback`（恢复本地默认），
  不得保留最后一个值；非法 raw 调 `onInvalid` 并忽略，不能覆盖当前值；
- `KV.Watch` 的 channel 关闭（etcd watch 结束、MemoryKV context 结束）时不能退出循环，
  必须带约 1 秒、指数退避（上限 30 秒）的 `ctx` 感知延迟重新订阅，直到 `ctx.Done()`；
- 调用方用限频警告（同一 key 的非法值最多每 30 秒 warn 一次），不要让坏配置刷日志。

`config.Store` 增加：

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
	s, ts := testServer(t) // api_test.go 现有 helper
	defer ts.Close()
	s.SetConfig(config.New(matrix.NewMemoryKV(), "/cloudnet"))
	// PUT /api/v1/config/unknown -> 400
	// PUT /api/v1/config/probe_interval_second with "0" -> 400
	// PUT valid "30" -> 200
	// GET -> {"value":"30","source":"cluster"}
	// DELETE -> 200; GET -> source default/unset
	// DELETE /api/v1/config/unknown -> 400
}
func TestDrainDefaultFromConfig(t *testing.T) {
	// 写入 drain_default_second=600，POST drain 空 body 得到 GraceSeconds=600
}
func TestNodesPageUsesDrainDefaultFromConfig(t *testing.T) {
	// 写入 drain_default_second=600，GET /nodes 的表单默认值为 600；
	// 显式提交 30 时仍覆盖默认值。
}
```

页面测试断言 `GET /config` 含三个固定字段、没有 `ckey`/`cval` 任意编辑器；`GET /api/v1/config/unknown` 返回 400。非法配置值读取显示 `source:"invalid"` 但不会被 `drainNode` 采用；配置读取/写入/删除的 store 错误分别返回 4xx/5xx，不能吞掉。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/mgr -run 'TestConfigAPI|TestDrainDefault|TestNodesPageUsesDrainDefaultFromConfig' -count=1`
Expected: FAIL，DELETE 路由和 schema 校验尚不存在。

- [ ] **Step 3: 实现**

- `internal/mgr/server.go` 增加 `DELETE /api/v1/config/{key}`；保留现有 `GET/PUT /api/v1/config/{key}`；配置写入/删除使用 admin 角色。
- `getConfig` 先 `config.Lookup(key)`；未知 key 返回 400。存在值返回 `{"key":key,"value":raw,"source":"cluster"}`；未写入返回 schema 默认值（仅 `drain_default_second` 有 `default`）或 `{"value":"","source":"unset"}`；非法存量值返回 `source:"invalid"` 并带原值，不假装有效。
- `putConfig` 先 `config.Validate(key, raw)`，失败 400；再调用已有 Store.Put。
- 新增 `deleteConfig`：未知 key 返回 400；已知 key 调用 Store.Delete，失败返回 5xx，成功才返回 200（删除缺失 key 也幂等成功）。`server.go` 注册 `DELETE /api/v1/config/{key}`，并把当前 Store 通过现有 `s.config` 注入。
- `drainNode` 的 `grace == 0` 分支读取 `s.config.Int(ctx, types.ConfigDrainDefaultSecond, 300)`（`s.config == nil` 时 300）；显式请求值仍覆盖。保持 30–86400 校验。
- `pages.go` 的 `configUI` 只渲染 `probe_interval_second`、`path_probe_interval_second`、`drain_default_second` 三行，显示说明、当前值/来源、保存和删除按钮；保留 Join Token/吊销证书。移除任意 key/value 表单。
- `nodesUI` 不能继续把 `prompt(...,'300')` 写死：服务端把 `s.config.Int(ctx, types.ConfigDrainDefaultSecond, 300)` 解析结果传入模板，作为下线输入框的 `value`/`prompt` 默认值；JS 仅在用户显式修改时发送 `grace_seconds`，空输入让服务端使用当前默认值。页面测试同时覆盖默认值展示与显式覆盖。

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
- Modify: `internal/registry/store.go`, `internal/registry/etcd.go`, `internal/registry/memory.go`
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

另加：空 Name 回退 `embed-200`；`Name: "a/b"` 返回错误；同名但不同 Index/Type 返回冲突错误；同一 Index/Type 重复 Claim 更新同一记录并接管 lease；旧 registration Close 不会删除新记录。
补充测试：`SelfNodeID==0` 且选了显式 Registry 或自有 etcd backend 时必须返回错误；无 backend 且无 KV 的本地模式、以及仅注入自定义 KV 无 Registry 的模式可跳过注册并保持现有 embed/e2e 用例通过；并发两个同名但 Index/Type 不同的 `Claim` 只能一个成功（`ErrNodeClaimed`）；`got.Inner.Scheme == "quic"` 且 Inner 地址、Region、ExternalIP、InternalIP、Labels、Service、Access 为空；`n.Close()` 后 registry 记录消失；注册失败时已打开的 backend 被关闭。Registry 接口新增 `Claim` 后，更新所有测试 fake/实现（含 Memory/Etcd）并运行 `go test ./internal/registry ./pkg/embed`。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./pkg/embed -run 'TestEmbedRegister' -count=1`
Expected: FAIL，`Config.Name`/`Registry` 和注册逻辑未定义。

- [ ] **Step 3: 实现**

- `embed.Config` 增加 `Name string` 和 `Registry registry.Registry`；`Name` 为空且 `SelfNodeID != 0` 时使用 `embed-<SelfNodeID>`。只有实际存在注册目标（自有 etcd backend 或显式注入 Registry）时，`SelfNodeID==0` 必须返回错误；无 backend/KV 的本地模式、以及仅注入自定义 KV 无 Registry 的模式继续允许无注册运行，以兼容现有 embed 单测、examples/embed 和 e2e reverse 用例。
- 新增 `registration.go`：
  ```go
  var validName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
  func registrationName(cfg Config) (string, error)
  func (n *Node) register(ctx context.Context) error
  ```
- `New` 在 backend 打开后设置 `cfg.Registry = owned.Registry()`（若调用方未提供）。不要用 GetNode 后 Register 做冲突检查：给 `registry.Registry` 增加原子 `Claim(ctx, model.NodeRegistration, ttl) (Registration, error)`，定义 `ErrNodeClaimed`。语义按 spec 2.2：key 不存在则原子创建；已存在且 Index+Type 相同则原子更新同一记录并接管新 lease/TTL（同一节点重启允许）；Index/Type 不同才返回 `ErrNodeClaimed`。Memory 在锁内检查并更新，并让旧句柄 Close/过期不能删除新记录（token/generation）；Etcd 用 `Grant` 后在 `Txn` 上比较现有 value/ModRevision 后 `Put(..., WithLease(newLeaseID))`，冲突/失败即 revoke 新 lease，旧 lease 不再指向该 key。保留现有 `Register` 语义给 proxy/endpoint/mgr。
- embed 调 `Claim(n.runCtx, NodeRegistration{ID: name, Index: SelfNodeID, Type: embed, Inner: model.Inner{Scheme: transport}}, 30*time.Second)`；`transport` 为有效 `ProxyTransport`（空默认 `quic`，只允许 quic/tcp/ws），Inner 的四个地址、Region、ExternalIP、InternalIP、Labels、Service、Access 必须为空。不能传启动超时 ctx，必须传 Node 自身 `runCtx`（`Close` 时取消），保存 `registry.Registration` 句柄。`Memory` 是测试/演示后端，TTL 到期不续期；生产 lease 保活由 etcd 的 Registration 负责，测试不要假设 Memory 自动续租。
- `Node` 持有 `registration registry.Registration`；`Close` 在其他清理之后、关闭 backend 之前调用 `registration.Close()`；注册失败时 `New` 返回错误并关闭已打开的 backend。
- 仅注入 KV 且没有 Registry/自有 etcd backend 时不注册，不报错；无 backend/KV/Registry 的本地模式也不注册；`Name` 为空且无注册场景也不生成节点 ID。显式 `Registry` 或自有 backend 且 `SelfNodeID==0` 时失败。

- [ ] **Step 4: 运行测试**

Run: `go test ./pkg/embed -count=1`
Expected: PASS；不要破坏 `pkg/embed` 现有测试（`go test ./pkg/embed`）。
另运行 `go test -race ./pkg/embed ./internal/registry -count=1` 验证并发 Claim 竞态。

- [ ] **Step 5: 提交**

```bash
git add pkg/embed/embed.go pkg/embed/registration.go pkg/embed/registration_test.go internal/registry/store.go internal/registry/etcd.go internal/registry/memory.go internal/registry/*_test.go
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

页面测试：`/nodes` 含详情入口；详情请求只返回注册字段，不包含 `password`/`private_key`；详情响应和页面都显示“当前注册状态”（`registered: true` 为已注册，`false/synthetic: true` 为仅拓扑发现），合成节点不能伪装成已注册。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/mgr -run 'TestNodeListIncludes|TestNodeDetailPage' -count=1`
Expected: FAIL，`/api/v1/nodes` 不包含合成节点。

- [ ] **Step 3: 实现**

- 不要给 `model.NodeRegistration` 新增响应专用字段；在 `api.go` 定义 `nodeView`，嵌入 `model.NodeRegistration`（JSON 扁平）并加 `Synthetic bool json:"synthetic,omitempty"`、`Registered bool json:"registered"`。在 `topology.go` 复用拓扑节点合成逻辑，生成按 Index 去重列表；`embed` 已注册时使用 registry 记录，不重复追加。
- `listNodes` 保持现有 `{"nodes": [...], "drains": {...}}` 响应形状（不能改成裸数组，否则现有 dashboard JS 会坏），但 `nodes` 元素改为 `nodeView`；`getNode` 找不到 registry 记录时，用同一合成逻辑按 ID 查找并返回最小字段（`Synthetic:true, Registered:false`）；仍找不到才 404。
- `pages.go` 每行增加“详情”按钮；点击用 `GET /api/v1/nodes/{id}` 展示：Index、ID、Type、注册状态、Region、ExternalIP、InternalIP、Inner.Scheme/地址、Service、Access、Labels；空字段跳过。合成节点只显示已有字段，不伪造 IP/Region。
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
	// 另用 Name="tts"、Index=200 的 embed 断言 label 为 "embed-200"，不是 "embed-tts"
}
```

页面资源测试断言表格使用 `from_label`/`to_label` 或等价的 `{type}-{id}` JS 函数，并断言不再拼接 `names[id]`。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/mgr -run 'TestTopologyEdgeLabels' -count=1`
Expected: FAIL，edge 没有 label 字段。

- [ ] **Step 3: 实现**

- `topologyEdge` 增加 `FromLabel string json:"from_label,omitempty"`、`ToLabel string json:"to_label,omitempty"`；`topologySnapshot` 在返回前按节点 `Type`（缺失时 `topologyNodeType(id)`）和数值 `Index` 填 `fmt.Sprintf("%s-%d", type, index)`。不能用 Name/ID；例如 Name=tts 的 embed 仍是 `embed-200`。
- `topologyMermaid` 继续使用数字 ID 节点，不把这些展示标签写进 Markdown 节点 ID。
- 右侧明细表实际在 `internal/mgr/topology_ui.go` 的内联脚本中（当前 `names`、`(e.from||'')+' '+(names[e.from]||'')` 处），不是在 `assets/topology.js`；修改该脚本优先使用 `e.from_label`/`e.to_label`，缺失时退回 `typeFromID(id)-id`。`assets/topology.js` 只管 SVG 图，不额外拼 id+name。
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

func TestSessionStatsBridgeJoinsBothDirections(t *testing.T) {
	// 设置 Traffic=nil、仅启用 SessionStats；双向各写一个块，桥接返回后
	// 立即断言 self/external 计数已包含尾块，且 Close 后不再变化。
}
func TestSessionStatsCaptureAtAcceptTime(t *testing.T) {
	// 在 5 分钟边界前 accept，但 EdgeLink 在边界后才建立：
	// session 必须记在 accept 时的桶，不是写 IngressMeta 时的桶。
}
```

另加 TCP ingress/CONNECT、UDP ingress/CONNECT 分类、首包写失败不计数、流关闭/lease release 后只 Close 一次；通过 `sessionstats.NewCollectorWithClock` 注入时钟读取 key。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/endpoint -run 'TestIngressSession|TestUDP.*Session' -count=1`
Expected: FAIL，控制元数据和统计字段未接入。

- [ ] **Step 3: 实现**

- `ControlRequest` 和 `IngressMeta` 增加 `CreatedAt int64 json:"created_at,omitempty"`；旧客户端缺省为 0。
- 现有时间源：embed 的 `Config.Now`（空则 `time.Now`），endpoint 的 `e.clock.Now()`；实现时用这些现有源（或新增小 helper），不要假设不存在的 `n.now()`/`e.now()` 方法。embed `dialVia` 的 CONNECT 请求在发起 dial 时填 `CreatedAt: n.nowTime().Unix()`；endpoint ingress 在外部 TCP `Accept` 成功时立刻取 `createdAt := e.clock.Now().Unix()` 并把它一路传给 `forwardIngress`，UDP 在首个数据报到达时取时间并传给 `forwardUDP`，都写进 `IngressMeta.CreatedAt`。不能在 EdgeLink 建立后才取时间；缺失/未来超过 300 秒由 `sessionstats.Start` 回退当前时间。
- `endpoint.Config` 增加 `SessionStats *sessionstats.Collector`；App command 创建 `sessionstats.NewCollector(nodeID)`，启动 `go sessionstats.RunFlusher(ctx, stats, be.Config(), types.DefaultPrefix)`，并赋给 `SessionStats`。
- 会话回调不能只在 `Traffic != nil` 时走 `bridgeStats`：把条件改为 `if e.cfg.Traffic == nil && e.cfg.SessionStats == nil { bridge(...) } else { bridgeStats(...) }`，否则仅启用 session 统计的配置会静默丢失数据。`bridgeStats` 的回调内分别判断 `Traffic != nil` 与 `Session != nil`，不能假定两者同时启用，避免只启用其中一种时 nil panic。`bridgeStats` 必须等待反向 goroutine 退出（关闭两侧后 `<-done`），保证最后一块回调先于 `Session.Close()` 完成，不能留下尾块竞态。
- TCP ingress：外部 `Accept` 时间先捕获；edge stream 建立后 `Start(createdAt)`，`defer Close()`；`bridgeStats(conn, edge, ...)` 的 `onOut`（embed→external）调用 `AddSelf(1,n)`，`onIn`（external→embed）调用 `AddExternal(1,n)`。
- TCP CONNECT：`bridgeStats(stream, conn, ...)` 的 `onOut`（写到 stream，目标→embed）调用 `AddExternal(1,n)`，`onIn`（写到 conn，embed→目标）调用 `AddSelf(1,n)`；只有 `Connect`/桥接成功后才 `Start(req.CreatedAt)`，并在两个方向都结束后 `Close()`。
- UDP ingress：`udpFlow` 增加 `session *sessionstats.Session`；首个数据报成功 `WriteFrame(TypeDatagram)` 后才 `Start` 并计入首个 external 包，首包写失败不创建 session。`forwardUDP` 的后续数据报计入 external，`readUDPFlow` 读 embed 的每个数据报计入 self，`readUDPFlow` 的 defer 中 `Close()`（lease release/drain 关闭 stream 时也覆盖）。
- UDP CONNECT：`ControlConnect` 成功（`resp.OK && conn != nil` 且已写控制响应）后，用 `req.CreatedAt` 调用 `SessionStats.Start`；把会话传入改造后的 `serveDatagramStream(stream, conn, session)`，该函数读 stream→conn 成功写 UDP 后 `AddSelf`，读 conn→stream 成功写帧后 `AddExternal`（回调对 nil session 保护）。函数必须等待两个方向都退出后由调用方 `Close()`，不能在 `serveDatagramStream` 返回前留下尾部 goroutine；`e.cfg.SessionStats == nil` 时传 nil。补 `TestUDPConnectSessionStats` 覆盖成功建立、双向计数和关闭。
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
	// GET /api/v1/stat?node=1&day=... -> 每个 bucket 只有一行，含
	// session_created/session_closed/self_packets/self_bytes/external_packets/external_bytes
	// 按 bucket 排序；写入 /stat/300/2/... 后 node=1 不含 2，去重/过滤正确
}
func TestSessionsPageUsesStatAPI(t *testing.T) {
	// GET /sessions 不含旧 /api/v1/sessions 逐会话请求，含 /api/v1/stat
}
func TestStatAPITimezoneAndDayHour(t *testing.T) {
	// 使用 Asia/Shanghai 请求 day=2026-12-14&hour=23，跨 UTC 日的 bucket
	// 必须按请求时区归入 23 点，响应 time 带时区/明确时区字段，不能按 UTC 过滤错。
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/mgr -run 'TestStat|TestSessionsPage' -count=1`
Expected: FAIL，`SetStat`/`stat` handler 不存在。

- [ ] **Step 3: 实现**

- `Server` 增加 `statKV configstore.KV`、`statPrefix string`、`SetStat(kv,prefix)`；`internal/app/mgr/command.go` 调用 `SetStat(be.Config(), types.DefaultPrefix)`。
- 新增 `GET /api/v1/stat`（登录后可读）；解析 `{prefix}/stat/{bucket}/{nodeID}/{type}` 和 JSON，`type` 只能是 session/self/external；支持 `from`/`to`/`day`/`hour`/`node`/`type`。**服务端按 `(bucket,nodeID)` 合并三类记录**，响应 `rows` 每项含 `bucket`、`time`、`node_id`、`session_created`、`session_closed`、`self_packets`、`self_bytes`、`external_packets`、`external_bytes`；同时返回 `timezone`。不要返回三类分离记录让页面自行 pivot；按 UTC 桶计算，按请求时区归入 `day`/`hour`，并为时区边界写测试。`type` 过滤规则：指定时只返回该类型非空的 bucket/node 行，并把其他类型的字段置零/省略（session 行保留 session 字段、self 行保留 self 字段等），非法 type 返回 400；不指定时返回完整合并行。
- `sessionsUI` 改用新页面：日期/小时筛选（沿用流量页时区交互）、节点过滤、5 分钟桶表格；列显示时间、endpoint、session created/closed、self packets/bytes、external packets/bytes。无数据时显示空状态。保留旧 `/api/v1/sessions` 和旧 SQLite API，不删除。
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
- Modify: `internal/proxy/proxy.go`
- Modify: `pkg/embed/embed.go`, `pkg/embed/control.go`
- Test: `internal/endpoint/endpoint_test.go`, `internal/proxy/proxy_test.go`, `pkg/embed/embed_test.go`, `internal/matrix/distribute_test.go`

- [ ] **Step 1: 写失败测试**

```go
func TestEndpointProbeIntervalConfigWatch(t *testing.T) {
	// KV 写入 /cloudnet/config/probe_interval_second=7
	// endpoint.Run / helper watch 后 ProbeInterval()==7s
}
func TestEmbedProbeIntervalConfigWatch(t *testing.T) {
	// 同上，Node 配置 watcher 更新探测间隔
}
func TestProbeIntervalWatchResubscribesAndDeletes(t *testing.T) {
	// 关闭第一次 Watch channel 后仍订阅，更新能再次生效；
	// delete（空串）恢复 fallback。
}
func TestReporterIntervalChangeReacquiresLease(t *testing.T) {
	// 5s -> 60s 后 lease TTL 重授为 180s，旧 lease 被 revoke，
	// 不停留旧的 15s TTL；并发 SetInterval/Run 无 data race。
}
func TestEmbedReconnectKeepsSingleReporter(t *testing.T) {
	// 断链重连不增加 reporter goroutine，探针随 link cancel 退出；
	// Close 后所有 watcher/probe/reporter 退出。
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/endpoint ./pkg/embed -run 'ProbeIntervalConfigWatch' -count=1`
Expected: FAIL，没有 config watcher。

- [ ] **Step 3: 实现**

- 不要只改 `leaseTTL` 字段：现有 Reporter 只在申请时 Grant，KeepAliveOnce 只会把 TTL 重置为**原租约 TTL**，间隔从 5s 升到 60s 会让旧 15s 租约过期；字段还会与 watcher 竞态。给 `matrix.Reporter` 加 `mu sync.Mutex`、`wake chan struct{}`、`grantedTTL time.Duration`；`SetInterval(d)` 只更新由锁保护的 `interval= d`、`leaseTTL=3*d` 并关闭/重建 wake。`Run` 用可唤醒 timer，Wake 后立即执行一次 `publish` 再 reset 到当前间隔。`publish` 发现 `lease != nil && grantedTTL != leaseTTL` 时先 `Revoke` 旧 lease，再用新 TTL `Grant`；Grant→KeepAlive→Put 与 `SetInterval` 并发安全。保留 `NewReporter` 签名，调用方初始 `interval` 传当前探测间隔；测试必须覆盖 5s→60s 增长及 race。
- `endpoint.New` 不能把 `ProbeInterval<=0` 留给 `probe.NewInterval`：New 内归一化为 `5*time.Second`，`Prefix` 为空归一化为 `types.DefaultPrefix`。`Endpoint` 持有 `probeInt *probe.Interval`（或等价的可唤醒间隔）；`runEdges` 的固定 ticker 改成 `select` interval `Duration()` 和 `Wake()`，默认保持 5s，不能用 `Raw()` 构造 timer。`Endpoint` 创建 reporter 时传初始间隔；仅当 `cfg.KV != nil` 时用 `store := config.New(cfg.KV, cfg.Prefix)` 启动 `config.WatchSeconds(ctx, store, types.ConfigProbeIntervalSecond, localDefault, func(d){ probeInt.Set(d); if reporter != nil { reporter.SetInterval(d) } }, warn)`；删除恢复 `localDefault`（5s），非法值忽略并限频警告。当 `Matrix==nil` 时 reporter 为 nil，watcher 仍只更新 probe，不能解引用。
- `pkg/embed`：Node 持有 `probeInt *probe.Interval` 和一个 **Node 级** `reporter *matrix.Reporter`。仅当 `KV != nil && SelfNodeID != 0 && Matrix != nil` 时 New 后启动一个 reporter 到 `runCtx`；无 `Matrix` 时 reporter 为 nil，watcher 仍可更新 probe 间隔但不能解引用。仅当 `cfg.KV != nil` 时用 `store := config.New(cfg.KV, cfg.Prefix)` 启动 `config.WatchSeconds(runCtx, store, types.ConfigProbeIntervalSecond, localDefault, func(d){ probeInt.Set(d); if reporter != nil { reporter.SetInterval(d) } }, warn)`。`ensureLink` 每次成功只启动一个绑定当前 link 的 `probe.NewDynamic(link,...,probeInt)`，用 link 子 ctx（link 替换/关闭时 cancel 并等待 probe 退出），**不要每次重连都 new 一个 reporter**。删除恢复 cfg 初始本地探测间隔、非法值忽略并限频警告；`Close` 取消 runCtx 并等待 reporter/probe/watcher 全退出。reporter 不能只在 HelloAck 后创建，否则断链重连会重复租约和 goroutine。
- proxy 也使用同一 `config.WatchSeconds`：把 `internal/proxy/proxy.go` 现有 `watchSeconds` 的 `strconv.Atoi` 解析改为 `config.Parse`（schema 校验），channel 关闭后重订阅；删除恢复 proxy 初始本地间隔；`Proxy` 持有 reporter 引用，**仅 `probe_interval_second` 的变更**同时调用 `reporter.SetInterval`，并保证 `Run` 内先创建 reporter 再启动 watcher，避免竞态。`path_probe_interval_second` 只更新 path 探测定时器，绝不能改变 reporter/leaseTTL。**reporter 为 nil 时**（现有 `ConfigStore!=nil && KV==nil` 测试场景）只更新 `probe.Interval`，不能解引用 nil；endpoint/embed watcher 同样只在 KV 存在时启动。非法存量和非法更新都要限频警告，且不能生效。
- `matrix.NewReporter` 的调用方保持兼容，新增加 `SetInterval` 方法用于热更新；所有 reporter 调用方（proxy、endpoint、embed）都使用它，不能只更新 `probe.Interval` 而让租约 TTL 留在旧值。

- [ ] **Step 4: 运行测试**

Run: `go test ./internal/endpoint ./pkg/embed ./internal/matrix -count=1`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/matrix/distribute.go internal/endpoint/endpoint.go internal/proxy/proxy.go pkg/embed/embed.go pkg/embed/control.go internal/endpoint/endpoint_test.go internal/proxy/proxy_test.go pkg/embed/embed_test.go internal/matrix/distribute_test.go
git commit -m "feat: hot-reload probe intervals and lease TTLs"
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
git add internal/app/proxy/command.go internal/proxy/proxy.go internal/proxy/proxy_test.go docs/configuration.md docs/mgr-operations.md docs/mgr-topology.md docs/session-metrics.md README.md configs/mgr.yaml
git commit -m "chore: stop proxy session sink and document new telemetry"
```

---

## 最终检查

- [ ] `git diff --check` 无输出。
- [ ] `git status --short` 中没有本次任务之外的意外文件被 stage。
- [ ] 所有新测试、现有测试和 `make verify` 通过；记录实际命令输出。
- [ ] 检查 `/stat` key 只由 endpoint 写，mgr 不从旧 `/sessions` 填充新页面。
- [ ] 确认浏览器三语言/时区仍正常（配置/节点/会话/拓扑页面不破坏已有 auth/i18n 行为）。
