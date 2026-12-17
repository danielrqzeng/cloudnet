package mgr

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/model"
)

func TestTopologyEdgesAndMermaid(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()

	kv := configstore.NewMemoryKV()
	s.SetTopology(kv, "/cloudnet")
	ctx := context.Background()
	for _, n := range []model.NodeRegistration{
		{ID: "proxy-a", Index: 100, Type: "proxy"},
		{ID: "endpoint-a", Index: 1, Type: "endpoint"},
	} {
		if err := s.store.PutNode(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	for key, raw := range map[string]string{
		"/cloudnet/topology/matrix/1/100": `{"from":1,"to":100,"rtt_ms":1.5,"loss":0.01,"jitter":0.2,"cost":0,"updated":1}`,
		"/cloudnet/topology/matrix/100/1": `{"from":100,"to":1,"rtt_ms":2.5,"loss":0,"jitter":0,"cost":0,"updated":1}`,
	} {
		if err := kv.Put(ctx, key, raw); err != nil {
			t.Fatal(err)
		}
	}

	resp, err := http.Get(ts.URL + "/api/v1/topology")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var out topologySnapshot
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Nodes) != 2 {
		t.Fatalf("nodes = %d, want 2", len(out.Nodes))
	}
	if len(out.Edges) != 2 {
		t.Fatalf("edges = %d, want 2", len(out.Edges))
	}
	if out.Edges[0].From != 1 || out.Edges[0].To != 100 {
		t.Fatalf("first edge = %+v", out.Edges[0])
	}
	for _, want := range []string{"graph LR", "subgraph g_proxy", "subgraph g_endpoint", "n1 -->|", "n100 -->|", "n1[\"1\"]", "n100[\"100\"]", "linkStyle 0", "linkStyle 1", "class n1 endpoint", "class n100 proxy", "g_proxy ~~~ g_endpoint"} {
		if !strings.Contains(out.Markdown, want) {
			t.Fatalf("markdown missing %q:\n%s", want, out.Markdown)
		}
	}

	md, err := http.Get(ts.URL + "/api/v1/topology/markdown")
	if err != nil {
		t.Fatal(err)
	}
	defer md.Body.Close()
	if ct := md.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
		t.Fatalf("content-type = %q", ct)
	}

	page, err := http.Get(ts.URL + "/topology")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Body.Close()
	body, err := io.ReadAll(page.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"topology.js", "fullscreen", "/api/v1/topology", "CloudNet 拓扑", "mgr-nav", "graph-note", "每对节点一条线", "小框", "只画跨层", "flowPanel", "/api/v1/traffic/flow", "renderTopologyFlow", "最近 1 小时"} {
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

	asset, err := http.Get(ts.URL + "/assets/topology.js")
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
		!strings.Contains(string(js), "renderTopologyFlow") ||
		!strings.Contains(string(js), "proxyShade") || !strings.Contains(string(js), "同层邻居") {
		t.Fatalf("topology asset missing renderer, proxy shades, or neighbor cards")
	}
	if strings.Contains(string(js), "showSame") {
		t.Fatalf("topology asset still contains removed layer toggle")
	}
}

func TestDashboardHasNavigation(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"mgr-nav", `class="page"`, `href="/config"`, `href="/nodes"`, `href="/topology"`, `href="/traffic"`, `href="/sessions"`} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("dashboard missing %q", want)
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
		"/config":   {"配置", "join-tokens", "config-panel"},
		"/nodes":    {"节点", "node-rows", "grace_seconds"},
		"/sessions": {"会话", "session-rows", "session-detail"},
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
	for _, path := range []string{"/config", "/nodes", "/sessions"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if strings.Contains(string(b), `id="node-rows"`) && path != "/nodes" {
			t.Fatalf("%s exposes node table", path)
		}
	}
}

