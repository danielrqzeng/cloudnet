package mgr

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
)

func TestTrafficAggregatesDayAndHour(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	kv := configstore.NewMemoryKV()
	s.SetTraffic(kv, "/cloudnet")
	ctx := context.Background()
	// 2025-12-13 10:00 UTC = 1765620000
	for _, item := range []struct {
		key, value string
	}{
		{"/cloudnet/traffic/300/1765620000/in/200/300", `{"packets":2,"bytes":100}`},
		{"/cloudnet/traffic/300/1765620000/out/300/200", `{"packets":3,"bytes":200}`},
		{"/cloudnet/traffic/300/1765620300/in/200/300", `{"packets":1,"bytes":50}`},
	} {
		if err := kv.Put(ctx, item.key, item.value); err != nil {
			t.Fatal(err)
		}
	}
	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/traffic/query", "", map[string]any{"day": "2025-12-13", "timezone": "UTC"})
	var out trafficResponse
	decodeAPIData(t, resp, &out)
	if out.InBytes != 150 || out.OutBytes != 200 {
		t.Fatalf("totals in=%d out=%d", out.InBytes, out.OutBytes)
	}
	if len(out.Buckets) != 3 {
		t.Fatalf("buckets=%d", len(out.Buckets))
	}
	if out.Buckets[0].NodeLabel != "proxy300" || out.Buckets[0].FromLabel != "embed200" || out.Buckets[0].ToLabel != "proxy300" {
		t.Fatalf("labels = %+v", out.Buckets[0])
	}
	if out.Hours[10].InBytes != 150 || out.Hours[10].OutBytes != 200 {
		t.Fatalf("hour 10 = %+v", out.Hours[10])
	}
	resp2 := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/traffic/query", "", map[string]any{"day": "2025-12-13", "hour": 10, "timezone": "UTC"})
	var hourOut trafficResponse
	decodeAPIData(t, resp2, &hourOut)
	if hourOut.Hour == nil || *hourOut.Hour != 10 || len(hourOut.Buckets) != 3 {
		t.Fatalf("hour filter = %+v", hourOut)
	}
}

func TestParseTrafficKey(t *testing.T) {
	p, ok := parseTrafficKey("/cloudnet/traffic/300/1765620000/in/200/300")
	if !ok || p.Node != 300 || p.Bucket != 1765620000 || p.From != 200 || p.To != 300 || p.Direction != "in" {
		t.Fatalf("got %+v ok=%v", p, ok)
	}
	if _, ok := parseTrafficKey("/cloudnet/nodes/1"); ok {
		t.Fatal("unexpected parse")
	}
}

func trafficPageAssets(t *testing.T) (string, string) {
	t.Helper()
	_, ts := testServer(t)
	t.Cleanup(ts.Close)
	resp, err := http.Get(ts.URL + "/cloudnet/mgr/traffic")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	asset, err := http.Get(ts.URL + "/cloudnet/mgr/assets/traffic.js")
	if err != nil {
		t.Fatal(err)
	}
	defer asset.Body.Close()
	if asset.StatusCode != http.StatusOK {
		t.Fatalf("traffic asset status %d", asset.StatusCode)
	}
	if ct := asset.Header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("traffic asset content-type = %q", ct)
	}
	js, err := io.ReadAll(asset.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b), string(js)
}

func compactJS(s string) string {
	return strings.NewReplacer(" ", "", "\n", "", "\t", "", "\r", "").Replace(s)
}

func TestTrafficPageHeatmap(t *testing.T) {
	body, js := trafficPageAssets(t)
	for _, want := range []string{`id="heatmap"`, `class="heat-scroll"`, `id="five-grid"`, `id="drill-title"`, `5 分钟桶`, `总量`, `/cloudnet/mgr/assets/traffic.js?v=1`} {
		if !strings.Contains(body, want) {
			t.Fatalf("traffic page missing %q", want)
		}
	}
	compact := compactJS(js)
	for _, want := range []string{"nowParts", "selDay=end;selHour=nowParts().hour", "selDay===todayInTZ()&&selHour===now.hour"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("traffic page missing current-time default %q", want)
		}
	}
}

