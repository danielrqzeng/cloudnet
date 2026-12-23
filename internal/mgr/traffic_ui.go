package mgr

import "net/http"

const trafficHTML = `<!doctype html>
<html lang="zh">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>CloudNet · Traffic</title>
<style>` + consoleCSS + `
.traffic-head{display:flex;justify-content:space-between;align-items:flex-start;gap:24px;flex-wrap:wrap;margin-bottom:18px}
.seg{display:flex;gap:6px;align-items:center}
.seg button{background:var(--surface);border-color:var(--rule);color:var(--ink);font-weight:500;padding:5px 10px}
.seg button.active{background:var(--accent-soft);border-color:#b9d7dc;color:#14515f;font-weight:600}
.heat-card{background:var(--surface);border:1px solid var(--rule);border-radius:12px;padding:18px;overflow:hidden}
.heat-head{display:flex;justify-content:space-between;gap:16px;align-items:baseline;flex-wrap:wrap;margin-bottom:12px}
.heat-head h2{font-size:15px}
.heat-legend{display:flex;align-items:center;gap:7px;color:var(--muted);font-size:12px}
.heat-legend i{display:inline-block;width:16px;height:8px;border-radius:2px}
.heat-scroll{overflow-x:auto;padding-bottom:4px}
.heatmap{display:grid;grid-template-columns:72px repeat(24,minmax(22px,1fr));gap:4px;min-width:740px;align-items:center}
.heatmap .day-label{font:11px/1.2 var(--mono);color:var(--muted);text-align:right;padding-right:8px;white-space:nowrap}
.heatmap .hour-label{font:10px/1 var(--mono);color:var(--muted);text-align:center;padding-bottom:4px}
.heatmap .cell{height:26px;min-width:22px;border:1px solid transparent;border-radius:4px;background:var(--soft);cursor:pointer;padding:0;font:0/0 arial}
.heatmap .cell:hover{border-color:#1b6c80}
.heatmap .cell.selected{border-color:var(--ink);box-shadow:inset 0 0 0 1px var(--ink)}
.heatmap .cell.empty{background:repeating-linear-gradient(135deg,#f1f3f4 0 3px,#e9edef 3px 6px)}
.heat-note{display:flex;justify-content:space-between;gap:12px;flex-wrap:wrap;color:var(--muted);font-size:12px;margin-top:10px}
.drill{margin-top:22px;background:var(--surface);border:1px solid var(--rule);border-radius:12px;padding:18px}
.drill-head{display:flex;align-items:baseline;justify-content:space-between;gap:12px;flex-wrap:wrap;margin-bottom:12px}
.drill-head h2{font-size:15px}
.five-grid{display:grid;grid-template-columns:repeat(12,minmax(36px,1fr));gap:5px;min-width:690px}
.five-grid button{height:34px;padding:0;border-radius:5px;border:1px solid transparent;background:var(--soft);color:var(--muted);font:10px/1 var(--mono);cursor:pointer}
.five-grid button:hover{border-color:var(--accent)}
.five-grid button.selected{border-color:var(--ink);box-shadow:inset 0 0 0 1px var(--ink);color:var(--ink)}
.five-scroll{overflow-x:auto}
.detail-title{font-size:13px;color:var(--muted);margin:14px 0 8px}
.detail-table{max-height:360px}
.empty-inline{padding:14px 4px;color:var(--muted);font-size:13px}
.matrix{margin-top:18px;border-top:1px solid var(--rule);padding-top:14px}
.matrix-head{display:flex;align-items:baseline;justify-content:space-between;gap:12px;flex-wrap:wrap;margin-bottom:10px}
.matrix-head h3{font-size:14px}
.matrix-controls{display:flex;align-items:center;gap:12px;flex-wrap:wrap}
.matrix-seg{display:inline-flex;gap:4px}
.matrix-seg button{background:var(--surface);border:1px solid var(--rule);color:var(--ink);border-radius:5px;padding:4px 9px;font-size:12px;cursor:pointer}
.matrix-seg button.active{background:var(--accent-soft);border-color:#b9d7dc;color:#14515f;font-weight:600}
.matrix-controls label,.flow-controls label{display:inline-flex;align-items:center;gap:6px;font-size:12px;color:var(--muted)}
.matrix-controls select,.flow-controls select{border:1px solid var(--rule);background:var(--surface);color:var(--ink);border-radius:5px;padding:4px 6px;font-size:12px;max-width:200px}
.matrix-scroll{overflow-x:auto;max-width:100%;padding-bottom:4px}
.matrix-table{width:100%;min-width:640px;border-collapse:separate;border-spacing:3px;table-layout:auto}
.matrix-table th,.matrix-table td{font:11px/1.25 var(--mono);white-space:nowrap;border-bottom:none;text-transform:none;letter-spacing:0}
.matrix-col{text-align:left;color:var(--ink);font-size:11px;font-weight:600;padding:4px 6px;max-width:170px;overflow:hidden;text-overflow:ellipsis;text-transform:none}
.matrix-row-label{text-align:left;padding:0;position:sticky;left:0;background:var(--surface);z-index:1}
.matrix-row-btn{border:0;background:transparent;color:var(--muted);font:11px/1 var(--mono);cursor:pointer;padding:5px 6px;border-radius:4px;width:100%;text-align:left}
.matrix-row-btn:hover{background:var(--soft);color:var(--ink)}
.matrix-row.selected .matrix-row-btn{color:var(--ink);font-weight:700}
.matrix-cell{padding:5px 6px;border-radius:4px;cursor:pointer;color:var(--ink);text-align:right;min-width:52px}
.matrix-cell.zero{color:var(--muted)}
.matrix-cell:hover,.matrix-cell:focus-visible{outline:1px solid #1b6c80;outline-offset:-1px}
.matrix-row.selected .matrix-cell{box-shadow:inset 0 0 0 1px var(--ink)}
.matrix-note{color:var(--muted);font-size:12px;margin-top:8px;line-height:1.5}
.node-flow{margin-top:20px;border-top:1px solid var(--rule);padding-top:14px}
.flow-card-head{display:flex;align-items:baseline;justify-content:space-between;gap:12px;flex-wrap:wrap;margin-bottom:8px}
.flow-card-head h3{font-size:14px}
.flow-controls{display:flex;align-items:center;gap:12px;flex-wrap:wrap}
.flow-card #flow-chart{margin-top:10px;overflow-x:auto;max-width:100%}
.flow-svg{display:block;width:100%;min-width:660px;max-width:100%;height:auto}
.flow-note{color:var(--muted);font-size:12px;margin-top:6px}
.flow-scope{color:var(--muted);font-size:12px;margin-top:8px;line-height:1.6}
.node-traffic-row{cursor:pointer;border-radius:6px}
.node-traffic-row:hover{background:var(--soft)}
.node-traffic-row.is-selected{background:var(--accent-soft);box-shadow:inset 2px 0 0 #1b6c80}
@media(max-width:900px){.traffic-head{margin-bottom:14px}.heat-card,.drill{padding:14px}}
</style>
</head>
<body>
{{NAV}}
<div class="page">
  <header class="traffic-head">
    <div><h1>流量</h1><p class="lede">最近 7 天的逐小时流量。先看热力图，再点某一天的小时查看 5 分钟桶，最后看节点与邻居明细。</p></div>
    <div class="seg" role="group" aria-label="指标">
      <button type="button" data-metric="total" class="active">总量</button>
      <button type="button" data-metric="in">入站</button>
      <button type="button" data-metric="out">出站</button>
    </div>
  </header>
  <div class="kpis">
    <div class="kpi"><b id="k-in">–</b><span>入站字节 · 7 天</span></div>
    <div class="kpi"><b id="k-out">–</b><span>出站字节 · 7 天</span></div>
  </div>
  <section class="heat-card">
    <div class="heat-head">
      <h2>最近 7 天 · 每小时</h2>
      <div class="heat-legend"><span id="metric-label">总量</span><i style="background:#edf4f5"></i><i style="background:#b9d7dc"></i><i style="background:#1b6c80"></i><span>高</span></div>
    </div>
    <div class="heat-scroll"><div class="heatmap" id="heatmap"></div></div>
    <div class="heat-note"><span id="heat-note">按所选时区显示；每格为一天中的 1 小时。</span><span id="heat-tz"></span></div>
  </section>
  <section class="drill" id="drill" hidden>
    <div class="drill-head">
      <h2 id="drill-title">5 分钟桶</h2>
      <span class="hint" id="drill-sub" style="margin:0"></span>
    </div>
    <div class="five-scroll"><div class="five-grid" id="five-grid"></div></div>
    <section class="matrix" id="traffic-matrix">
      <div class="matrix-head">
        <div><h3 id="matrix-title">流向矩阵</h3><span class="hint" id="matrix-sub" style="margin:0"></span></div>
        <div class="matrix-controls">
          <div class="matrix-seg" role="group" aria-label="矩阵指标">
            <button type="button" data-matrix-metric="bytes" class="active">字节</button>
            <button type="button" data-matrix-metric="packets">包量</button>
          </div>
          <label for="matrix-node">节点 <select id="matrix-node"><option value="">全部节点</option></select></label>
        </div>
      </div>
      <div class="matrix-scroll" id="matrix-scroll"><div id="matrix-body"><div class="empty-inline">加载中…</div></div></div>
      <div class="matrix-note" id="matrix-note">整小时 Top 8 有向流向（from→to）；每格只累加源节点 direction=out 的行，一跳不重复计数；当前 5 分钟桶整行高亮。</div>
    </section>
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
    <div class="detail-title" id="detail-title"></div>
    <div class="table-wrap detail-table"><table>
      <thead><tr><th>时间</th><th>方向</th><th>节点</th><th>from → to</th><th class="num">包</th><th class="num">字节</th></tr></thead>
      <tbody id="detail-rows"></tbody>
    </table></div>
    <section class="node-flow" id="node-flow">
      <div class="flow-card-head">
        <h3 id="flow-title">节点流量</h3>
        <span class="hint" id="flow-window-label" style="margin:0"></span>
      </div>
      <div class="flow-controls">
        <label for="flow-node">节点 <select id="flow-node"><option value="">选择节点</option></select></label>
        <label for="flow-range">时间窗 <select id="flow-range">
          <option value="5m">最近 5 分钟</option>
          <option value="1h" selected>最近 1 小时</option>
          <option value="hour">当前小时</option>
          <option value="day">当天</option>
        </select></label>
      </div>
      <div id="flow-chart"><div class="empty" id="flow-empty">选择节点查看入站/出站流量</div></div>
      <div class="flow-scope" id="flow-scope"></div>
    </section>
  </section>
</div>
<script>` + consoleJS + `</script>
<script src="/cloudnet/mgr/assets/traffic.js?v=1"></script>
</body>
</html>`

func (s *Server) trafficUI(w http.ResponseWriter, r *http.Request) {
	s.pageHTML(w, r, trafficHTML, "traffic")
}
