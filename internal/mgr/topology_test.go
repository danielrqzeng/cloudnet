package mgr

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func TestTopologyRoleTable(t *testing.T) {
	cases := []struct {
		name        string
		node        model.NodeRegistration
		wantRole    topologyRole
		wantService bool
	}{
		{"proxy", model.NodeRegistration{Index: 300, Type: "proxy"}, roleProxy, false},
		{"embed-listen", model.NodeRegistration{Index: 1, Type: "embed", Service: []types.ServiceCapability{{ID: "a", Mode: types.ServiceModeListen}}}, roleGateway, true},
		{"embed-omitted-mode", model.NodeRegistration{Index: 2, Type: "embed", Service: []types.ServiceCapability{{ID: "a"}}}, roleGateway, true},
		{"embed-capability", model.NodeRegistration{Index: 3, Type: "embed", Service: []types.ServiceCapability{{ID: "a", Mode: types.ServiceModeCapability}}}, roleService, true},
		{"embed-dual", model.NodeRegistration{Index: 4, Type: "embed", Service: []types.ServiceCapability{{ID: "a", Mode: types.ServiceModeCapability}, {ID: "b", Mode: types.ServiceModeListen}}}, roleGateway, true},
		{"embed-access-only", model.NodeRegistration{Index: 5, Type: "embed", Access: []types.AccessCapability{{Protocol: "tcp"}}}, roleHidden, false},
		{"embed-plain", model.NodeRegistration{Index: 6, Type: "embed"}, roleHidden, false},
		{"mgr", model.NodeRegistration{Index: 400, Type: "mgr"}, roleHidden, false},
		{"unknown", model.NodeRegistration{Index: 900, Type: "other"}, roleHidden, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			role, cap := topologyRoleOf(tc.node)
			if role != tc.wantRole || cap != tc.wantService {
				t.Fatalf("role=%v service=%v, want role=%v service=%v", role, cap, tc.wantRole, tc.wantService)
			}
		})
	}
}

