// CloudNet 会话页：节点会话柱图 + 5 分钟会话桶 + 合并后的会话列表 + 方向详情与稳定性图。
//
// 本文件不依赖任何第三方库。纯展示辅助函数挂在 window.__sessionsUI，便于 Node 下的行为测试。
(function () {
'use strict';

const root = typeof window !== 'undefined' ? window : globalThis;
const TZ = root.__MGR_TZ__ || 'Asia/Shanghai';
const EN = root.__MGR_LANG__ === 'en';
const DASH = '—';
const MAX_SAMPLES = 720;
const SAMPLE_ZH = '每 5 秒采样，数值为该区间增量；超过 1 小时的样本只保留最近 720 个点';
const SAMPLE_EN = 'Sampled every 5 seconds; values are per-interval deltas. For sessions longer than an hour only the most recent 720 points are kept.';
const L = (zh, en) => (EN ? en : zh);
const pad = n => String(n).padStart(2, '0');

// consoleJS defines fmtBytes for pages; keep a local fallback so the pure helpers also run in tests.
const bytesFmt = (typeof fmtBytes === 'function') ? fmtBytes : (n) => {
  n = Number(n || 0);
  return n >= 1e9 ? (n / 1e9).toFixed(2) + ' GB' : n >= 1e6 ? (n / 1e6).toFixed(2) + ' MB' : n >= 1e3 ? (n / 1e3).toFixed(1) + ' KB' : String(n);
};
const intFmt = n => Number(n || 0).toLocaleString('en-US');

// ---- pure helpers ----
function nodeLabel(id, names) {
  if (id === null || id === undefined || id === '' || Number(id) === 0) return DASH;
  const key = String(id);
  return (names && (names[key] !== undefined ? names[key] : names[Number(key)])) || key;
}
function pathText(nodes, names) {
  if (!Array.isArray(nodes) || !nodes.length) return DASH;
  return nodes.map(n => nodeLabel(n, names)).join(' → ');
}
function capPortText(cap, port) {
  cap = cap === null || cap === undefined ? '' : String(cap);
  port = Number(port || 0);
  if (!cap && !port) return DASH;
  if (cap && port) return cap + ':' + port;
  return cap || String(port);
}
function durationText(ms) {
  ms = Number(ms || 0);
  if (!isFinite(ms) || ms < 0) return DASH;
  if (ms < 1000) return Math.round(ms) + ' ms';
  if (ms < 60000) return (ms / 1000).toFixed(1) + ' s';
  const sec = Math.floor(ms / 1000), min = Math.floor(sec / 60), hr = Math.floor(min / 60);
  if (hr > 0) return hr + 'h ' + (min % 60) + 'm';
  return min + 'm ' + (sec % 60) + 's';
}
// A present direction with zero traffic is a real zero; an absent direction is not.
function countText(present, packets, bytes) {
  if (!present) return DASH;
  return String(Number(packets || 0)) + ' / ' + bytesFmt(Number(bytes || 0));
}
function capSamples(samples, max) {
  max = max || MAX_SAMPLES;
  const arr = Array.isArray(samples) ? samples.slice() : [];
  arr.sort((a, b) => Number((a && a.at) || 0) - Number((b && b.at) || 0));
  return arr.slice(-max).map(s => ({ at: Number((s && s.at) || 0), packets: Number((s && s.packets) || 0), bytes: Number((s && s.bytes) || 0) }));
}
function metricValue(sample, metric) {
  return metric === 'packets' ? Number((sample && sample.packets) || 0) : Number((sample && sample.bytes) || 0);
}
function niceMax(v) {
  v = Number(v || 0);
  if (!(v > 0)) return 1;
  const exp = Math.pow(10, Math.floor(Math.log10(v)));
  const f = v / exp;
  const nf = f <= 1 ? 1 : f <= 2 ? 2 : f <= 5 ? 5 : 10;
  return nf * exp;
}
function chartGeometry(samples, metric, width, height) {
  width = width || 640;
  height = height || 220;
  const pts = capSamples(samples, MAX_SAMPLES);
  const padL = 58, padR = 14, padT = 14, padB = 28;
  const plotW = Math.max(1, width - padL - padR);
  const plotH = Math.max(1, height - padT - padB);
  const values = pts.map(s => metricValue(s, metric));
  const rawMax = values.reduce((a, b) => Math.max(a, b), 0);
  const yMax = niceMax(rawMax);
  const n = pts.length;
  const t0 = n ? pts[0].at : 0;
  const t1 = n ? pts[n - 1].at : 0;
  const span = Math.max(1, t1 - t0);
  const xFor = i => (n <= 1 ? padL + plotW / 2 : padL + (plotW * (pts[i].at - t0)) / span);
  const yFor = v => padT + plotH - (plotH * (v / yMax));
  const points = pts.map((s, i) => ({
    x: Number(xFor(i).toFixed(2)), y: Number(yFor(metricValue(s, metric)).toFixed(2)),
    at: s.at, value: metricValue(s, metric), packets: s.packets, bytes: s.bytes,
  }));
  const ticks = [0, 0.25, 0.5, 0.75, 1].map(f => ({ value: yMax * f, y: padT + plotH - plotH * f }));
  return {
    width, height, metric, count: n, t0, t1, yMax, maxValue: rawMax,
    plot: { left: padL, top: padT, right: padL + plotW, bottom: padT + plotH, width: plotW, height: plotH },
    points, ticks,
  };
}

root.__sessionsUI = {
  nodeLabel, pathText, capPortText, durationText, countText, capSamples,
  metricValue, niceMax, chartGeometry, MAX_SAMPLES,
};

// ---- state ----
const state = {
  nodeNames: {},
  listRows: [],
  selected: null,
  detail: null,
  metric: 'bytes',
  listSeq: 0,
  detailSeq: 0,
  autoOpen: null,
};

function nodeName(id) { return nodeLabel(id, state.nodeNames); }

const dtf = new Intl.DateTimeFormat(EN ? 'en-US' : 'zh-CN', { timeZone: TZ, month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false });
const timeDtf = new Intl.DateTimeFormat(EN ? 'en-US' : 'zh-CN', { timeZone: TZ, hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false });
function fmtTime(sec) {
  const n = Number(sec || 0);
  if (!n) return DASH;
  const d = new Date(n * 1000);
  return isNaN(d.getTime()) ? DASH : dtf.format(d);
}
function timeLabel(at) {
  const d = new Date(Number(at || 0) * 1000);
  return isNaN(d.getTime()) ? '' : timeDtf.format(d);
}
function pctText(v) { v = Number(v || 0); return isFinite(v) ? v.toFixed(2) : '0.00'; }
function axisValue(v, metric) { return metric === 'packets' ? intFmt(v) : bytesFmt(v); }

// ---- top section (unchanged contract) ----
const todayInTZ = () => new Intl.DateTimeFormat('en-CA', { timeZone: TZ, year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date());
let sessionNodeRows = [];
function statWindow() {
  const dayEl = document.getElementById('stat-day');
  if (!dayEl.value) dayEl.value = todayInTZ();
  const hourEl = document.getElementById('stat-hour');
  return { day: dayEl.value, hour: hourEl.value };
}
async function refreshSessionNodes() {
  const { day, hour } = statWindow();
  const host = document.getElementById('session-nodes-chart');
  const title = document.getElementById('session-nodes-title');
  const params = { timezone: TZ, day };
  if (hour !== '') params.hour = hour;
  title.textContent = (EN ? 'Node sessions' : '节点会话') + ' · ' + day + (hour !== '' ? ' ' + pad(Number(hour)) + ':00' : '');
  host.innerHTML = '<div class="empty-inline">' + esc(EN ? 'Loading…' : '加载中…') + '</div>';
  try {
    const d = await mgrAPI('sessions/nodes', params);
    const rows = (d.rows || []).filter(r => (Number(r.created || 0) + Number(r.handled || 0)) > 0)
      .sort((a, b) => (Number(b.created || 0) + Number(b.handled || 0)) - (Number(a.created || 0) + Number(a.handled || 0)) || Number(a.node_id) - Number(b.node_id));
    sessionNodeRows = rows;
    if (!rows.length) { host.innerHTML = '<div class="empty-inline">' + esc(EN ? 'No completed sessions in this period' : '该时间段没有已完成会话') + '</div>'; return; }
    const max = Math.max(1, ...rows.map(r => Math.max(Number(r.created || 0), Number(r.handled || 0))));
    host.innerHTML = '';
    for (const r of rows) {
      const row = document.createElement('div'); row.className = 'flow-row';
      const name = document.createElement('span'); name.className = 'flow-name'; name.title = r.node_label || r.node_id; name.textContent = r.node_label || r.node_id;
      const bars = document.createElement('div'); bars.className = 'flow-bars';
      for (const [cls, value, label] of [['flow-bar-in', Number(r.created || 0), EN ? 'created' : '产生'], ['flow-bar-out', Number(r.handled || 0), EN ? 'handled' : '处理']]) {
        const track = document.createElement('div'); track.className = 'flow-track'; track.title = (r.node_label || r.node_id) + ' · ' + label + ' ' + value;
        const bar = document.createElement('div'); bar.className = cls; bar.style.width = (100 * value / max).toFixed(2) + '%'; track.appendChild(bar); bars.appendChild(track);
      }
      const values = document.createElement('span'); values.className = 'flow-values'; values.textContent = Number(r.created || 0) + ' / ' + Number(r.handled || 0);
      row.append(name, bars, values); host.appendChild(row);
    }
  } catch (e) {
    host.innerHTML = '<div class="empty-inline">' + esc(EN ? 'Load failed: ' : '加载失败：') + esc(e) + '</div>';
  }
}
function refreshSessionView() { refreshStats(); refreshSessionNodes(); }
function loadHours() {
  const sel = document.getElementById('stat-hour');
  for (let h = 0; h < 24; h++) { const o = document.createElement('option'); o.value = String(h); o.textContent = pad(h); sel.appendChild(o); }
}
async function loadNodes() {
  const sel = document.getElementById('stat-node');
  try {
    const d = await mgrAPI('nodes/list', {});
    for (const n of (d.nodes || [])) {
      if (n.index !== undefined && n.id) state.nodeNames[String(n.index)] = String(n.id);
      if (!(n.type === 'embed' && n.gateway)) continue;
      const o = document.createElement('option'); o.value = String(n.index); o.textContent = n.id || ('embed-' + n.index); sel.appendChild(o);
    }
  } catch (e) { /* node names are best-effort; numeric IDs remain valid */ }
}
async function refreshStats() {
  const { day, hour } = statWindow();
  const node = document.getElementById('stat-node').value;
  const params = { timezone: TZ, day };
  if (hour !== '') params.hour = hour;
  if (node !== '') params.node = node;
  const tb = document.getElementById('stat-rows');
  try {
    const d = await mgrAPI('sessions/stat', params);
    tb.innerHTML = '';
    for (const r of (d.rows || [])) {
      const tr = document.createElement('tr');
      const t = (r.time || '').slice(11, 16);
      tr.innerHTML = '<td class="mono">' + esc(t) + '</td><td class="mono">' + esc(r.node_label || r.node_id) + '</td><td class="num">' + Number(r.session_created || 0) + '</td><td class="num">' + Number(r.session_closed || 0) + '</td><td class="num">' + Number(r.self_packets || 0) + '</td><td class="num">' + fmtBytes(r.self_bytes) + '</td><td class="num">' + Number(r.external_packets || 0) + '</td><td class="num">' + fmtBytes(r.external_bytes) + '</td>';
      tb.appendChild(tr);
    }
    if (!(d.rows || []).length) tb.innerHTML = '<tr><td colspan="8" class="empty">' + esc(EN ? 'No session buckets in this period' : '该时间段没有会话桶') + '</td></tr>';
    document.getElementById('stat-note').textContent = (EN ? 'Timezone: ' : '时区：') + (d.timezone || TZ) + (EN ? ' · 5-minute buckets by session creation time.' : ' · 按会话创建时间归入 5 分钟桶。');
  } catch (e) {
    tb.innerHTML = '<tr><td colspan="8" class="empty">' + esc(EN ? 'Load failed: ' : '加载失败：') + esc(e) + '</td></tr>';
  }
}

// ---- session list ----
function listParams() {
  const q = document.getElementById('telemetry-q').value.trim();
  const limit = document.getElementById('telemetry-limit').value || '10';
  const data = { limit: Number(limit) || 10 };
  if (q) data.q = q;
  const since = document.getElementById('telemetry-since').value;
  const until = document.getElementById('telemetry-until').value;
  if (since) data.since = String(Math.floor(new Date(since).getTime() / 1000));
  if (until) data.until = String(Math.floor(new Date(until).getTime() / 1000));
  return data;
}
function rowHTML(s) {
  const id = String(s.session_id);
  const selected = state.selected === id;
  const inMissing = !s.in_present, outMissing = !s.out_present;
  const path = pathText(s.nodes, state.nodeNames);
  return '<tr class="session-row' + (selected ? ' selected' : '') + '" data-session-id="' + esc(id) + '" tabindex="0" aria-selected="' + (selected ? 'true' : 'false') + '">' +
    '<td class="mono session-id">' + esc(id) + '</td>' +
    '<td class="mono">' + esc(fmtTime(s.start)) + '</td>' +
    '<td class="mono">' + esc(durationText(s.duration_ms)) + '</td>' +
    '<td>' + esc(s.protocol || DASH) + '</td>' +
    '<td class="mono">' + esc(s.remote || DASH) + '</td>' +
    '<td class="mono">' + esc(nodeName(s.gateway_node_id)) + '</td>' +
    '<td class="mono">' + esc(nodeName(s.target_node_id)) + '</td>' +
    '<td class="mono">' + esc(capPortText(s.capability_id, s.port)) + '</td>' +
    '<td class="mono path-cell" title="' + esc(path) + '">' + esc(path) + '</td>' +
    '<td class="num in-count' + (inMissing ? ' missing' : '') + '">' + esc(countText(s.in_present, s.in_packets, s.in_bytes)) + '</td>' +
    '<td class="num out-count' + (outMissing ? ' missing' : '') + '">' + esc(countText(s.out_present, s.out_packets, s.out_bytes)) + '</td>' +
    '</tr>';
}
function renderSessionRows() {
  const tb = document.getElementById('telemetry-rows');
  if (!state.listRows.length) {
    tb.innerHTML = '<tr class="empty-row"><td colspan="11" class="empty">' + esc(L('该时间段没有会话', 'No sessions in this period')) + '</td></tr>';
    return;
  }
  tb.innerHTML = state.listRows.map(rowHTML).join('');
}
function markSelectedRow() {
  document.querySelectorAll('#telemetry-rows tr[data-session-id]').forEach(tr => {
    const on = tr.dataset.sessionId === state.selected;
    tr.classList.toggle('selected', on);
    tr.setAttribute('aria-selected', on ? 'true' : 'false');
  });
}

async function refreshSessionList(preserveSelection) {
  const seq = ++state.listSeq;
  const tbody = document.getElementById('telemetry-rows');
  tbody.innerHTML = '<tr class="list-loading"><td colspan="11" class="empty">' + esc(L('加载中…', 'Loading…')) + '</td></tr>';
  let rows;
  try {
    const d = await mgrAPI('sessions/list', listParams());
    if (seq !== state.listSeq) return false;
    rows = Array.isArray(d.sessions) ? d.sessions : [];
  } catch (e) {
    if (seq !== state.listSeq) return false;
    state.listRows = [];
    tbody.innerHTML = '<tr class="list-error"><td colspan="11" class="empty" role="alert">' + esc(L('加载失败：', 'Load failed: ')) + esc((e && e.message) || String(e)) + '</td></tr>';
    return false;
  }
  state.listRows = rows;
  renderSessionRows();
  if (preserveSelection && state.selected) {
    const stillThere = rows.some(r => String(r.session_id) === state.selected);
    if (!stillThere) closeSessionDetail();
    else await loadSessionDetail(state.selected, true);
  }
  if (state.autoOpen) {
    const id = state.autoOpen;
    state.autoOpen = null;
    if (rows.some(r => String(r.session_id) === id) && state.selected !== id) selectSession(id);
  }
  return true;
}

function querySessionList() {
  closeSessionDetail();
  return refreshSessionList(false);
}

// ---- detail ----
function showDetailLoading() {
  document.getElementById('session-inspector-body').innerHTML = '<div class="empty-inline detail-loading" role="status">' + esc(L('加载中…', 'Loading…')) + '</div>';
}
function showDetailError(e) {
  document.getElementById('session-inspector-body').innerHTML = '<div class="empty-inline detail-error" role="alert">' + esc(L('详情加载失败：', 'Detail load failed: ')) + esc((e && e.message) || String(e)) + '</div>';
}
function closeSessionDetail() {
  state.selected = null;
  state.detail = null;
  state.detailSeq++;
  const host = document.getElementById('session-inspector');
  if (host) host.hidden = true;
  const body = document.getElementById('session-inspector-body');
  if (body) body.innerHTML = '';
  markSelectedRow();
}
function selectSession(id) {
  state.selected = String(id);
  state.detail = null;
  markSelectedRow();
  document.getElementById('session-inspector').hidden = false;
  showDetailLoading();
  return loadSessionDetail(state.selected, false);
}
function toggleSession(id) {
  id = String(id);
  if (state.selected === id) { closeSessionDetail(); return Promise.resolve(false); }
  return selectSession(id);
}
async function loadSessionDetail(id, keep) {
  const seq = ++state.detailSeq;
  document.getElementById('session-inspector').hidden = false;
  if (!keep || !state.detail) showDetailLoading();
  try {
    const d = await mgrAPI('sessions/get', { session_id: String(id) });
    if (seq !== state.detailSeq || state.selected !== String(id)) return;
    state.detail = d;
    renderSessionDetail(d);
  } catch (e) {
    if (seq !== state.detailSeq || state.selected !== String(id)) return;
    state.detail = null;
    showDetailError(e);
  }
}
function setStabilityMetric(metric) {
  if (metric !== 'bytes' && metric !== 'packets') return;
  state.metric = metric;
  if (state.detail && state.selected) {
    renderSessionDetail(state.detail);
    const btn = document.querySelector('#session-inspector [data-stability-metric="' + metric + '"]');
    if (btn) btn.focus();
  }
}

function chartHTML(samples, dir, metric) {
  const g = chartGeometry(samples, metric, 640, 220);
  const color = dir === 'in' ? '#1b6c80' : '#c4884a';
  const dirLabel = dir === 'in' ? L('入向', 'Inbound') : L('出向', 'Outbound');
  const metricLabel = metric === 'bytes' ? L('字节', 'Bytes') : L('包量', 'Packets');
  const out = [];
  out.push('<div class="chart-legend"><span><i style="background:' + color + '"></i>' + esc(dirLabel + ' · ' + metricLabel) + '</span><span class="chart-max">' + esc(L('最大值', 'Max') + ' ' + axisValue(g.yMax, metric)) + '</span></div>');
  out.push('<svg class="stability-svg" viewBox="0 0 ' + g.width + ' ' + g.height + '" role="img" aria-label="' + esc(dirLabel + ' ' + L('流量稳定性', 'traffic stability')) + '">');
  for (const t of g.ticks) {
    out.push('<line class="stability-grid-line" x1="' + g.plot.left + '" y1="' + t.y.toFixed(2) + '" x2="' + g.plot.right + '" y2="' + t.y.toFixed(2) + '"></line>');
    out.push('<text class="stability-axis-label" x="' + (g.plot.left - 8) + '" y="' + (t.y + 4).toFixed(2) + '" text-anchor="end">' + esc(axisValue(t.value, metric)) + '</text>');
  }
  const linePoints = g.points.map(p => p.x + ',' + p.y).join(' ');
  if (g.points.length > 1) out.push('<polyline class="stability-line" fill="none" stroke="' + color + '" stroke-width="1.8" stroke-linejoin="round" stroke-linecap="round" points="' + linePoints + '"></polyline>');
  if (g.points.length <= 240) {
    for (const p of g.points) out.push('<circle class="stability-dot" cx="' + p.x + '" cy="' + p.y + '" r="' + (g.points.length <= 60 ? 2.4 : 1.5) + '" fill="' + color + '"></circle>');
  }
  const idx = [0, Math.floor((g.points.length - 1) / 2), g.points.length - 1].filter((v, i, a) => v >= 0 && a.indexOf(v) === i);
  for (const i of idx) {
    const p = g.points[i];
    const anchor = g.points.length === 1 ? 'middle' : i === 0 ? 'start' : i === g.points.length - 1 ? 'end' : 'middle';
    out.push('<text class="stability-axis-time" x="' + p.x + '" y="' + (g.height - 8) + '" text-anchor="' + anchor + '">' + esc(timeLabel(p.at)) + '</text>');
  }
  for (let i = 0; i < g.points.length; i++) {
    const p = g.points[i];
    let x0 = i === 0 ? g.plot.left : (g.points[i - 1].x + p.x) / 2;
    let x1 = i === g.points.length - 1 ? g.plot.right : (p.x + g.points[i + 1].x) / 2;
    if (x1 - x0 < 1) { const mid = (x0 + x1) / 2; x0 = mid - 0.5; x1 = mid + 0.5; }
    const tip = timeLabel(p.at) + ' · ' + L('字节', 'Bytes') + ' ' + intFmt(p.bytes) + ' B · ' + L('包量', 'Packets') + ' ' + intFmt(p.packets);
    out.push('<rect class="stability-hit" x="' + x0.toFixed(2) + '" y="' + g.plot.top + '" width="' + Math.max(0.5, x1 - x0).toFixed(2) + '" height="' + g.plot.height + '" fill="transparent" pointer-events="all"><title>' + esc(tip) + '</title></rect>');
  }
  out.push('</svg>');
  return out.join('');
}

function detailHTML(data) {
  const sum = (data && data.session) || {};
  const recs = data && Array.isArray(data.records) ? data.records : [];
  const inRec = recs.find(r => r && r.direction === 'in');
  const outRec = recs.find(r => r && r.direction === 'out');
  const parts = [];

  parts.push('<div class="detail-block" id="detail-summary">');
  parts.push('<h3 class="detail-h">' + esc(L('会话摘要', 'Session summary')) + '</h3>');
  parts.push('<p class="hint detail-entry-note">' + esc(L('入口节点接受外部连接时生成 SessionID；路径节点与方向记录见下。', 'The entry node generates the SessionID when it accepts the external connection; path nodes and direction records are below.')) + '</p>');
  parts.push('<div class="kv-grid">');
  const kv = (label, value) => parts.push('<div class="kv"><span>' + esc(label) + '</span><b>' + esc(value) + '</b></div>');
  kv(L('会话 ID', 'Session ID'), String(sum.session_id === undefined || sum.session_id === null ? DASH : sum.session_id));
  kv(L('开始', 'Start'), fmtTime(sum.start));
  kv(L('结束', 'End'), fmtTime(sum.end));
  kv(L('耗时', 'Duration'), durationText(sum.duration_ms));
  kv(L('协议', 'Protocol'), sum.protocol || DASH);
  kv(L('外部来源', 'Remote'), sum.remote || DASH);
  kv(L('入口网关', 'Entry gateway'), nodeName(sum.gateway_node_id));
  kv(L('目标节点', 'Target node'), nodeName(sum.target_node_id));
  kv(L('服务/端口', 'Service / port'), capPortText(sum.capability_id, sum.port));
  parts.push('</div></div>');

  parts.push('<div class="detail-block" id="detail-paths">');
  parts.push('<h3 class="detail-h">' + esc(L('经过节点', 'Via nodes')) + '</h3>');
  parts.push('<div class="path-grid">');
  for (const pair of [['in', inRec], ['out', outRec]]) {
    const dir = pair[0], rec = pair[1];
    const label = dir === 'in' ? L('入向', 'Inbound') : L('出向', 'Outbound');
    parts.push('<div class="path-row" id="path-' + dir + '"><span class="dir-badge dir-' + dir + '">' + esc(dir + ' · ' + label) + '</span>');
    if (!rec) parts.push('<span class="path-missing">' + esc(L('无 ' + dir + ' 记录', 'No ' + dir + ' record')) + '</span>');
    else parts.push('<span class="path-nodes mono">' + esc(pathText(rec.nodes, state.nodeNames)) + '</span>');
    parts.push('</div>');
  }
  parts.push('</div></div>');

  parts.push('<div class="detail-block" id="detail-records">');
  parts.push('<h3 class="detail-h">' + esc(L('方向记录', 'Direction records')) + '</h3>');
  parts.push('<div class="table-wrap detail-records-wrap"><table class="detail-records">');
  parts.push('<thead><tr>' +
    '<th>' + esc(L('方向', 'Direction')) + '</th>' +
    '<th>' + esc(L('记录节点', 'Record node')) + '</th>' +
    '<th>' + esc(L('入口节点', 'Entry node')) + '</th>' +
    '<th>' + esc(L('目标节点', 'Target node')) + '</th>' +
    '<th>' + esc(L('开始/结束/耗时', 'Start / end / duration')) + '</th>' +
    '<th class="num">' + esc(L('包量/字节', 'Packets / bytes')) + '</th>' +
    '<th>' + esc(L('延迟 TP50/75/90/99', 'Latency TP50/75/90/99')) + '</th>' +
    '<th class="num">' + esc(L('样本数', 'Samples')) + '</th>' +
    '</tr></thead><tbody>');
  if (!recs.length) parts.push('<tr><td colspan="8" class="empty">' + esc(L('无方向记录', 'No direction records')) + '</td></tr>');
  for (const r of recs) {
    const dir = r.direction === 'out' ? 'out' : 'in';
    const dirLabel = dir === 'in' ? L('入向', 'Inbound') : L('出向', 'Outbound');
    const samples = Array.isArray(r.samples) ? r.samples : [];
    parts.push('<tr class="direction-row direction-' + dir + '" data-direction="' + dir + '">' +
      '<td><span class="dir-badge dir-' + dir + '">' + esc(dir + ' · ' + dirLabel) + '</span></td>' +
      '<td class="mono">' + esc(nodeName(r.node_id)) + '</td>' +
      '<td class="mono">' + esc(nodeName(r.gateway_node_id)) + '</td>' +
      '<td class="mono">' + esc(nodeName(r.target_node_id)) + '</td>' +
      '<td><div class="cell-stack"><span>' + esc(fmtTime(r.start)) + '</span><span>' + esc(fmtTime(r.end)) + '</span><b>' + esc(durationText(r.duration_ms)) + '</b></div></td>' +
      '<td class="num"><div class="cell-stack"><span>' + esc(String(Number(r.packets || 0))) + ' ' + esc(L('包', 'packets')) + '</span><span>' + esc(bytesFmt(r.bytes)) + '</span></div></td>' +
      '<td class="mono" title="TP50 / TP75 / TP90 / TP99 (ms)">' + esc([r.p50, r.p75, r.p90, r.p99].map(pctText).join(' / ')) + '</td>' +
      '<td class="num" title="' + esc(L('按 5 秒采样', 'Sampled every 5 seconds')) + '">' + samples.length + '</td>' +
      '</tr>');
  }
  parts.push('</tbody></table></div></div>');

  parts.push('<div class="detail-block" id="detail-stability">');
  parts.push('<div class="section-head stability-head"><h3 class="detail-h">' + esc(L('流量稳定性', 'Traffic stability')) + '</h3>');
  parts.push('<div class="matrix-seg stability-seg" role="group" aria-label="' + esc(L('稳定性指标', 'Stability metric')) + '">');
  for (const m of ['bytes', 'packets']) {
    const active = state.metric === m;
    parts.push('<button type="button" data-stability-metric="' + m + '" class="' + (active ? 'active' : '') + '" aria-pressed="' + (active ? 'true' : 'false') + '" onclick="setStabilityMetric(\'' + m + '\')">' + esc(m === 'bytes' ? L('字节', 'Bytes') : L('包量', 'Packets')) + '</button>');
  }
  parts.push('</div></div>');
  parts.push('<div class="stability-grid">');
  for (const pair of [['in', inRec], ['out', outRec]]) {
    const dir = pair[0], rec = pair[1];
    parts.push('<section class="stability-card stability-' + dir + '" id="stability-' + dir + '">');
    parts.push('<h4>' + esc((dir === 'in' ? L('入向', 'Inbound') : L('出向', 'Outbound')) + ' ' + dir) + '</h4>');
    if (!rec) {
      parts.push('<div class="stability-empty stability-missing">' + esc(L('无 ' + dir + ' 记录，不显示稳定性图', 'No ' + dir + ' record; no stability chart')) + '</div>');
    } else {
      const samples = capSamples(rec.samples, MAX_SAMPLES);
      if (!samples.length) parts.push('<div class="stability-empty stability-nosamples">' + esc(L('该方向没有采样数据', 'No samples for this direction')) + '</div>');
      else parts.push(chartHTML(samples, dir, state.metric));
    }
    parts.push('</section>');
  }
  parts.push('</div>');
  parts.push('<p class="hint sample-note" id="sample-note">' + esc(L(SAMPLE_ZH, SAMPLE_EN)) + '</p>');
  parts.push('</div>');
  return parts.join('');
}

function renderSessionDetail(data) {
  document.getElementById('session-inspector-body').innerHTML = detailHTML(data);
}

// ---- page refresh ----
async function refreshAll() {
  const btn = document.getElementById('sessions-refresh');
  const status = document.getElementById('sessions-status');
  if (btn) { btn.disabled = true; btn.setAttribute('aria-busy', 'true'); }
  if (status) status.textContent = L('加载中…', 'Loading…');
  try {
    await Promise.all([refreshStats(), refreshSessionNodes(), refreshSessionList(true)]);
  } finally {
    if (btn) { btn.disabled = false; btn.removeAttribute('aria-busy'); }
    if (status) status.textContent = '';
  }
}

// ---- wiring ----
function boot() {
  loadHours();
  loadNodes().then(() => {
    const p = new URLSearchParams(location.search);
    document.getElementById('stat-day').value = p.get('day') || todayInTZ();
    document.getElementById('stat-hour').value = p.get('hour') || '';
    document.getElementById('stat-node').value = p.get('node') || '';
    document.getElementById('telemetry-q').value = p.get('session') || '';
    state.autoOpen = p.get('session') || null;
    document.getElementById('telemetry-q').addEventListener('keydown', e => { if (e.key === 'Enter') querySessionList(); });
    const rows = document.getElementById('telemetry-rows');
    rows.addEventListener('click', e => {
      const tr = e.target.closest('tr[data-session-id]');
      if (tr) toggleSession(tr.dataset.sessionId);
    });
    rows.addEventListener('keydown', e => {
      if (e.key !== 'Enter' && e.key !== ' ') return;
      const tr = e.target.closest('tr[data-session-id]');
      if (!tr) return;
      e.preventDefault();
      toggleSession(tr.dataset.sessionId);
    });
    refreshSessionView();
    refreshSessionList(false);
  });
}

Object.assign(root, {
  refreshSessionView, refreshSessionNodes, refreshStats, refreshSessionList, refreshAll,
  querySessionList, closeSessionDetail, toggleSession, selectSession, setStabilityMetric,
});
if (typeof module !== 'undefined' && module.exports) module.exports = root.__sessionsUI;
if (typeof document !== 'undefined') boot();
})();
