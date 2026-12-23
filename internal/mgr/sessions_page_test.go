package mgr

import (
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func getSessionsText(t *testing.T, url string) (string, http.Header, int) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b), resp.Header, resp.StatusCode
}

// sessionsJSBlock returns the source between two markers, so refresh-contract
// assertions stay readable even if unrelated JS changes around the function.
func sessionsJSBlock(t *testing.T, src, from, to string) string {
	t.Helper()
	i := strings.Index(src, from)
	if i < 0 {
		t.Fatalf("sessions.js missing %q", from)
	}
	j := strings.Index(src[i:], to)
	if j < 0 {
		t.Fatalf("sessions.js missing %q after %q", to, from)
	}
	return src[i : i+j]
}

func TestSessionsPageStructureAndRefreshContract(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	text, _, status := getSessionsText(t, ts.URL+"/cloudnet/mgr/sessions")
	if status != http.StatusOK {
		t.Fatalf("sessions page status = %d", status)
	}

	// The pre-existing top filters, node chart and 5-minute bucket table remain.
	for _, want := range []string{
		`id="stat-day"`, `id="stat-hour"`, `id="stat-node"`, `id="session-top-query"`,
		`id="session-nodes"`, `id="session-nodes-chart"`, `id="stat-rows"`, `id="stat-note"`,
		`id="session-top-query" onclick="refreshSessionView()"`,
		`id="sessions-refresh" onclick="refreshAll()"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("sessions page missing %q", want)
		}
	}

	// The merged session list has its own query controls, local refresh, and
	// a horizontally scrolling table wrapper.
	for _, want := range []string{
		`id="session-records"`, `id="session-list-filters"`, `id="session-list-table"`,
		`id="telemetry-q"`, `id="telemetry-since"`, `id="telemetry-until"`, `id="telemetry-limit"`,
		`id="session-list-query" onclick="querySessionList()"`,
		`id="session-list-refresh" onclick="querySessionList()"`,
		`class="table-wrap session-list-wrap"`, `id="telemetry-rows"`,
		"会话 ID", "开始时间", "耗时", "协议", "外部来源", "入口网关", "目标节点",
		"服务/端口", "经过节点", "入向包/字节", "出向包/字节",
		`id="session-inspector"`, `id="session-inspector-title"`, `id="session-inspector-body"`,
		`/cloudnet/mgr/assets/sessions.js`, `/cloudnet/mgr/assets/api.js`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("sessions page missing %q", want)
		}
	}

	// No old flat telemetry table / old detail panel / old top-level refresh.
	for _, unwanted := range []string{"逐会话详情", "session-detail", "refreshTelemetry", "外→服务 TP50/90/99"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("sessions page still contains %q", unwanted)
		}
	}
}

func TestSessionsAssetServesMergedSessionUI(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	src, header, status := getSessionsText(t, ts.URL+"/cloudnet/mgr/assets/sessions.js")
	if status != http.StatusOK {
		t.Fatalf("sessions.js status = %d", status)
	}
	if ct := header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("sessions.js Content-Type = %q", ct)
	}
	if header.Get("Cache-Control") != "no-cache" {
		t.Errorf("sessions.js Cache-Control = %q", header.Get("Cache-Control"))
	}
	for _, want := range []string{
		"mgrAPI('sessions/list'", "mgrAPI('sessions/get'",
		"mgrAPI('sessions/nodes'", "mgrAPI('sessions/stat'",
		"in_present", "out_present", "records", "samples", "MAX_SAMPLES = 720",
		"data-stability-metric", "stability-svg", "setStabilityMetric",
		"无 ' + dir + ' 记录", "每 5 秒采样，数值为该区间增量；超过 1 小时的样本只保留最近 720 个点",
		"Entry gateway", "Inbound", "Outbound", "Traffic stability",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("sessions.js missing %q", want)
		}
	}

	// Top query refreshes stats + node chart only; list query only collapses
	// detail and reloads the list; header refresh loads all three and keeps a
	// selected session's detail refreshed.
	top := sessionsJSBlock(t, src, "function refreshSessionView", "\nfunction loadHours")
	if !strings.Contains(top, "refreshStats()") || !strings.Contains(top, "refreshSessionNodes()") {
		t.Error("top query does not refresh stats and node chart")
	}
	if strings.Contains(top, "refreshSessionList") || strings.Contains(top, "refreshAll") {
		t.Error("top query must not refresh the session list")
	}
	listQuery := sessionsJSBlock(t, src, "function querySessionList", "\n// ---- detail ----")
	if !strings.Contains(listQuery, "closeSessionDetail()") || !strings.Contains(listQuery, "refreshSessionList(false)") {
		t.Error("list-local query must collapse detail and refresh only the list")
	}
	listRefresh := sessionsJSBlock(t, src, "async function refreshSessionList", "\nfunction querySessionList")
	if !strings.Contains(listRefresh, "if (preserveSelection && state.selected)") ||
		!strings.Contains(listRefresh, "closeSessionDetail()") ||
		!strings.Contains(listRefresh, "loadSessionDetail(state.selected, true)") {
		t.Error("list refresh must preserve/revalidate the selected session and close it when gone")
	}
	if strings.Contains(listRefresh, "refreshStats") || strings.Contains(listRefresh, "refreshSessionNodes") {
		t.Error("list refresh must not refresh stats or node chart")
	}
	all := sessionsJSBlock(t, src, "async function refreshAll", "\n// ---- wiring")
	for _, want := range []string{"refreshStats()", "refreshSessionNodes()", "refreshSessionList(true)"} {
		if !strings.Contains(all, want) {
			t.Errorf("header refresh missing %q", want)
		}
	}
}

func TestSessionsAssetSyntaxAndPureHelpers(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; skipping JS syntax/helper check")
	}
	_, ts := testServer(t)
	defer ts.Close()
	src, _, status := getSessionsText(t, ts.URL+"/cloudnet/mgr/assets/sessions.js")
	if status != http.StatusOK {
		t.Fatalf("sessions.js status = %d", status)
	}
	dir := t.TempDir()
	asset := filepath.Join(dir, "sessions.js")
	if err := os.WriteFile(asset, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	check := exec.Command(node, "--check", asset)
	if out, err := check.CombinedOutput(); err != nil {
		t.Fatalf("node --check failed: %v\n%s", err, out)
	}

	runner := filepath.Join(dir, "helpers.js")
	script := `
const assert = require('node:assert');
const ui = require(process.argv[2]);
assert.strictEqual(ui.countText(false, 999, 999), '—');
assert.strictEqual(ui.countText(true, 0, 0), '0 / 0');
assert.strictEqual(ui.countText(true, 12, 1536), '12 / 1.5 KB');
assert.strictEqual(ui.pathText([1, 2, 3], {1: 'entry', 2: 'gw', 3: 'target'}), 'entry → gw → target');
assert.strictEqual(ui.pathText([], {}), '—');
assert.strictEqual(ui.nodeLabel(0, {0: 'zero'}), '—');
assert.strictEqual(ui.nodeLabel(4, {}), '4');
assert.strictEqual(ui.capPortText('fetch', 443), 'fetch:443');
assert.strictEqual(ui.capPortText('', 0), '—');
const many = Array.from({length: 900}, (_, i) => ({at: 900 - i, packets: i, bytes: i * 2}));
const capped = ui.capSamples(many, 720);
assert.strictEqual(capped.length, 720);
assert.strictEqual(capped[0].at, 181);
assert.strictEqual(capped[719].at, 900);
const byBytes = ui.chartGeometry([{at: 0, packets: 3, bytes: 1000}, {at: 5, packets: 9, bytes: 500}], 'bytes');
assert.strictEqual(byBytes.count, 2);
assert.strictEqual(byBytes.maxValue, 1000);
assert.strictEqual(byBytes.yMax, 1000);
assert.ok(byBytes.points.every(p => p.x >= byBytes.plot.left && p.x <= byBytes.plot.right));
assert.ok(byBytes.points.every(p => p.y >= byBytes.plot.top && p.y <= byBytes.plot.bottom));
const byPackets = ui.chartGeometry([{at: 0, packets: 7, bytes: 1000}], 'packets');
assert.strictEqual(byPackets.maxValue, 7);
assert.strictEqual(byPackets.points[0].value, 7);
console.log('ok');
`
	if err := os.WriteFile(runner, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, runner, asset)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sessions helper checks failed: %v\n%s", err, out)
	}
}

func TestSessionsPageEnglishStaticStrings(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	text, _, status := getSessionsText(t, ts.URL+"/cloudnet/mgr/sessions?lang=en")
	if status != http.StatusOK {
		t.Fatalf("English sessions page status = %d", status)
	}
	for _, want := range []string{
		"Session statistics", "Session records", "Session ID / protocol", "Entry gateway",
		"Target node", "In packets / bytes", "Out packets / bytes", "Session detail",
		`lang="en"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("English sessions page missing %q", want)
		}
	}
	for _, unwanted := range []string{
		"<h2>会话记录</h2>", "入口网关", "入向包/字节", "出向包/字节", "会话 ID / 协议",
	} {
		if strings.Contains(text, unwanted) {
			t.Errorf("English sessions page still contains %q", unwanted)
		}
	}
}