func TestTopologyInfersEdgeOnlyEmbedNode(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	s.SetTopology(configstore.NewMemoryKV(), "/cloudnet")
	// 200 只通过在 etcd 里发布边出现，不在 registry 的 nodes/* 里。
	if err := s.topologyKV.Put(context.Background(), "/cloudnet/topology/matrix/200/100", `{"from":200,"to":100,"rtt_ms":1}`); err != nil {
		t.Fatal(err)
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
	found := false
	for _, n := range out.Nodes {
		if n.Index == 200 && n.Type == "embed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("edge-only embed node missing: %+v", out.Nodes)
	}
	if !strings.Contains(out.Markdown, `subgraph g_embed`) {
		t.Fatalf("embed group missing:\n%s", out.Markdown)
	}
	if !strings.Contains(out.Markdown, `n200["200"]`) || strings.Contains(out.Markdown, `200 · embed`) {
		t.Fatalf("node should be ID-only:\n%s", out.Markdown)
	}
}

func TestTopologyMermaidGroupsOrder(t *testing.T) {
	got := topologyMermaid([]model.NodeRegistration{
		{ID: "endpoint-a", Index: 1, Type: "endpoint"},
		{ID: "proxy-a", Index: 100, Type: "proxy"},
		{ID: "embed-a", Index: 200, Type: "embed"},
		{ID: "mgr-a", Index: 300, Type: "mgr"},
	}, []topologyEdge{
		{From: 200, To: 100, RTTms: 1},
		{From: 100, To: 200, RTTms: 1},
		{From: 1, To: 100, RTTms: 2},
		{From: 100, To: 1, RTTms: 2},
	}, time.Unix(0, 0))
	for _, node := range []string{`n200["200"]`, `n100["100"]`, `n1["1"]`, `n300["300"]`} {
		if !strings.Contains(got, node) {
			t.Fatalf("missing ID-only node %s:\n%s", node, got)
		}
	}
	for _, group := range []string{"g_embed", "g_proxy", "g_endpoint", "g_mgr"} {
		if !strings.Contains(got, "subgraph "+group) {
			t.Fatalf("missing %s:\n%s", group, got)
		}
	}
	idx := func(s string) int { return strings.Index(got, s) }
	if !(idx("g_embed") < idx("g_proxy") && idx("g_proxy") < idx("g_endpoint") && idx("g_endpoint") < idx("g_mgr")) {
		t.Fatalf("groups not ordered embed/proxy/endpoint/mgr:\n%s", got)
	}
	for _, link := range []string{"g_embed ~~~ g_proxy", "g_proxy ~~~ g_endpoint", "g_endpoint ~~~ g_mgr"} {
		if !strings.Contains(got, link) {
			t.Fatalf("missing group anchor %q:\n%s", link, got)
		}
	}
}

func TestTopologyMermaidKeepsBothDirections(t *testing.T) {
	got := topologyMermaid([]model.NodeRegistration{
		{ID: "embed-a", Index: 200, Type: "embed"},
		{ID: "proxy-a", Index: 100, Type: "proxy"},
	}, []topologyEdge{
		{From: 200, To: 100, RTTms: 0.75},
		{From: 100, To: 200, RTTms: 0.53},
	}, time.Unix(0, 0))
	for _, want := range []string{
		`n200 -->|0.75ms| n100`,
		`n100 -->|0.53ms| n200`,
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
		{ID: `bad"name|x`, Index: 7, Type: "endpoint"},
	}, []topologyEdge{
		{From: 7, To: 100, RTTms: 1, Loss: 0},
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
	if err := s.store.PutNode(ctx, model.NodeRegistration{ID: "endpoint-1", Index: 1, Type: "endpoint"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutNode(ctx, model.NodeRegistration{ID: "proxy-100", Index: 100, Type: "proxy"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutNode(ctx, model.NodeRegistration{ID: "tts", Index: 200, Type: "embed"}); err != nil {
		t.Fatal(err)
	}
	for key, raw := range map[string]string{
		"/cloudnet/topology/matrix/1/100":   `{"from":1,"to":100,"rtt_ms":1}`,
		"/cloudnet/topology/matrix/200/100": `{"from":200,"to":100,"rtt_ms":1}`,
	} {
		if err := kv.Put(ctx, key, raw); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := http.Get(ts.URL + "/api/v1/topology")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	text := string(body)
	for _, want := range []string{`"from_label":"endpoint-1"`, `"to_label":"proxy-100"`, `"from_label":"embed-200"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("topology labels missing %s in %s", want, text)
		}
	}
	if strings.Contains(text, "embed-tts") {
		t.Fatalf("topology label used name: %s", text)
	}
	resp, err = http.Get(ts.URL + "/topology")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	page, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(page), "from_label") || !strings.Contains(string(page), "to_label") || strings.Contains(string(page), "names[e.from]") {
		t.Fatalf("topology table still uses names map")
	}
}
