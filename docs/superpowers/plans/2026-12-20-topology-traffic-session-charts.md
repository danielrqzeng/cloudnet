# 拓扑三列、节点流量与会话柱图 Implementation Plan

> **For agentic workers:** REQUIRED: Use superpowers:subagent-driven-development (if subagents available) or superpowers:executing-plans to implement this plan. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让 mgr 拓扑按 `embed-能力 → proxy → embed-外网` 展示角色列，并在流量页、会话页分别增加跟随 5 分钟桶的节点流量柱图和跟随日期/小时筛选的节点会话柱图，同时移除 mgr/普通 embed 的拓扑展示。

**Architecture:** 后端在拓扑快照层统一过滤节点和边，并生成三角色 Mermaid；会话页新增基于已完成 telemetry 的 `Store.AggregateNodes` 和 `/api/v1/session-nodes`。前端不引入框架：拓扑在 `topology.js` 内按 `service[].effective mode` 重新计算角色并固定三列；流量和会话页复用现有 HTML/CSS 渲染横向柱图，流量柱图只从已加载的当前小时数据同步重绘。

**Tech Stack:** Go（net/http、SQLite via modernc.org/sqlite）、原生 JavaScript/HTML/CSS、现有无头 Chrome 浏览器验证；不新增依赖。

**设计文档：** `/Users/cengriqiang/project/cloudnet/docs/superpowers/specs/2026-12-20-topology-traffic-session-charts-design.md`

## Execution precondition（2026-12-20）

当前工作区包含前序任务的大量未提交改动（约 200 项），Task 1–2 的聚合/API 实现已存在于当前工作树，测试已通过。为避免把无关改动混入本计划提交：

1. 执行前先运行 `git status --short` 记录当前树；不要删除/覆盖已有未提交改动。
2. 把当前工作树视为显式 baseline：Task 1–2 不再要求 red→green，改为运行现有测试作为 verify-only；若从干净 HEAD 重做，先建独立 worktree 和新分支。
3. 每个任务的提交前用 `git add -p <files>` 只暂存本任务 hunk（新文件先检查是否有前序内容），并执行 `git diff --cached --stat` 与 `git diff --cached` 复核；如果无法隔离 hunk，跳过该任务的 commit，保留工作树改动并在最终报告中说明。
4. 任何提交后运行 `git show --stat --oneline HEAD` 复核提交范围。

---

## 文件结构

- `internal/sessiontelemetry/store.go`：新增 `NodeSessionCount` 和 `AggregateNodes`，只读聚合已完成会话。
- `internal/sessiontelemetry/aggregate_test.go`：聚合、半开区间、坏记录/缺失 endpoint 的测试（当前工作树已存在）。
- `internal/mgr/session_nodes.go`：新增 `GET /api/v1/session-nodes` handler、时区/日期/小时解析和注册表名称解析。
- `internal/mgr/session_nodes_test.go`：API 参数、label 回退、503、已完成会话统计测试。
- `internal/mgr/server.go`：挂新路由。
- `internal/mgr/topology.go`：角色判定、可见节点/边过滤、Mermaid 三组能力/proxy/网关组。
- `internal/mgr/topology_test.go`：角色表、隐藏节点/边、Mermaid 三组、双角色 class 测试。
- `internal/mgr/assets/topology.js`：按 service effective mode 计算角色、三列固定布局、双标记、角色同层判断、`window.topologyRole`。
- `internal/mgr/topology_ui.go`：使用角色过滤可见节点/边、计数；加载新 JS 版本。
- `internal/mgr/ui.go`：共享柱图 CSS（纵向堆叠断点）。
- `internal/mgr/traffic_ui.go`：节点流量小节、节点名注册表映射、字节/包数双柱图、当前 slot 保持。
- `internal/mgr/pages.go`：会话页节点会话小节、刷新契约、独立错误/空状态。
- `internal/mgr/i18n.go`：新增静态中文/英文文案对。
- `internal/mgr/traffic_test.go`、`internal/mgr/topology_test.go`、新增/现有会话页测试：页面元素与刷新契约断言。
- `docs/superpowers/specs/2026-12-20-topology-traffic-session-charts-design.md`：已定稿 spec；实现偏离时先更新文档和评审。

---

## Chunk 1: 后端聚合、API 与拓扑角色

### Task 1: Telemetry 节点会话聚合（当前 baseline 已实现，verify-only）

**Files:**
- Modify: `internal/sessiontelemetry/store.go`
- Test: `internal/sessiontelemetry/aggregate_test.go`（当前工作树已存在；verify-only，不新增重复测试）

- [ ] **Step 1: 检查现有聚合测试（verify-only，不新增重复测试）**

当前工作树已有 `internal/sessiontelemetry/aggregate_test.go`，其中包含 `TestStoreAggregateNodesCompletedOnly` 和 >200 条会话的用例；**不要新建 `store_test.go` 或重复添加同名测试**。检查现有测试覆盖：

```go
func TestStoreAggregateNodesCompletedOnly(t *testing.T) {
	ctx := context.Background()
	st, err := OpenStore(filepath.Join(t.TempDir(), "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	recs := []Record{
		{SessionID: 1, NodeID: 200, Start: 100, End: 110, Nodes: []uint32{200, 300, 201}},
		{SessionID: 2, NodeID: 200, Start: 105, End: 115, Nodes: []uint32{200, 300, 201}},
		{SessionID: 3, NodeID: 201, Start: 120, End: 130, Nodes: []uint32{201}},
		{SessionID: 4, NodeID: 200, Start: 100, End: 0, Nodes: []uint32{200, 300, 201}},   // 未完成
		{SessionID: 5, NodeID: 200, Start: 100, End: 110, Nodes: nil},                      // 无路径
		{SessionID: 6, NodeID: 200, Start: 100, End: 110, Nodes: []uint32{0, 201}},        // 首节点非法
		{SessionID: 7, NodeID: 200, Start: 100, End: 110, Nodes: []uint32{200, 0}},        // 尾节点非法
		{SessionID: 8, NodeID: 200, Start: 200, End: 210, Nodes: []uint32{200, 300, 201}}, // 窗口外
	}
	for _, rec := range recs {
		if err := st.Put(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.db.ExecContext(ctx, `INSERT INTO session_details(node_id,session_id,record,updated_at) VALUES(200,99,'not-json',0)`); err != nil {
		t.Fatal(err)
	}

	got, err := st.AggregateNodes(ctx, 100, 120)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (NodeSessionCount{NodeID: 200, Created: 2}) || got[1] != (NodeSessionCount{NodeID: 201, Handled: 2}) {
		t.Fatalf("aggregate = %+v", got)
	}
	all, err := st.AggregateNodes(ctx, 100, 140)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[1] != (NodeSessionCount{NodeID: 201, Created: 1, Handled: 3}) {
		t.Fatalf("whole window = %+v", all)
	}
	if empty, err := st.AggregateNodes(ctx, 500, 600); err != nil || len(empty) != 0 {
		t.Fatalf("empty = %+v err=%v", empty, err)
	}
	// More than the legacy session List(200) limit must still be counted.
	for i := 0; i < 205; i++ {
		if err := st.Put(ctx, Record{
			SessionID: 1000 + uint64(i), NodeID: 201, Start: 1000, End: 1100,
			Nodes: []uint32{201},
		}); err != nil {
			t.Fatal(err)
		}
	}
	bulk, err := st.AggregateNodes(ctx, 1000, 1100)
	if err != nil {
		t.Fatal(err)
	}
	if len(bulk) != 1 || bulk[0] != (NodeSessionCount{NodeID: 201, Created: 205, Handled: 205}) {
		t.Fatalf("bulk = %+v, want 205 created/handled without List limit", bulk)
	}
}
```