func TestTopologyEdgesAndMermaid(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()

	kv := configstore.NewMemoryKV()
	s.SetTopology(kv, "/cloudnet")
	ctx := context.Background()
	for _, n := range []model.NodeRegistration{
		{ID: "proxy-a", Index: 300, Type: "proxy"},
		{ID: "embed-a", Index: 1, Type: "embed", Service: []types.ServiceCapability{{ID: "web"}}},
	} {
		if err := s.store.PutNode(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	for key, raw := range map[string]string{
		"/cloudnet/topology/matrix/1/300": `{"from":1,"to":300,"rtt_ms":1.5,"loss":0.01,"jitter":0.2,"cost":0,"updated":1}`,
		"/cloudnet/topology/matrix/300/1": `{"from":300,"to":1,"rtt_ms":2.5,"loss":0,"jitter":0,"cost":0,"updated":1}`,
	} {
		if err := kv.Put(ctx, key, raw); err != nil {
			t.Fatal(err)
		}
	}

	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/topology/get", "", nil)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("status %d", resp.StatusCode)
	}
	var out topologySnapshot
	decodeAPIData(t, resp, &out)
	if len(out.Nodes) != 2 {
		t.Fatalf("nodes = %d, want 2", len(out.Nodes))
	}
	if len(out.Edges) != 2 {
		t.Fatalf("edges = %d, want 2", len(out.Edges))
	}
	if out.Edges[0].From != 1 || out.Edges[0].To != 300 {
		t.Fatalf("first edge = %+v", out.Edges[0])
	}
	for _, want := range []string{"graph LR", "subgraph g_gateway", "subgraph g_proxy", "n1 -->|", "n300 -->|", "n1[\"1\"]", "n300[\"300\"]", "linkStyle 0", "linkStyle 1", "class n1 embed", "class n300 proxy", "class n1 gateway", "g_proxy ~~~ g_gateway"} {
		if !strings.Contains(out.Markdown, want) {
			t.Fatalf("markdown missing %q:\n%s", want, out.Markdown)
		}
	}

	md := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/topology/markdown", "", nil)
	if ct := md.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type = %q", ct)
	}
	var mdOut struct {
		Markdown string `json:"markdown"`
	}
	decodeAPIData(t, md, &mdOut)
	if mdOut.Markdown == "" || mdOut.Markdown != out.Markdown {
		t.Fatalf("markdown response mismatch: %d bytes", len(mdOut.Markdown))
	}

	page, err := http.Get(ts.URL + "/cloudnet/mgr/topology")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Body.Close()
	body, err := io.ReadAll(page.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"topology.js?v=8", "topologyRole", "fullscreen", "mgrAPI('topology/get'", "api.js", "CloudNet 拓扑", "mgr-nav", "graph-note", "每对节点一条线", "小框", "只画跨层"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("topology page missing %q", want)
		}
	}
	if strings.Contains(string(body), "返回首页") {
		t.Fatalf("topology page still contains duplicate back link")
	}
	for _, gone := range []string{"showSame", "showFailed", "同层链路", "100% 丢包边"} {
		if strings.Contains(string(body), gone) {
			t.Fatalf("topology page still contains %q", gone)
		}
	}

	asset, err := http.Get(ts.URL + "/cloudnet/mgr/assets/topology.js")
	if err != nil {
		t.Fatal(err)
	}
	defer asset.Body.Close()
	if asset.StatusCode != http.StatusOK {
		t.Fatalf("asset status %d", asset.StatusCode)
	}
	if ct := asset.Header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("asset content-type = %q", ct)
	}
	js, err := io.ReadAll(asset.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), "renderTopologyGraph") ||
		!strings.Contains(string(js), "proxyShade") || !strings.Contains(string(js), "同层邻居") ||
		!strings.Contains(string(js), "window.topologyRole") ||
		!strings.Contains(string(js), "embed-服务") || !strings.Contains(string(js), "embed-网关") ||
		!strings.Contains(string(js), "服务·网关") || !strings.Contains(string(js), "capability") ||
		!strings.Contains(string(js), "gateway") {
		t.Fatalf("topology asset missing renderer, proxy shades, or neighbor cards")
	}
	if strings.Contains(string(js), "showSame") || strings.Contains(string(js), `const ORDER = ["embed", "proxy", "mgr", "other"]`) {
		t.Fatalf("topology asset still contains removed layer toggle or old order")
	}
	// 节点流量流向面板已迁到 /traffic：拓扑页既不加载 flow API，也不渲染该面板。
	for _, gone := range []string{"flowPanel", "/api/v1/traffic/flow", "renderTopologyFlow", "topology:select", "flowRange", "flowChart", "loadFlow", "最近 1 小时"} {
		if strings.Contains(string(body), gone) {
			t.Fatalf("topology page still contains moved node-flow content %q", gone)
		}
	}
	for _, gone := range []string{"/api/v1/traffic/flow", "renderTopologyFlow", "topology:select", "formatFlowBytes", "loadFlow", "flowRange"} {
		if strings.Contains(string(js), gone) {
			t.Fatalf("topology.js still contains moved node-flow content %q", gone)
		}
	}
}

func TestTopologyPageHasModeColumns(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/cloudnet/mgr/topology")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	for _, want := range []string{"topologyRole", "topology.js?v=8"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("topology page missing %q", want)
		}
	}
	asset, err := http.Get(ts.URL + "/cloudnet/mgr/assets/topology.js")
	if err != nil {
		t.Fatal(err)
	}
	defer asset.Body.Close()
	js, _ := io.ReadAll(asset.Body)
	for _, want := range []string{"window.topologyRole", "embed-服务", "embed-网关", "服务·网关", "service", "gateway"} {
		if !strings.Contains(string(js), want) {
			t.Fatalf("topology.js missing %q", want)
		}
	}
}