func TestTrafficPageNodeCharts(t *testing.T) {
	body, js := trafficPageAssets(t)
	for _, want := range []string{
		`id="node-traffic"`, `id="node-traffic-bytes"`, `id="node-traffic-packets"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("traffic page missing %q", want)
		}
	}
	for _, want := range []string{
		"renderNodeTraffic", "loadNodeNames", "mgrAPI('nodes/list'", "selSlot",
		"node-traffic-empty", "node-traffic-error", "nodeTrafficRows", "selectFlowNode",
	} {
		if !strings.Contains(js, want) && !strings.Contains(body, want) {
			t.Fatalf("traffic page missing %q", want)
		}
	}
	compact := compactJS(js)
	if !strings.Contains(compact, "renderNodeTraffic();") ||
		!strings.Contains(compact, "renderFive(slots);renderDetail(slots);renderNodeTraffic();renderMatrix();") ||
		strings.Contains(compact, "renderHeatmap();if(selDay&&selHour!==null)loadHour();") {
		t.Fatalf("traffic page missing render hook or has metric reset")
	}
	// 点节点柱图一行应选中节点流向面板节点并重新加载它（而非改 5 分钟桶/hours）。
	if !strings.Contains(compact, "node-traffic-row") || !strings.Contains(compact, "selectFlowNode(r.id)") {
		t.Fatalf("node-traffic bars are not clickable node-flow selectors")
	}
}

func TestTrafficPageMatrix(t *testing.T) {
	body, js := trafficPageAssets(t)
	for _, want := range []string{
		`id="traffic-matrix"`, `id="matrix-body"`, `id="matrix-node"`, `id="matrix-scroll"`,
		`data-matrix-metric="bytes"`, `data-matrix-metric="packets"`, "流向矩阵", "包量",
		`<option value="">全部节点</option>`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("traffic page missing matrix markup %q", want)
		}
	}
	// C 矩阵必须在 5 分钟桶按钮之下、节点流量柱图之上。
	iFive := strings.Index(body, `id="five-grid"`)
	iMatrix := strings.Index(body, `id="traffic-matrix"`)
	iBars := strings.Index(body, `id="node-traffic"`)
	if iFive < 0 || iMatrix < 0 || iBars < 0 || !(iFive < iMatrix && iMatrix < iBars) {
		t.Fatalf("matrix must sit below the 5-minute buckets and above node-traffic bars (five=%d matrix=%d bars=%d)", iFive, iMatrix, iBars)
	}
	for _, want := range []string{
		"__trafficMatrix", "buildMatrix", "topFlows", "matrixNodeFilter", "slotIndex",
		"matrixMetric", "matrix-row-btn", "matrix-cell", "matrix-empty", "matrix-error",
		"topFlows(points", "direction !== 'out'",
		"matrixNodes(hourData.buckets",
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("traffic matrix script missing %q", want)
		}
	}
	compact := compactJS(js)
	if !strings.Contains(compact, "if(!p||p.direction!=='out')continue;") ||
		!strings.Contains(compact, "if(!(from>0)||!(to>0))continue;") {
		t.Fatalf("matrix must only aggregate canonical out rows with from/to > 0")
	}
	if !strings.Contains(compact, "该小时没有流向流量") {
		t.Fatalf("matrix missing empty-hour guidance")
	}
	if !strings.Contains(compact, "setSlot(slot){selSlot=slot;renderFive(slots);renderDetail(slots);renderNodeTraffic();renderMatrix();}") {
		t.Fatalf("matrix cell click must select the 5-minute bucket and re-render bucket, detail, node bars, matrix")
	}
	// 矩阵指标切换与节点筛选只能重渲染矩阵，不能重新请求小时数据。
	for _, anchor := range []string{"matrixMetric=b.dataset.matrixMetric", "matrixNodeFilter=ev.target.value"} {
		i := strings.Index(compact, anchor)
		if i < 0 {
			t.Fatalf("matrix handler missing %q", anchor)
		}
		window := compact[i:]
		if len(window) > 320 {
			window = window[:320]
		}
		if !strings.Contains(window, "renderMatrix()") || strings.Contains(window, "loadHour(") || strings.Contains(window, "getJSON(") {
			t.Fatalf("matrix handler %q must re-render without refetching hour: %s", anchor, window)
		}
	}
	if strings.Contains(body, "/api/v1/") {
		t.Fatalf("traffic page HTML still contains a legacy API path")
	}
}

func TestTrafficPageFlowPanelMoved(t *testing.T) {
	body, js := trafficPageAssets(t)
	for _, want := range []string{
		`id="flow-node"`, `id="flow-range"`, `id="flow-chart"`, `id="flow-window-label"`, `id="flow-scope"`,
		`value="5m"`, `value="1h" selected`, `value="hour"`, `value="day"`,
		"最近 5 分钟", "最近 1 小时", "当前小时", "当天", "选择节点查看入站/出站流量",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("traffic page missing moved node-flow panel content %q", want)
		}
	}
	for _, want := range []string{
		"mgrAPI('traffic/flow'", "node: flowNode", "window: flowRange", "timezone: TZ", "loadFlow", "renderFlowNodeOptions",
		"flowRange", "flowRequest", "flow-empty", "flow-error", "flow-no-data", "renderTrafficFlow",
		"flow-svg", "flow-window-label",
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("traffic flow panel script missing %q", want)
		}
	}
	compact := compactJS(js)
	if !strings.Contains(compact, "flowRange=ev.target.value") {
		t.Fatalf("flow panel must keep its own window selector")
	}
	if !strings.Contains(compact, "flowNode=ev.target.value?Number(ev.target.value):null") {
		t.Fatalf("flow panel must have a node selector")
	}
}

// 用 node 直接验证 window.__trafficMatrix 的纯函数行为（Go 测试里没有 JS runner）。
func TestTrafficMatrixJSHelpers(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available")
	}
	assetPath, err := filepath.Abs(filepath.Join("assets", "traffic.js"))
	if err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(t.TempDir(), "matrix_check.js")
	if err := os.WriteFile(scriptPath, []byte(matrixTestScript), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("node", scriptPath, assetPath).CombinedOutput()
	if err != nil {
		t.Fatalf("node traffic matrix check failed: %v\n%s", err, out)
	}
}

const matrixTestScript = `
const assert = require('node:assert/strict');
const m = require(process.argv[2]);
const start = (min) => '2026-12-20T10:' + String(min).padStart(2, '0') + ':00';
const out = (from, to, bytes, packets, min) => ({ direction: 'out', from, to, bytes, packets, start: start(min) });
const inn = (from, to, bytes, packets, min) => ({ direction: 'in', from, to, bytes, packets, start: start(min) });
const pts = [
  out(1, 2, 100, 10, 0),
  inn(1, 2, 100, 10, 0),   // target-side observation of the same hop: must not be added
  out(1, 2, 50, 5, 5),
  out(1, 3, 100, 1, 0),
  out(2, 1, 70, 30, 35),
  out(3, 4, 20, 20, 15),
  out(1, 0, 999, 999, 0),
  out(0, 2, 888, 888, 0),
  inn(4, 5, 777, 777, 0),
];
assert.equal(m.slotIndex(pts[0]), 0);
assert.equal(m.slotIndex({ start: '2026-12-20T10:59:59' }), 11);
assert.equal(m.canonicalOutPoints(pts).length, 5);
assert.deepEqual(m.matrixNodes(pts), [1, 2, 3, 4]);

let b = m.buildMatrix(pts, 'bytes', '');
assert.deepEqual(b.cols.map(c => c.key), ['1>2', '1>3', '2>1', '3>4']);
assert.equal(b.cols[0].bytes, 150, 'in-side duplicate must not be summed');
assert.equal(b.cols[0].packets, 15);
assert.equal(b.slots[0].get('1>2'), 100);
assert.equal(b.slots[1].get('1>2'), 50);
assert.equal(b.slots[7].get('2>1'), 70);
assert.equal(b.max, 100);
assert.equal(b.slots[2].get('1>2'), undefined, 'empty bucket stays zero');

b = m.buildMatrix(pts, 'packets', '');
assert.deepEqual(b.cols.map(c => c.key), ['2>1', '3>4', '1>2', '1>3']);
assert.equal(b.slots[7].get('2>1'), 30);

b = m.buildMatrix(pts, 'bytes', 1);
assert.deepEqual(b.cols.map(c => c.key), ['1>2', '1>3', '2>1']);
assert.equal(b.slots[0].get('1>3'), 100);
assert.equal(b.slots[0].get('3>4'), undefined);

const tie = [out(10, 11, 100, 1, 0), out(2, 3, 100, 1, 0), out(4, 5, 100, 1, 0)];
assert.deepEqual(m.topFlows(tie, 'bytes', '').map(c => c.key), ['2>3', '4>5', '10>11']);

const many = [];
for (let i = 0; i < 12; i++) many.push(out(1, i + 2, 100 - i, i, 0));
const top = m.topFlows(many, 'bytes', '');
assert.equal(top.length, 8);
assert.equal(top[7].key, '1>9');
const mb = m.buildMatrix(many, 'bytes', '');
assert.equal(mb.cols.length, 8);
assert.equal(mb.slots[0].get('1>2'), 100);
assert.equal(mb.slots[0].size, 8);
`