- [ ] **Step 2: 运行现有测试（verify-only）**

Run: `go test ./internal/sessiontelemetry -run TestStoreAggregateNodesCompletedOnly -count=1`
Expected: 当前 baseline 已实现，PASS（已验证：ok）。

- [ ] **Step 3: 确认现有实现（verify-only）**

在 `internal/sessiontelemetry/store.go` 的 `Record` 定义后加入：

```go
// NodeSessionCount is the completed-session count for one node. Created is
// the number of session paths that start at the node; Handled is the number
// that end at the node.
type NodeSessionCount struct {
	NodeID  uint32 `json:"node_id"`
	Created uint64 `json:"created"`
	Handled uint64 `json:"handled"`
}
```

在 `List` 后加入（复用 `s.db`、`json.Unmarshal` 和 `sort`）：

```go
// AggregateNodes returns completed session counts for sessions whose Start
// falls in [since, until). Invalid records are skipped so one corrupt row
// cannot break the whole chart.
func (s *Store) AggregateNodes(ctx context.Context, since, until int64) ([]NodeSessionCount, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("nil session telemetry store")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT record FROM session_details
		WHERE json_valid(record)
		  AND CAST(COALESCE(json_extract(record, '$.start'), 0) AS INTEGER) >= ?
		  AND CAST(COALESCE(json_extract(record, '$.start'), 0) AS INTEGER) < ?`,
		since, until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byNode := map[uint32]*NodeSessionCount{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var rec Record
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			continue
		}
		if rec.End == 0 || len(rec.Nodes) == 0 {
			continue
		}
		first, last := rec.Nodes[0], rec.Nodes[len(rec.Nodes)-1]
		if first == 0 || last == 0 {
			continue
		}
		firstEntry := byNode[first]
		if firstEntry == nil {
			firstEntry = &NodeSessionCount{NodeID: first}
			byNode[first] = firstEntry
		}
		firstEntry.Created++
		lastEntry := byNode[last]
		if lastEntry == nil {
			lastEntry = &NodeSessionCount{NodeID: last}
			byNode[last] = lastEntry
		}
		lastEntry.Handled++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]NodeSessionCount, 0, len(byNode))
	for _, c := range byNode {
		if c.Created > 0 || c.Handled > 0 {
			out = append(out, *c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out, nil
}
```

需要把 `sort` 加入 `store.go` 的 import 列表。

- [ ] **Step 4: 运行测试确认通过**

Run: `go test ./internal/sessiontelemetry -run TestStoreAggregateNodesCompletedOnly -count=1`
Expected: PASS。

- [ ] **Step 5: 运行包测试并提交**

Run: `gofmt -w internal/sessiontelemetry/store.go internal/sessiontelemetry/aggregate_test.go && go test ./internal/sessiontelemetry -count=1`
Expected: PASS。

```bash
git add -p internal/sessiontelemetry/store.go internal/sessiontelemetry/aggregate_test.go
git diff --cached --stat
git commit -m "feat(sessiontelemetry): aggregate completed sessions by node"
```

### Task 2: `/api/v1/session-nodes` API（当前 baseline 已实现，verify-only）

**Files:**
- Verify existing: `internal/mgr/session_nodes.go`（当前工作树已存在）
- Verify existing: `internal/mgr/session_nodes_test.go`（当前工作树已存在）
- Verify existing: `internal/mgr/server.go`（当前工作树已存在）

- [ ] **Step 1: 确认现有 API 测试（verify-only，不新增重复测试）**

当前工作树已有 `internal/mgr/session_nodes_test.go`，其中包含 `TestSessionNodesAPI` 和 `TestSessionNodesWithoutStore`；检查并运行现有测试，不要重复创建：

```go
package mgr

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
)

func TestSessionNodesAPI(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	st, err := sessiontelemetry.OpenStore(filepath.Join(t.TempDir(), "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s.SetTelemetry(st)

	ctx := context.Background()
	for _, n := range []model.NodeRegistration{
		{ID: "embed-http-445", Index: 200, Type: "embed"},
		{ID: "embed-endpoint", Index: 201, Type: "embed"},
	} {
		if err := s.store.PutNode(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC).Unix()
	for _, rec := range []sessiontelemetry.Record{
		{SessionID: 1, NodeID: 200, Protocol: "tcp", Start: base + 10, End: base + 20, Nodes: []uint32{200, 300, 201}},
		{SessionID: 2, NodeID: 200, Protocol: "tcp", Start: base + 30, End: 0, Nodes: []uint32{200, 300, 201}},
		{SessionID: 3, NodeID: 202, Protocol: "tcp", Start: base + 40, End: base + 50, Nodes: []uint32{202}},
	} {
		if err := st.Put(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}

	resp, err := http.Get(ts.URL + "/api/v1/session-nodes?day=2026-12-20&hour=12&tz=UTC")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var out struct {
		Timezone string `json:"timezone"`
		Day      string `json:"day"`
		Hour     *int   `json:"hour"`
		Rows     []struct {
			NodeID    uint32 `json:"node_id"`
			NodeLabel string `json:"node_label"`
			Created   uint64 `json:"created"`
			Handled   uint64 `json:"handled"`
		} `json:"rows"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Hour == nil || *out.Hour != 12 || len(out.Rows) != 3 {
		t.Fatalf("out = %+v", out)
	}
	if out.Rows[0].NodeID != 200 || out.Rows[0].NodeLabel != "embed-http-445" || out.Rows[0].Created != 1 {
		t.Fatalf("row0 = %+v", out.Rows[0])
	}
	if out.Rows[1].NodeID != 201 || out.Rows[1].NodeLabel != "embed-endpoint" || out.Rows[1].Handled != 1 {
		t.Fatalf("row1 = %+v", out.Rows[1])
	}
	if out.Rows[2].NodeID != 202 || out.Rows[2].NodeLabel != "202" || out.Rows[2].Created != 1 || out.Rows[2].Handled != 1 {
		t.Fatalf("unregistered fallback row = %+v", out.Rows[2])
	}

	for _, query := range []string{"", "?day=2026-12-20&hour=24", "?day=bad"} {
		r, err := http.Get(ts.URL + "/api/v1/session-nodes" + query)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("query %q status = %d, want 400", query, r.StatusCode)
		}
	}
	allDay, err := http.Get(ts.URL + "/api/v1/session-nodes?day=2026-12-20&hour=&tz=UTC")
	if err != nil {
		t.Fatal(err)
	}
	defer allDay.Body.Close()
	var dayOut struct {
		Hour *int `json:"hour"`
	}
	_ = json.NewDecoder(allDay.Body).Decode(&dayOut)
	if dayOut.Hour != nil {
		t.Fatalf("hour should be omitted for all-day: %+v", dayOut)
	}
}

func TestSessionNodesWithoutStore(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/api/v1/session-nodes?day=2026-12-20")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}
```

- [ ] **Step 2: 运行现有测试（verify-only）**

Run: `go test ./internal/mgr -run TestSessionNodes -count=1`
Expected: 当前 baseline 已实现，PASS（已验证：ok）。

- [ ] **Step 3: 确认现有 handler 与路由（verify-only）**

创建 `internal/mgr/session_nodes.go`：

```go
package mgr

import (
	"net/http"
	"strconv"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
)

type sessionNodeRow struct {
	NodeID    uint32 `json:"node_id"`
	NodeLabel string `json:"node_label"`
	Created   uint64 `json:"created"`
	Handled   uint64 `json:"handled"`
}

func (s *Server) sessionNodes(w http.ResponseWriter, r *http.Request) {
	if s.telemetryStore == nil {
		writeError(w, http.StatusServiceUnavailable, "telemetry store is not configured")
		return
	}
	loc, tzName := timezoneFromRequest(r)
	day := r.URL.Query().Get("day")
	if day == "" {
		writeError(w, http.StatusBadRequest, "day is required")
		return
	}
	startDay, err := time.ParseInLocation("2006-01-02", day, loc)
	if err != nil {
		writeError(w, http.StatusBadRequest, "day must be YYYY-MM-DD")
		return
	}
	start, end := startDay.Unix(), startDay.AddDate(0, 0, 1).Unix()
	var hour *int
	if raw := r.URL.Query().Get("hour"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 23 {
			writeError(w, http.StatusBadRequest, "hour must be 0..23")
			return
		}
		hour = &n
		hourStart := time.Date(startDay.Year(), startDay.Month(), startDay.Day(), n, 0, 0, 0, loc)
		start, end = hourStart.Unix(), hourStart.Add(time.Hour).Unix()
	}
	counts, err := s.telemetryStore.AggregateNodes(r.Context(), start, end)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	names := map[uint32]string{}
	if nodes, err := s.store.ListNodes(r.Context(), nil); err == nil {
		for _, n := range nodes {
			if n.Index != 0 && n.ID != "" {
				names[n.Index] = n.ID
			}
		}
	}
	rows := make([]sessionNodeRow, 0, len(counts))
	for _, c := range counts {
		label := names[c.NodeID]
		if label == "" {
			label = strconv.FormatUint(uint64(c.NodeID), 10)
		}
		rows = append(rows, sessionNodeRow{NodeID: c.NodeID, NodeLabel: label, Created: c.Created, Handled: c.Handled})
	}
	out := map[string]any{"timezone": tzName, "day": day, "rows": rows}
	if hour != nil {
		out["hour"] = *hour
	}
	writeJSON(w, http.StatusOK, out)
}

var _ = sessiontelemetry.Store{} // compile-time reference keeps import aligned when handler evolves
```

（若 `sessiontelemetry` 仅用于断言，可删除该 import 和末尾 `var _`；实际只需通过 `s.telemetryStore.AggregateNodes` 使用其方法。）

在 `internal/mgr/server.go` 的 `/api/v1/stat` 路由后加入：

```go
		mux.HandleFunc("GET /api/v1/session-nodes", s.apiAuth(s.sessionNodes))
```

- [ ] **Step 4: 运行测试确认通过**

Run: `go test ./internal/mgr -run TestSessionNodes -count=1`
Expected: PASS。

- [ ] **Step 5: 提交**

Run: `gofmt -w internal/mgr/session_nodes.go internal/mgr/session_nodes_test.go internal/mgr/server.go && go test ./internal/mgr -count=1`
Expected: PASS（后续 Task 3 会再修改拓扑测试）。

```bash
git add -p internal/mgr/session_nodes.go internal/mgr/session_nodes_test.go internal/mgr/server.go
git diff --cached --stat
git commit -m "feat(mgr): add completed-session node aggregation API"
```

### Task 3: 拓扑角色过滤与 Mermaid 三列

**Files:**
- Modify: `internal/mgr/topology.go`
- Modify: `internal/mgr/topology_test.go`

- [ ] **Step 1: 写失败词测试（角色表与过滤）**

在 `internal/mgr/topology_test.go` 中追加（并更新已有拓扑测试的节点 service）：

```go
func TestTopologyRoleTable(t *testing.T) {
	cases := []struct {
		name     string
		node     model.NodeRegistration
		wantRole topologyRole
		wantCap  bool
	}{
		{"proxy", model.NodeRegistration{Index: 300, Type: "proxy"}, roleProxy, false},
		{"embed-listen", model.NodeRegistration{Index: 1, Type: "embed", Service: []types.ServiceCapability{{ID: "a", Mode: types.ServiceModeListen}}}, roleGateway, false},
		{"embed-omitted-mode", model.NodeRegistration{Index: 2, Type: "embed", Service: []types.ServiceCapability{{ID: "a"}}}, roleGateway, false},
		{"embed-capability", model.NodeRegistration{Index: 3, Type: "embed", Service: []types.ServiceCapability{{ID: "a", Mode: types.ServiceModeCapability}}}, roleCapability, true},
		{"embed-dual", model.NodeRegistration{Index: 4, Type: "embed", Service: []types.ServiceCapability{{ID: "a", Mode: types.ServiceModeCapability}, {ID: "b", Mode: types.ServiceModeListen}}}, roleGateway, true},
		{"embed-access-only", model.NodeRegistration{Index: 5, Type: "embed", Access: []types.AccessCapability{{Protocol: "tcp"}}}, roleHidden, false},
		{"embed-plain", model.NodeRegistration{Index: 6, Type: "embed"}, roleHidden, false},
		{"mgr", model.NodeRegistration{Index: 400, Type: "mgr"}, roleHidden, false},
		{"unknown", model.NodeRegistration{Index: 900, Type: "other"}, roleHidden, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			role, cap := topologyRoleOf(tc.node)
			if role != tc.wantRole || cap != tc.wantCap {
				t.Fatalf("role=%v cap=%v, want role=%v cap=%v", role, cap, tc.wantRole, tc.wantCap)
			}
		})
	}
}

func TestTopologyFiltersHiddenNodesAndEdges(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	s.SetTopology(configstore.NewMemoryKV(), "/cloudnet")
	ctx := context.Background()
	nodes := []model.NodeRegistration{
		{ID: "embed-listen", Index: 1, Type: "embed", Service: []types.ServiceCapability{{ID: "web", Mode: types.ServiceModeListen}}},
		{ID: "embed-cap", Index: 2, Type: "embed", Service: []types.ServiceCapability{{ID: "web", Mode: types.ServiceModeCapability}}},
		{ID: "embed-plain", Index: 3, Type: "embed"},
		{ID: "proxy-a", Index: 300, Type: "proxy"},
		{ID: "mgr-a", Index: 400, Type: "mgr"},
	}
	for _, n := range nodes {
		if err := s.store.PutNode(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	for key, raw := range map[string]string{
		"/cloudnet/topology/matrix/1/300":   `{"from":1,"to":300,"rtt_ms":1}`,
		"/cloudnet/topology/matrix/2/300":   `{"from":2,"to":300,"rtt_ms":2}`,
		"/cloudnet/topology/matrix/3/300":   `{"from":3,"to":300,"rtt_ms":3}`,
		"/cloudnet/topology/matrix/300/400": `{"from":300,"to":400,"rtt_ms":4}`,
	} {
		if err := s.topologyKV.Put(ctx, key, raw); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := http.Get(ts.URL + "/api/v1/topology")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out topologySnapshot
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Nodes) != 3 {
		t.Fatalf("nodes = %+v, want 1/2/300 only", out.Nodes)
	}
	if len(out.Edges) != 2 {
		t.Fatalf("edges = %+v, want 1->300 and 2->300 only", out.Edges)
	}
	if !strings.Contains(out.Markdown, "subgraph g_capability") ||
		!strings.Contains(out.Markdown, "subgraph g_proxy") ||
		!strings.Contains(out.Markdown, "subgraph g_gateway") ||
		strings.Contains(out.Markdown, "g_mgr") || strings.Contains(out.Markdown, "n3[") {
		t.Fatalf("mermaid groups wrong:\n%s", out.Markdown)
	}
}
```

同时修改已有测试里的 embed 节点，使它们可见：
- `TestTopologyEdgesAndMermaid` 的 `embed-a` 加 `Service: []types.ServiceCapability{{ID: "web"}}`（省略 mode 等价 listen），期望组名从 `g_embed` 改为 `g_gateway`；组顺序始终是 capability→proxy→gateway，只有 proxy 和 gateway 时的锚点须为 `g_proxy ~~~ g_gateway`（不是反向）；新增 import `github.com/danielrqzeng/cloudnet/internal/types`。
- `TestTopologyInfersEdgeOnlyEmbedNode` 改为断言无节点注册的合成 embed 不出现在响应/Mermaid 中（或删除旧断言并保留隐藏测试）。
- `TestTopologyMermaidGroupsOrder` 重新构造：能力 embed 1、proxy 300、网关 embed 200、双角色 embed 201（listen+capability）、mgr 400；断言 `g_capability` 在 `g_proxy` 前、`g_proxy` 在 `g_gateway` 前，`n201` 有 `class n201 gateway;` 和 `class n201 capability;`，无 `n400`、无 `g_mgr`。
- `TestTopologyMermaidKeepsBothDirections` 的 embed 加 `Service` 并断言 `linkStyle` 不变。
- `TestTopologyMarkdownEscapesLabels` 的节点加 `Type:"embed"` 和 `Service`，并补一个 proxy 节点，使边两端都在输入中。
- `TestTopologyEdgeLabels` 的两个 embed 加 listen service，保留 `from_label` 仍为 `embed-1`/`embed-200`。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/mgr -run 'TestTopologyRoleTable|TestTopologyFiltersHiddenNodesAndEdges' -count=1`
Expected: FAIL（未定义 `topologyRole` / `topologyRoleOf`）。

- [ ] **Step 3: 实现角色判定与过滤**

在 `internal/mgr/topology.go` 增加：

```go
type topologyRole int

const (
	roleHidden topologyRole = iota
	roleCapability
	roleProxy
	roleGateway
)

func topologyRoleOf(n model.NodeRegistration) (topologyRole, bool) {
	switch n.Type {
	case "proxy":
		return roleProxy, false
	case "embed":
		capability, gateway := false, false
		for _, svc := range n.Service {
			switch svc.EffectiveMode() {
			case "listen":
				gateway = true
			case "capability":
				capability = true
			}
		}
		if gateway {
			return roleGateway, capability
		}
		if capability {
			return roleCapability, true
		}
	}
	return roleHidden, false
}

func topologyRoleKey(role topologyRole) string {
	switch role {
	case roleCapability:
		return "capability"
	case roleProxy:
		return "proxy"
	case roleGateway:
		return "gateway"
	default:
		return "hidden"
	}
}
```

（字面量可用 `types.ServiceModeListen`/`types.ServiceModeCapability` 常量替代，需 import 已有 `types` 包。）

修改 `topologySnapshot`：

```go
	nodes, err := s.store.ListNodes(ctx, nil)
	if err != nil {
		return topologySnapshot{}, err
	}
	allNodes := withTopologySyntheticNodes(nodes, edges)
	visible := make([]model.NodeRegistration, 0, len(allNodes))
	visibleIDs := make(map[uint32]bool, len(allNodes))
	for _, n := range allNodes {
		if role, _ := topologyRoleOf(n); role != roleHidden {
			visible = append(visible, n)
			visibleIDs[n.Index] = true
		}
	}
	nodes = visible
	byIndex := make(map[uint32]model.NodeRegistration, len(nodes))
	for _, n := range nodes {
		byIndex[n.Index] = n
	}
	filtered := make([]topologyEdge, 0, len(edges))
	for _, e := range edges {
		if !visibleIDs[e.From] || !visibleIDs[e.To] {
			continue
		}
		e.FromLabel = topologyEdgeLabel(e.From, byIndex)
		e.ToLabel = topologyEdgeLabel(e.To, byIndex)
		filtered = append(filtered, e)
	}
	edges = filtered
```

后续 pair 成功过滤使用 `edges`，返回 `Nodes: nodes, Edges: edges, Markdown: topologyMermaid(nodes, graphEdges, time.Now())`。注意 `withTopologySyntheticNodes` 仍会给未见过的节点补 synthetic（embed 无 Service 会被隐藏，proxy 保留）。

重写 `topologyMermaid` 分组：

- `groups` 为 `capability` label `embed-能力`、`proxy` label `proxy`、`gateway` label `embed-外网`，不再有 mgr/other/embed。
- `groupIndex` 映射 `roleCapability→0, roleProxy→1, roleGateway→2`；对每个 `n` 用 `role, cap := topologyRoleOf(n)`，只把 role 非 hidden 的节点加入 `byIndex/classOf/roleOf/flagOf`；`classOf[id]=mermaidClass(n.Type)`；`flagOf[id]=cap`。
- 删除基于边补节点的逻辑（可见边两端已在 `nodes`）。
- 空可见节点输出 `empty["暂无可见节点"]`。
- 每节点输出 `n%d["%d"]`，并输出 `class n%d <base>`；`role==roleGateway` 再输出 `class n%d gateway;`；`flagOf[id]` 输出 `class n%d capability;`。
- classDef 保留 proxy/embed/gateway/mgr/unknown 中需要的样式，新增 `classDef capability stroke-dasharray:4 3;`；删除 `mgr` 分组和 mgr 节点即可，`mgr` classDef 可保留但不会使用。
- 边循环仍只对 `Loss < 1` 输出，颜色用 `classOf[e.From]`；只遍历传入的可见 `edges`。
- 隐藏节点的边不会进入传入参数，因此不会生成。

- [ ] **Step 4: 运行拓扑测试**

Run: `gofmt -w internal/mgr/topology.go internal/mgr/topology_test.go && go test ./internal/mgr -run TestTopology -count=1`
Expected: PASS（同时更新本 chunk 涉及的页面断言，下一 task 处理前端断言时可能需要再改）。

- [ ] **Step 5: 提交**

```bash
git add internal/mgr/topology.go internal/mgr/topology_test.go
git commit -m "feat(mgr): classify topology by external traffic mode"
```

---

## Chunk 2: 前端三列、流量柱图与会话柱图

### Task 4: 拓扑 JS/页面角色布局

**Files:**
- Modify: `internal/mgr/assets/topology.js`
- Modify: `internal/mgr/topology_ui.go`
- Modify: `internal/mgr/topology_test.go`
- Modify: `internal/mgr/i18n.go`

- [ ] **Step 1: 写页面/JS 断言测试**

在 `internal/mgr/topology_test.go` 的页面检查中加入：
- `/topology` 包含 `topologyRole` 或 `renderTopologyGraph`、`topology.js?v=7` 的新版本引用；列标题文案在 JS 中，不要求出现在页面 HTML。
- `/assets/topology.js` 包含 `window.topologyRole`、`embed-能力`、`embed-外网`、`网关·能力`、`"capability"`、`"gateway"`，不包含旧 `const ORDER = ["embed", "proxy", "mgr", "other"]`。
- `TestTopologyEdgesAndMermaid` 的模式已经在本 chunk 后通过。
- 新增 `TestTopologyPageHasModeColumns`：

```go
func TestTopologyPageHasModeColumns(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/topology")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	for _, want := range []string{"topologyRole", "topology.js?v=7"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("topology page missing %q", want)
		}
	}
	asset, err := http.Get(ts.URL + "/assets/topology.js")
	if err != nil {
		t.Fatal(err)
	}
	defer asset.Body.Close()
	js, _ := io.ReadAll(asset.Body)
	for _, want := range []string{"window.topologyRole", "embed-能力", "embed-外网", "网关·能力", "capability", "gateway"} {
		if !strings.Contains(string(js), want) {
			t.Fatalf("topology.js missing %q", want)
		}
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/mgr -run TestTopologyPageHasModeColumns -count=1`
Expected: FAIL，旧 JS/页面缺少角色标记。

- [ ] **Step 3: 重写 `topology.js` 的角色与布局**

在 IIFE 顶部替换常量并加入角色函数：

```js
  const ROLES = ["capability", "proxy", "gateway"];
  const WIDTHS = { capability: 190, proxy: 190, gateway: 190 };
  const ROLE_TITLES = {
    capability: { zh: "embed-能力", en: "embed · capability" },
    proxy: { zh: "proxy", en: "proxy" },
    gateway: { zh: "embed-外网", en: "embed · gateway" }
  };
  function roleOf(n) {
    if (!n) return "hidden";
    const type = String(n.type || "").toLowerCase();
    if (type === "proxy") return "proxy";
    if (type !== "embed") return "hidden";
    let gateway = false, capability = false;
    for (const svc of (Array.isArray(n.service) ? n.service : [])) {
      const mode = (svc && svc.mode) || "listen";
      if (mode === "listen") gateway = true;
      else if (mode === "capability") capability = true;
    }
    if (gateway) return "gateway";
    if (capability) return "capability";
    return "hidden";
  }
  function hasCapability(n) {
    return !!(n && String(n.type || "").toLowerCase() === "embed" &&
      Array.isArray(n.service) && n.service.some(s => (s && s.mode) === "capability"));
  }
  const roleBase = role => role === "proxy" ? "proxy" : "embed";
  window.topologyRole = function (index, nodes) {
    const list = Array.isArray(nodes) ? nodes : [];
    const n = list.find(x => Number(x.index) === Number(index));
    return n ? roleOf(n) : "hidden";
  };
```

保留 `typeFromID`（给 `topologyType` / 颜色回退），`typeOf(n)` 改为仅作为基础 type；`isGatewayNode`/`isCapabilityNode` 删除或保留为不用于角色（不要保留旧 Access 逻辑）。

渲染修改：
- 列头、图例和 `title` 文本一律使用 `ROLE_TITLES[role][EN ? "en" : "zh"]`；不要把 role 字符串（`capability`/`gateway`）直接作为 `baseColors` 键。分组底板和节点描边用 `roleBase(role)`：capability/gateway 映射到 `embed` 基色，proxy 映射到 `proxy` 基色；仅图例/列头遍历 `ROLES`，删除旧 `ORDER`/`present` 以及其中的 mgr 项。
- `byID` 只从 `nodes` 建立（删除从 edges 补合成节点的循环）。
- `groups` 按 `ROLES` 建立；对 `nodes` 跳过 `roleOf==="hidden"`，按 `roleOf(n)` push；每个 role 按 index 排序。
- 始终创建三列：`for (const role of ROLES) col[role] = ...`，`rows = Math.max(1, ...ROLES.map(role => groups[role].length))`；没有节点的列仍画底板和空槽。
- 若 `nodes` 全部隐藏，仍画三列，并在 SVG/图表区域覆盖/追加本地化空提示 `"暂无可见节点"`（EN `"No visible nodes"`），不画边。
- `pos` 记录 `role`、基础 `type`（用于 color）、`gateway: role==="gateway"`、`capability: hasCapability(n)`；`title` 用当前语言添加 `gateway` / `capability`。
- 边界/连线只处理 `pos` 中存在的节点；`pair.same` 改为 `left.role === right.role`。
- 节点标签：双角色用单个 text `网关·能力`（EN `GW · CAP`），普通 gateway `网关`（EN `GW`），纯 capability `能力`（EN `CAP`）；只画一个 text，避免重叠。
- 颜色来源：`colorFor(src.type, src.index, ...)`，其中 `src.type` 仍是基础 embed/proxy；不要把 role 传进 colorFor。
- `window.topologyColor` 保持按基础 ID/type；不需要 mgr 颜色，但保留基色表可含 mgr 也无害；移除 mgr 的 `present` 即可。

- [ ] **Step 4: 修改 `topology_ui.go`**

在 `/assets/topology.js?v=6` → `?v=7`；`layerOf(id)` 改为使用当前 `nodes` 和 `window.topologyRole`：

```js
function roleOf(id){
  return window.topologyRole ? window.topologyRole(Number(id), nodes) : 'hidden';
}
```

但 `nodes` 在 `refresh` 内，因此将 `shownEdges` 计算改为：

```js
const activeEdges=edges.filter(e=>(e.loss||0)<1);
const shownEdges=activeEdges.filter(e=>{
  const a=window.topologyRole?window.topologyRole(Number(e.from),nodes):'hidden';
  const b=window.topologyRole?window.topologyRole(Number(e.to),nodes):'hidden';
  return a!=='hidden' && b!=='hidden' && a!==b;
});
summary.textContent=nodes.length+' 个节点 · '+shownEdges.length+' 条可用边';
```

移除全局 `layerOf`（或改成接收 nodes）。确保 `renderEdges` 仍按成功跨列边显示，表头计数与 API 过滤后的边一致。

- [ ] **Step 5: i18n 静态文案**

在 `internal/mgr/i18n.go` 的 `pairs` 中增加（保持中英对应）：
- `{"embed-能力","embed · capability"}`, `{"embed-外网","embed · gateway"}`, `{"网关·能力","GW · CAP"}`, `{"暂无可见节点","No visible nodes"}`
- 如页面文案新增 `{"能力","Capability"}`, `{"网关","Gateway"}`（已存在同义键时不要重复冲突）。

- [ ] **Step 6: 运行测试和语法检查**

Run:
`node --check internal/mgr/assets/topology.js`
`gofmt -w internal/mgr/topology_ui.go internal/mgr/i18n.go internal/mgr/topology_test.go && go test ./internal/mgr -run 'TestTopologyPageHasModeColumns|TestTopology' -count=1`
Expected: `node --check` exit 0，Go 测试 PASS。

- [ ] **Step 7: 浏览器验收（记录结果）**

启动/复用 mgr 和当前 embed-only 栈后，在无头 Chrome 中登录并打开 `/topology`，分别检查：
- 三列顺序为 `embed-能力 → proxy → embed-外网`；mgr 和普通 embed 不出现。
- capability-only embed 在左列；listen embed 在右列；双角色节点只在右列且有单个“网关·能力”标记。
- 在浏览器 console 执行：

```js
window.topologyRole(201, [{index:201,type:"embed",service:[{mode:"capability"},{mode:"listen"}]}])
// "gateway"
window.topologyRole(201, [{index:201,type:"embed",service:[{mode:"capability"}]}])
// "capability"
window.topologyRole(201, [{index:201,type:"embed",access:[{protocol:"tcp"}]}])
// "hidden"
```

- 截图 1440、768、390 宽度，确认没有页面级横向溢出。

- [ ] **Step 8: 提交**

```bash
git add internal/mgr/assets/topology.js internal/mgr/topology_ui.go internal/mgr/i18n.go internal/mgr/topology_test.go
git commit -m "feat(mgr): render topology columns by external traffic role"
```

### Task 5: 流量页节点流量柱图

**Files:**
- Modify: `internal/mgr/traffic_ui.go`
- Modify: `internal/mgr/ui.go`（共享 CSS）
- Modify: `internal/mgr/traffic_test.go`
- Modify: `internal/mgr/i18n.go`

- [ ] **Step 1: 写页面测试**

在 `internal/mgr/traffic_test.go` 的 `TestTrafficPageHeatmap` 追加以下断言（或新增 `TestTrafficPageNodeCharts`）：

```go
func TestTrafficPageNodeCharts(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/traffic")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	text := string(body)
	for _, want := range []string{
		`id="node-traffic"`, `id="node-traffic-bytes"`, `id="node-traffic-packets"`,
		"renderNodeTraffic", "loadNodeNames", "/api/v1/nodes", "selSlot",
		"node-traffic-empty", "node-traffic-error",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("traffic page missing %q", want)
		}
	}
	if !strings.Contains(text, "renderNodeTraffic();") ||
		!strings.Contains(text, "renderFive(slots);renderDetail(slots);renderNodeTraffic();") ||
		strings.Contains(text, "renderHeatmap();if(selDay&&selHour!==null)loadHour();") {
		t.Fatalf("traffic page missing render hook or has metric reset")
	}
}
```

（以上断言对应节点图在加载/换桶后重绘，以及 metric 切换不重新 `loadHour()`。）

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/mgr -run TestTrafficPageNodeCharts -count=1`
Expected: FAIL，页面缺少节点流量元素。

- [ ] **Step 3: 添加共享 CSS**

在 `internal/mgr/ui.go` 的 `consoleCSS` 中（现有 `.node-chart` 规则附近）加入：

```css
.node-traffic{margin-top:16px;padding-top:14px;border-top:1px solid var(--rule)}
.node-traffic-head{display:flex;justify-content:space-between;gap:12px;align-items:baseline;flex-wrap:wrap;margin-bottom:4px}
.node-traffic-head h3{font-size:13px;margin:0}
.node-traffic-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:18px;margin-top:10px}
.node-traffic-chart{min-width:0}
.node-traffic-chart h4{font-size:11px;letter-spacing:.06em;text-transform:uppercase;color:var(--muted);margin:0 0 8px;font-family:var(--mono)}
.flow-row{display:grid;grid-template-columns:minmax(84px,26%) minmax(0,1fr) auto;gap:10px;align-items:center;margin:8px 0}
.flow-name{font-size:12px;font-weight:600;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.flow-bars{display:grid;gap:3px}
.flow-track{height:9px;border-radius:3px;background:var(--soft);overflow:hidden}
.flow-bar-in{height:100%;background:#1b6c80;border-radius:3px}
.flow-bar-out{height:100%;background:#c4884a;border-radius:3px}
.flow-values{font:11px/1.25 var(--mono);color:var(--muted);text-align:right;white-space:nowrap}
.flow-legend{display:flex;gap:12px;flex-wrap:wrap;color:var(--muted);font-size:12px;margin:0 0 8px}
.flow-legend i{display:inline-block;width:10px;height:8px;border-radius:2px;margin-right:5px}
@media(max-width:768px){.node-traffic-grid{grid-template-columns:1fr}.flow-row{grid-template-columns:minmax(96px,34%) minmax(0,1fr) auto}}
@media(max-width:480px){.flow-name{white-space:normal;line-height:1.25}.node-sessions-chart .flow-row{grid-template-columns:minmax(104px,42%) minmax(0,1fr) auto}}
```

- [ ] **Step 4: 修改流量页 HTML/JS**

在 `trafficHTML` 的 `five-grid` 后、`detail-title` 前插入：

```html
    <div class="node-traffic" id="node-traffic">
      <div class="node-traffic-head">
        <h3 id="node-traffic-title">节点流量</h3>
        <div class="flow-legend"><span><i style="background:#1b6c80"></i>入站</span><span><i style="background:#c4884a"></i>出站</span></div>
      </div>
      <div class="node-traffic-grid">
        <div class="node-traffic-chart" id="node-traffic-bytes"><h4>字节</h4><div class="node-traffic-body"></div></div>
        <div class="node-traffic-chart" id="node-traffic-packets"><h4>包数</h4><div class="node-traffic-body"></div></div>
      </div>
    </div>
```

在 JS 顶部增加状态：

```js
let slots = [];
let nodeNames = {};
let hourLoading = false;
let hourError = null;
```

新增：

```js
async function loadNodeNames(){
  try {
    const d = await getJSON('/api/v1/nodes');
    nodeNames = {};
    for (const n of (d.nodes || [])) {
      if (n && n.registered === true && Number(n.index) > 0 && n.id) {
        nodeNames[String(Number(n.index))] = n.id;
      }
    }
  } catch (e) { nodeNames = {}; }
}
function nodeName(id){
  return nodeNames[String(id)] || String(id);
}
function nodeTrafficRows(slot){
  const map = new Map();
  for (const p of (slot && slot.points) || []) {
    const id = Number(p.node);
    if (!id) continue;
    const r = map.get(id) || { id, inBytes: 0, outBytes: 0, inPackets: 0, outPackets: 0 };
    if (p.direction === 'in') { r.inBytes += Number(p.bytes || 0); r.inPackets += Number(p.packets || 0); }
    if (p.direction === 'out') { r.outBytes += Number(p.bytes || 0); r.outPackets += Number(p.packets || 0); }
    map.set(id, r);
  }
  return Array.from(map.values())
    .filter(r => (r.inBytes + r.outBytes) > 0 || (r.inPackets + r.outPackets) > 0)
    .sort((a, b) => (b.inBytes + b.outBytes) - (a.inBytes + a.outBytes) || a.id - b.id);
}
function renderNodeTraffic(){
  const title = document.getElementById('node-traffic-title');
  const bytesHost = document.querySelector('#node-traffic-bytes .node-traffic-body');
  const packetsHost = document.querySelector('#node-traffic-packets .node-traffic-body');
  const clear = () => { bytesHost.innerHTML=''; packetsHost.innerHTML=''; };
  if (hourError) {
    title.textContent = EN ? 'Node traffic' : '节点流量';
    clear();
    bytesHost.innerHTML = '<div class="empty-inline" id="node-traffic-error">' + (EN?'Load failed: ':'加载失败：') + esc(hourError) + '</div>';
    packetsHost.innerHTML = '<div class="empty-inline">' + (EN?'Load failed: ':'加载失败：') + esc(hourError) + '</div>';
    return;
  }
  const slot = selSlot == null ? null : slots[selSlot];
  title.textContent = (EN?'Node traffic':'节点流量') + (selDay && selHour != null && selSlot != null ? ' · ' + selDay + ' ' + pad(selHour) + ':' + pad(selSlot*5) + '–' + pad(selSlot*5+5) : '');
  if (hourLoading) {
    clear();
    bytesHost.innerHTML = '<div class="empty-inline">' + (EN?'Loading…':'加载中…') + '</div>';
    packetsHost.innerHTML = '<div class="empty-inline">' + (EN?'Loading…':'加载中…') + '</div>';
    return;
  }
  const rows = nodeTrafficRows(slot);
  if (!rows.length) {
    clear();
    bytesHost.innerHTML = '<div class="empty-inline" id="node-traffic-empty">' + (EN?'No node traffic in this 5-minute bucket':'该 5 分钟桶没有节点流量') + '</div>';
    return;
  }
  function draw(host, key, packKey, formatter) {
    host.innerHTML = '';
    const max = Math.max(1, ...rows.map(r => Math.max(r[key], r[packKey])));
    for (const r of rows) {
      const row = document.createElement('div');
      row.className = 'flow-row';
      const name = document.createElement('span');
      name.className = 'flow-name';
      name.title = nodeName(r.id);
      name.textContent = nodeName(r.id);
      const bars = document.createElement('div');
      bars.className = 'flow-bars';
      for (const [cls, value, label] of [['flow-bar-in', r[key], EN?'in':'入站'], ['flow-bar-out', r[packKey], EN?'out':'出站']]) {
        const track = document.createElement('div');
        track.className = 'flow-track';
        track.title = nodeName(r.id) + ' · ' + label + ' ' + formatter(value);
        const bar = document.createElement('div');
        bar.className = cls;
        bar.style.width = (100 * value / max).toFixed(2) + '%';
        track.appendChild(bar);
        bars.appendChild(track);
      }
      const values = document.createElement('span');
      values.className = 'flow-values';
      values.textContent = formatter(r[key]) + ' / ' + formatter(r[packKey]);
      row.append(name, bars, values);
      host.appendChild(row);
    }
  }
  draw(bytesHost, 'inBytes', 'outBytes', fmtBytes);
  draw(packetsHost, 'inPackets', 'outPackets', v => String(Number(v||0)));
}
```

注意：HTML 中每张图表内已有 `.node-traffic-body`，`renderNodeTraffic` 用 `querySelector` 查找；错误和空状态放两张图表容器内，且只有一个 `node-traffic-error`/`node-traffic-empty`。

修改 `loadHour()`：

- 删除 `loadHour()` 现有的局部 `const slots = ...`，把构造结果命名为 `const next = Array.from(...);`（或先改名再赋全局），否则会遮蔽全局状态或导致自赋值错误。
- 开头设置 `hourLoading=true; hourError=null; renderNodeTraffic();`。
- 成功路径依次设置 `hourLoading=false; hourError=null; slots=next; hourData=d;`，重置 `selSlot`，再渲染 `renderFive(slots); renderDetail(slots); renderNodeTraffic();`（不要用 `finally` 再次调用渲染，避免重复）。
- catch 路径设置 `hourLoading=false; hourError=e.message; hourData=null; slots=[]; selSlot=null; document.getElementById('five-grid').innerHTML=...; renderNodeTraffic();`。

修改 `renderFive` 的 cell 点击：

```js
b.onclick=()=>{selSlot=s.slot;renderFive(slots);renderDetail(slots);renderNodeTraffic();};
```

修改 metric 切换 handler：删除 `if(selDay&&selHour!==null)loadHour();`，改为：

```js
  renderHeatmap();
  if(selDay&&selHour!==null){renderFive(slots);renderDetail(slots);renderNodeTraffic();}
```

注意 `slots` 是当前小时的数据；metric 只影响 five/heatmap，节点柱图不依赖 metric。

启动改为：

```js
async function boot(){
  await loadNodeNames();
  load();
}
boot();
```

`load()` 在确定 `selDay/selHour` 后调用 `loadHour()`；首次渲染 node names 已就绪。如果 `load()` 失败，现有 heatmap 错误显示；节点柱图区域若还没有 hourData，应显示空/错误？按 spec，`/api/v1/traffic` 失败时清空节点柱图并显示错误；在 `load()` catch 中设置 `hourError=e.message; slots=[]; selSlot=null; renderNodeTraffic();`。

- [ ] **Step 5: 增加 i18n 静态文案**

在 `i18n.go` 的 pairs 中增加：
`{"节点流量","Node traffic"}`, `{"字节","Bytes"}`, `{"包数","Packets"}`, `{"该 5 分钟桶没有节点流量","No node traffic in this 5-minute bucket"}`, `{"加载失败：","Load failed: "}`, `{"加载中…","Loading…"}`（若已有同短语以现有映射为准，确保英文页面不残留中文）。

- [ ] **Step 6: 运行测试/语法检查**

Run:
`node --check internal/mgr/assets/topology.js`（未改则跳过）
`gofmt -w internal/mgr/traffic_ui.go internal/mgr/ui.go internal/mgr/i18n.go internal/mgr/traffic_test.go`
`go test ./internal/mgr -run 'TestTrafficPage' -count=1`
Expected: PASS。页面 JS 语法无自动检查；用无头 Chrome 打开 `/traffic` 验证以下场景：
- 选中有数据的 5 分钟桶，两张图按字节/包数展示且数值与明细一致；
- 点击另一个桶，两张图联动更新；
- 切换顶部“入站/出站/总量”，当前 5 分钟桶选择不变；
- 无流量桶显示空状态；请求失败时旧柱不残留（可用浏览器 network 模拟或临时断网）。

- [ ] **Step 7: 提交**

```bash
git add internal/mgr/traffic_ui.go internal/mgr/ui.go internal/mgr/i18n.go internal/mgr/traffic_test.go
git commit -m "feat(mgr): add per-node traffic charts for selected bucket"
```

### Task 6: 会话页节点会话柱图

**Files:**
- Modify: `internal/mgr/pages.go`
- Modify: `internal/mgr/ui.go`（可复用 Task 5 的 CSS；只需追加需要的样式）
- Modify: `internal/mgr/i18n.go`
- Create: `internal/mgr/sessions_page_test.go`

- [ ] **Step 1: 写页面/刷新契约测试**

在 `internal/mgr/sessions_page_test.go` 中新增（导入 `io`、`net/http`、`strings`、`testing`）：

```go
func TestSessionsPageNodeChartRefreshContract(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/sessions")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	text := string(body)
	for _, want := range []string{
		`id="session-nodes"`, `id="session-nodes-chart"`, "refreshSessionNodes",
		"refreshSessionView", "/api/v1/session-nodes", "仅统计已完成会话", "节点会话",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("sessions page missing %q", want)
		}
	}
	if strings.Contains(text, `onclick="refreshStats()">查询`) || strings.Contains(text, `onclick="refreshStats()">刷新`) {
		t.Fatalf("top filters still bypass node-session refresh")
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/mgr -run TestSessionsPageNodeChartRefreshContract -count=1`
Expected: FAIL。

- [ ] **Step 3: 修改页面 HTML**

在 `sessionsHTML` 第一个 `.stat-filter` 后、会话桶表 `.table-wrap` 前插入：

```html
    <div class="node-traffic node-sessions" id="session-nodes">
      <div class="node-traffic-head">
        <h2 id="session-nodes-title">节点会话</h2>
        <div class="flow-legend"><span><i style="background:#1b6c80"></i>产生</span><span><i style="background:#c4884a"></i>处理</span></div>
      </div>
      <p class="hint" id="session-nodes-note">仅统计已完成会话；产生=路径首节点，处理=路径末节点；按会话开始时间归桶。</p>
      <div id="session-nodes-chart" class="node-sessions-chart"></div>
    </div>
```

把顶部“查询”按钮和页头“刷新”按钮的 `onclick` 从 `refreshStats()` 改为 `refreshSessionView()`；逐会话详情面板的两个按钮仍保持 `refreshTelemetry()`。

- [ ] **Step 4: 增加 JS 查询与渲染**

在 sessions 页 JS 顶部（`todayInTZ` 后）增加：

```js
let sessionNodeRows = [];
function statWindow(){
  const dayEl=document.getElementById('stat-day');
  if(!dayEl.value)dayEl.value=todayInTZ();
  const hourEl=document.getElementById('stat-hour');
  return {day:dayEl.value,hour:hourEl.value};
}
async function refreshSessionNodes(){
  const {day,hour}=statWindow();
  const host=document.getElementById('session-nodes-chart');
  const title=document.getElementById('session-nodes-title');
  const params=new URLSearchParams({tz:TZ,day});
  if(hour!=='')params.set('hour',hour);
  title.textContent=(EN?'Node sessions':'节点会话')+' · '+day+(hour!==''?' '+pad(Number(hour))+':00':'');
  host.innerHTML='<div class="empty-inline">'+(EN?'Loading…':'加载中…')+'</div>';
  try{
    const d=await getJSON('/api/v1/session-nodes?'+params.toString());
    const rows=(d.rows||[]).filter(r=>(Number(r.created||0)+Number(r.handled||0))>0)
      .sort((a,b)=>(Number(b.created||0)+Number(b.handled||0))-(Number(a.created||0)+Number(a.handled||0)) || Number(a.node_id)-Number(b.node_id));
    sessionNodeRows=rows;
    if(!rows.length){host.innerHTML='<div class="empty-inline">'+(EN?'No completed sessions in this period':'该时间段没有已完成会话')+'</div>';return;}
    const max=Math.max(1,...rows.map(r=>Math.max(Number(r.created||0),Number(r.handled||0))));
    host.innerHTML='';
    for(const r of rows){
      const row=document.createElement('div');row.className='flow-row';
      const name=document.createElement('span');name.className='flow-name';name.title=r.node_label||r.node_id;name.textContent=r.node_label||r.node_id;
      const bars=document.createElement('div');bars.className='flow-bars';
      for(const [cls,value,label] of [['flow-bar-in',Number(r.created||0),EN?'created':'产生'],['flow-bar-out',Number(r.handled||0),EN?'handled':'处理']]){
        const track=document.createElement('div');track.className='flow-track';track.title=(r.node_label||r.node_id)+' · '+label+' '+value;
        const bar=document.createElement('div');bar.className=cls;bar.style.width=(100*value/max).toFixed(2)+'%';track.appendChild(bar);bars.appendChild(track);
      }
      const values=document.createElement('span');values.className='flow-values';values.textContent=Number(r.created||0)+' / '+Number(r.handled||0);
      row.append(name,bars,values);host.appendChild(row);
    }
  }catch(e){
    host.innerHTML='<div class="empty-inline">'+(EN?'Load failed: ':'加载失败：')+esc(e)+'</div>';
  }
}
function refreshSessionView(){refreshStats();refreshSessionNodes();}
```

修改 `refreshStats` 使用 `statWindow()` 的 day/hour（避免重复逻辑），但保留节点下拉 `stat-node` 只传统计 API。启动：

```js
loadNodes().then(()=>{
  ...
  refreshSessionView();
  refreshTelemetry();
});
```

确保顶部日期/小时更改后点击“查询”同时更新两个表；顶部节点选择仍然只影响 `refreshStats`。`refreshSessionNodes` 不读取 `stat-node`。

- [ ] **Step 5: i18n 静态文案**

在 `i18n.go` 增加：
`{"节点会话","Node sessions"}`, `{"产生","Created"}`, `{"处理","Handled"}`, `{"仅统计已完成会话；产生=路径首节点，处理=路径末节点；按会话开始时间归桶。","Completed sessions only; created=path start, handled=path end; bucketed by session start time."}`, `{"该时间段没有已完成会话","No completed sessions in this period"}`。
（英文页面中的“节点会话”和图表标题不要残留中文；静态 HTML 由 localizeHTML 替换，JS 动态使用 EN 三元。）

- [ ] **Step 6: 运行测试与浏览器验收**

Run: `gofmt -w internal/mgr/pages.go internal/mgr/i18n.go internal/mgr/topology_test.go internal/mgr/sessions_page_test.go && go test ./internal/mgr -run 'TestSessionsPage|TestSessionNodes' -count=1`
Expected: PASS。用无头 Chrome 打开 `/sessions`：
- 首次加载后节点柱图与桶表出现；顶部节点筛选改动不影响节点柱图。
- 点击顶部查询/刷新，逐会话明细的搜索框值和结果不变；点击逐会话明细查询/刷新，顶部筛选和节点柱图不变。
- 空/错误场景显示提示，其他区域仍显示。
- 1440/768/390 宽度无页面级横向溢出。

- [ ] **Step 7: 提交**

```bash
git add internal/mgr/pages.go internal/mgr/i18n.go internal/mgr/topology_test.go internal/mgr/sessions_page_test.go
git commit -m "feat(mgr): show completed-session counts per node on sessions page"
```

---

## Chunk 3: 文档与最终验证

### Task 7: 文档同步、回归与验证

**Files:**
- Modify: `docs/mgr-topology.md`
- Modify: `docs/session-telemetry.md`（补充节点会话统计口径）
- Modify: `docs/mgr-operations.md`（如涉及流量/会话页说明则同步）

- [ ] **Step 1: 更新文档**

在 `docs/mgr-topology.md` 补充：
- 拓扑只显示 `embed-能力 → proxy → embed-外网` 三列，mgr 和无 externalTraffic 的普通 embed 隐藏；
- 外网角色按 `service[].mode`（空=listen），listen 优先，`internalTraffic` 不参与；
- 双角色显示 `网关·能力`，过滤边与计数规则；
- Mermaid 三组与 class 双标记。

在 `docs/session-telemetry.md` 增加节点会话统计：
- 仅已完成 session（End>0）、按 Start 的日期/小时归属；
- 产生=Nodes[0]，处理=Nodes[last]；首尾相同各+1；
- `/api/v1/session-nodes` 参数、已注册名称回退；节点会话图与实时桶表口径不同。

- [ ] **Step 2: 完整回归**

Run:
```bash
gofmt -w internal/sessiontelemetry internal/mgr
go test ./... -count=1
go test -race ./internal/sessiontelemetry ./internal/mgr -count=1
node --check internal/mgr/assets/topology.js
git diff --check
```
Expected: 全部 exit 0，无 gofmt/diff 错误。

如果环境有 Chrome，构建并重启本地 mgr：
```bash
go build -o bin/cloudnet-mgr ./cmd/cloudnet-mgr
# 用现有 /tmp/cloudnet-multi/mgr.yaml 运行（保持已有 etcd 连接和凭据）
```
打开 `/topology`、`/traffic`、`/sessions` 做 Task 4–6 的截图/交互检查，检查英文 `?lang=en` 页面无残留中文。

- [ ] **Step 3: 提交文档与验证产物（如有）**

```bash
git add docs/mgr-topology.md docs/session-telemetry.md docs/mgr-operations.md
git commit -m "docs: document topology role columns and node charts"
```

---

## 验收检查清单

- [ ] 拓扑三列横排，mgr 和普通 embed 不显示；capability-only 在左，listen 在右，双角色只在右并显示“网关·能力”。
- [ ] 拓扑 Mermaid 只有 `g_capability`/`g_proxy`/`g_gateway`，无 mgr/普通 embed；双角色节点带 gateway+capability class。
- [ ] 流量页选中不同 5 分钟桶时节点字节/包数双图同步；metric 切换不重置当前桶；零流量隐藏；值合计与明细表一致。
- [ ] 会话页顶部筛选同时刷新桶表和节点柱图，明细独立；node 筛选只影响桶表；仅已完成会话按首尾路径节点统计；>200 条不受 List(200) 截断。
- [ ] 空状态、加载失败、英文、1440/768/390 宽度可用且无页面级横向溢出。
- [ ] `go test ./...`、race、`node --check`、`git diff --check` 通过；无新 JS 测试运行器/依赖。