func TestDashboardHasNavigation(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/cloudnet/mgr/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"mgr-nav", `class="page"`, `href="/cloudnet/mgr/config"`, `href="/cloudnet/mgr/nodes"`, `href="/cloudnet/mgr/topology"`, `href="/cloudnet/mgr/traffic"`, `href="/cloudnet/mgr/sessions"`} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("dashboard missing %q", want)
		}
	}
	for _, want := range []string{`id="node-chart"`, `id="traffic-chart"`, `id="session-chart"`, "sessions/stat", "api.js", "renderNodeChart", "renderTrafficChart", "renderSessionChart"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("dashboard missing chart element %q", want)
		}
	}
	order := []string{`data-key="overview"`, `data-key="config"`, `data-key="nodes"`, `data-key="topology"`, `data-key="traffic"`, `data-key="sessions"`}
	last := -1
	for _, key := range order {
		at := strings.Index(string(body), key)
		if at < 0 || at <= last {
			t.Fatalf("dashboard navigation order missing or out of order: %q", key)
		}
		last = at
	}
	if strings.Contains(string(body), "返回首页") || strings.Contains(string(body), "返回概览") {
		t.Fatalf("dashboard still contains duplicated page navigation")
	}
}

func TestSeparatePageSections(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	pages := map[string][]string{
		"/cloudnet/mgr/config":   {"配置", "join-tokens", "config-panel"},
		"/cloudnet/mgr/nodes":    {"节点", "node-rows", "grace_seconds"},
		"/cloudnet/mgr/sessions": {"会话统计", "stat-rows", "stat-day"},
	}
	for path, wants := range pages {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status %d", path, resp.StatusCode)
		}
		body := string(b)
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Fatalf("%s missing %q", path, want)
			}
		}
	}
	for _, path := range []string{"/cloudnet/mgr/config", "/cloudnet/mgr/nodes", "/cloudnet/mgr/sessions"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if strings.Contains(string(b), `id="node-rows"`) && path != "/cloudnet/mgr/nodes" {
			t.Fatalf("%s exposes node table", path)
		}
	}
}

func TestTopologyHidesEdgeOnlyPlainEmbed(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	s.SetTopology(configstore.NewMemoryKV(), "/cloudnet")
	// 200 只通过发布边出现，不在 registry 的 nodes/* 里。
	if err := s.topologyKV.Put(context.Background(), "/cloudnet/topology/matrix/200/300", `{"from":200,"to":300,"rtt_ms":1}`); err != nil {
		t.Fatal(err)
	}
	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/topology/get", "", nil)
	var out topologySnapshot
	decodeAPIData(t, resp, &out)
	for _, n := range out.Nodes {
		if n.Index == 200 {
			t.Fatalf("edge-only plain embed should be hidden: %+v", n)
		}
	}
	if len(out.Edges) != 0 {
		t.Fatalf("edge to hidden embed should be filtered: %+v", out.Edges)
	}
	if strings.Contains(out.Markdown, `n200["200"]`) || strings.Contains(out.Markdown, "g_gateway") || !strings.Contains(out.Markdown, `n300["300"]`) {
		t.Fatalf("hidden embed should be absent while proxy remains:\n%s", out.Markdown)
	}
}

func TestTopologyMermaidGroupsOrder(t *testing.T) {
	got := topologyMermaid([]model.NodeRegistration{
		{ID: "embed-cap", Index: 1, Type: "embed", Service: []types.ServiceCapability{{ID: "web", Mode: types.ServiceModeCapability}}},
		{ID: "proxy-a", Index: 300, Type: "proxy"},
		{ID: "embed-gw", Index: 200, Type: "embed", Service: []types.ServiceCapability{{ID: "web", Mode: types.ServiceModeListen}}},
		{ID: "embed-dual", Index: 201, Type: "embed", Service: []types.ServiceCapability{{ID: "web", Mode: types.ServiceModeCapability}, {ID: "api", Mode: types.ServiceModeListen}}},
		{ID: "mgr-a", Index: 400, Type: "mgr"},
	}, []topologyEdge{
		{From: 1, To: 300, RTTms: 2},
		{From: 200, To: 300, RTTms: 1},
		{From: 300, To: 200, RTTms: 1},
		{From: 1, To: 300, RTTms: 2},
		{From: 201, To: 300, RTTms: 1.5},
	}, time.Unix(0, 0))
	for _, node := range []string{`n200["200"]`, `n300["300"]`, `n1["1"]`, `n201["201"]`} {
		if !strings.Contains(got, node) {
			t.Fatalf("missing ID-only node %s:\n%s", node, got)
		}
	}
	if strings.Contains(got, `n400["400"]`) || strings.Contains(got, "g_mgr") {
		t.Fatalf("mgr must be hidden from topology:\n%s", got)
	}
	for _, group := range []string{"g_service", "g_proxy", "g_gateway"} {
		if !strings.Contains(got, "subgraph "+group) {
			t.Fatalf("missing %s:\n%s", group, got)
		}
	}
	idx := func(s string) int { return strings.Index(got, s) }
	if !(idx("subgraph g_service") < idx("subgraph g_proxy") && idx("subgraph g_proxy") < idx("subgraph g_gateway")) {
		t.Fatalf("groups not ordered service/proxy/gateway:\n%s", got)
	}
	for _, link := range []string{"g_service ~~~ g_proxy", "g_proxy ~~~ g_gateway"} {
		if !strings.Contains(got, link) {
			t.Fatalf("missing group anchor %q:\n%s", link, got)
		}
	}
	for _, want := range []string{"class n1 service;", "class n200 gateway;", "class n201 gateway;", "class n201 service;"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q:\n%s", want, got)
		}
	}
}

func TestTopologyMermaidKeepsBothDirections(t *testing.T) {
	got := topologyMermaid([]model.NodeRegistration{
		{ID: "embed-a", Index: 200, Type: "embed", Service: []types.ServiceCapability{{ID: "web"}}},
		{ID: "proxy-a", Index: 300, Type: "proxy"},
	}, []topologyEdge{
		{From: 200, To: 300, RTTms: 0.75},
		{From: 300, To: 200, RTTms: 0.53},
	}, time.Unix(0, 0))
	for _, want := range []string{
		`n200 -->|0.75ms| n300`,
		`n300 -->|0.53ms| n200`,
		`linkStyle 0 stroke:#d97706`,
		`linkStyle 1 stroke:#1a73e8`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("markdown missing %q:\n%s", want, got)
		}
	}
}

func TestTopologyMarkdownEscapesLabels(t *testing.T) {
	now := time.Unix(0, 0)
	got := topologyMermaid([]model.NodeRegistration{
		{ID: `bad"name|x`, Index: 7, Type: "embed", Service: []types.ServiceCapability{{ID: "web"}}},
		{ID: "proxy-300", Index: 300, Type: "proxy"},
	}, []topologyEdge{
		{From: 7, To: 300, RTTms: 1, Loss: 0},
	}, now)
	if strings.Contains(got, `bad"name`) || strings.Contains(got, "|x]") {
		t.Fatalf("label was not escaped:\n%s", got)
	}
}

func TestTopologyEdgeLabels(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	kv := configstore.NewMemoryKV()
	s.SetTopology(kv, "/cloudnet")
	ctx := context.Background()
	if err := s.store.PutNode(ctx, model.NodeRegistration{ID: "embed-1", Index: 1, Type: "embed", Service: []types.ServiceCapability{{ID: "web"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutNode(ctx, model.NodeRegistration{ID: "proxy-300", Index: 300, Type: "proxy"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutNode(ctx, model.NodeRegistration{ID: "tts", Index: 200, Type: "embed", Service: []types.ServiceCapability{{ID: "web"}}}); err != nil {
		t.Fatal(err)
	}
	for key, raw := range map[string]string{
		"/cloudnet/topology/matrix/1/300":   `{"from":1,"to":300,"rtt_ms":1}`,
		"/cloudnet/topology/matrix/200/300": `{"from":200,"to":300,"rtt_ms":1}`,
	} {
		if err := kv.Put(ctx, key, raw); err != nil {
			t.Fatal(err)
		}
	}
	topoResp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/topology/get", "", nil)
	env := readAPIEnvelope(t, topoResp)
	text := string(env.Data)
	for _, want := range []string{`"from_label":"embed-1"`, `"to_label":"proxy-300"`, `"from_label":"embed-200"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("topology labels missing %s in %s", want, text)
		}
	}
	if strings.Contains(text, "embed-tts") {
		t.Fatalf("topology label used name: %s", text)
	}
	resp, err := http.Get(ts.URL + "/cloudnet/mgr/topology")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	page, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(page), "from_label") || !strings.Contains(string(page), "to_label") || strings.Contains(string(page), "names[e.from]") {
		t.Fatalf("topology table still uses names map")
	}
}
