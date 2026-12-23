// CloudNet 流量页：7 天热力图 → 5 分钟桶 → 流向矩阵（C）→ 节点流量柱图 → 节点流量流向面板。
//
// 这个文件不依赖任何第三方库。纯矩阵计算函数挂在 window.__trafficMatrix，
// 方便浏览器验收和 Node 下的单元验证。
(function () {
'use strict';

const root = typeof window !== 'undefined' ? window : globalThis;
const TZ = (root.__MGR_TZ__) || 'Asia/Shanghai';
const EN = root.__MGR_LANG__ === 'en';
const pad = n => String(n).padStart(2, '0');

function nextDay(day) { const [y, m, d] = day.split('-').map(Number); return new Date(Date.UTC(y, m - 1, d + 1)).toISOString().slice(0, 10); }
function slotRange(day, hour, slot) {
  const start = slot * 5, end = start + 5;
  const startText = day + ' ' + pad(hour) + ':' + pad(start);
  if (end < 60) return startText + '–' + pad(hour) + ':' + pad(end);
  const h = (hour + 1) % 24;
  return startText + '–' + (hour === 23 ? nextDay(day) + ' ' : '') + pad(h) + ':00';
}
function hourRange(day, hour) {
  const end = hour === 23 ? nextDay(day) + ' 00:00' : pad(hour + 1) + ':00';
  return day + ' ' + pad(hour) + ':00–' + end;
}
const hours = Array.from({ length: 24 }, (_, i) => i);
const todayInTZ = () => new Intl.DateTimeFormat('en-CA', { timeZone: TZ, year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date());
const nowParts = () => {
  const out = { hour: 0, minute: 0 };
  for (const part of new Intl.DateTimeFormat('en-GB', { timeZone: TZ, hour: '2-digit', minute: '2-digit', hour12: false }).formatToParts(new Date())) {
    if (part.type === 'hour') out.hour = Number(part.value) % 24;
    if (part.type === 'minute') out.minute = Number(part.value);
  }
  return out;
};
function shiftDay(day, delta) {
  const p = day.split('-').map(Number); const d = new Date(Date.UTC(p[0], p[1] - 1, p[2] + delta));
  return d.getUTCFullYear() + '-' + pad(d.getUTCMonth() + 1) + '-' + pad(d.getUTCDate());
}

// ---- state ----
let data = []; let metric = 'total'; let selDay = null; let selHour = null; let hourData = null; let selSlot = null;
let slots = []; let nodeNames = {}; let knownNodeIDs = []; let hourLoading = false; let hourError = null;
let matrixMetric = 'bytes'; let matrixNodeFilter = '';
let flowNode = null; let flowRange = '1h'; let flowRequest = 0;

const metricValue = (h) => { if (!h) return 0; return metric === 'in' ? (h.in_bytes || 0) : metric === 'out' ? (h.out_bytes || 0) : ((h.in_bytes || 0) + (h.out_bytes || 0)); };
const metricName = () => metric === 'in' ? (EN ? 'Ingress' : '入站') : metric === 'out' ? (EN ? 'Egress' : '出站') : (EN ? 'Total' : '总量');
function heatColor(v, max) {
  if (!v) return 'var(--soft)';
  const r = Math.min(1, Math.sqrt(v / Math.max(max, 1)));
  return 'rgba(27,108,128,' + (0.10 + 0.82 * r).toFixed(3) + ')';
}

function renderHeatmap() {
  const host = document.getElementById('heatmap'); host.innerHTML = '';
  const blank = document.createElement('div'); host.appendChild(blank);
  for (const h of hours) { const d = document.createElement('div'); d.className = 'hour-label'; d.textContent = pad(h); host.appendChild(d); }
  let max = 1; for (const row of data) for (const h of row.hours) max = Math.max(max, metricValue(h));
  for (const row of data) {
    const label = document.createElement('div'); label.className = 'day-label'; label.textContent = row.day.slice(5);
    label.title = row.day; host.appendChild(label);
    for (const h of hours) {
      const v = metricValue(row.hours[h]);
      const b = document.createElement('button'); b.type = 'button'; b.className = 'cell' + (v ? '' : ' empty');
      b.style.background = heatColor(v, max);
      if (selDay === row.day && selHour === h) b.classList.add('selected');
      b.title = row.day + ' ' + pad(h) + ':00 · ' + metricName() + ' ' + fmtBytes(v) + ' · in ' + fmtBytes(row.hours[h].in_bytes) + ' / out ' + fmtBytes(row.hours[h].out_bytes);
      b.setAttribute('aria-label', b.title);
      b.onclick = () => { selDay = row.day; selHour = h; loadHour(); };
      host.appendChild(b);
    }
  }
}

async function loadNodeNames() {
  try {
    const d = await mgrAPI('nodes/list', {});
    nodeNames = {}; knownNodeIDs = [];
    for (const n of (d.nodes || [])) {
      const idx = Number(n && n.index);
      if (!(idx > 0)) continue;
      knownNodeIDs.push(idx);
      if (n.registered === true && n.id) nodeNames[String(idx)] = n.id;
    }
    knownNodeIDs = Array.from(new Set(knownNodeIDs)).sort((a, b) => a - b);
  } catch (e) { nodeNames = {}; knownNodeIDs = []; }
  renderFlowNodeOptions();
}
function nodeName(id) { return nodeNames[String(id)] || String(id); }

// ---- 流向矩阵（C）----
// 只聚合 direction==="out" 的行：一跳的源节点 out 行是唯一计数，in 行是
// 同一跳的目标侧观测，不能相加。from==0 / to==0 的外部观测不进入矩阵。
function slotIndex(p) {
  const min = Number(String((p && p.start) || '').slice(14, 16) || 0);
  return Math.max(0, Math.min(11, Math.floor(min / 5)));
}
function canonicalOutPoints(points) {
  const out = [];
  for (const p of points || []) {
    if (!p || p.direction !== 'out') continue;
    const from = Number(p.from || 0), to = Number(p.to || 0);
    if (!(from > 0) || !(to > 0)) continue;
    out.push(p);
  }
  return out;
}
function matrixNodes(points) {
  const ids = new Set();
  for (const p of canonicalOutPoints(points)) { ids.add(Number(p.from)); ids.add(Number(p.to)); }
  return Array.from(ids).sort((a, b) => a - b);
}
function topFlows(points, m, nodeId) {
  const field = m === 'packets' ? 'packets' : 'bytes';
  const totals = new Map();
  for (const p of canonicalOutPoints(points)) {
    const from = Number(p.from), to = Number(p.to);
    if (nodeId && from !== Number(nodeId) && to !== Number(nodeId)) continue;
    const key = from + '>' + to;
    let t = totals.get(key);
    if (!t) { t = { key: key, from: from, to: to, bytes: 0, packets: 0 }; totals.set(key, t); }
    t.bytes += Number(p.bytes || 0);
    t.packets += Number(p.packets || 0);
  }
  const rows = Array.from(totals.values());
  rows.sort((a, b) => b[field] - a[field] || a.from - b.from || a.to - b.to);
  return rows.slice(0, 8);
}
function buildMatrix(points, m, nodeId) {
  const cols = topFlows(points, m, nodeId);
  const field = m === 'packets' ? 'packets' : 'bytes';
  const byKey = new Map(cols.map(c => [c.key, c]));
  const cells = Array.from({ length: 12 }, () => new Map());
  let max = 0;
  for (const p of canonicalOutPoints(points)) {
    const from = Number(p.from), to = Number(p.to);
    if (nodeId && from !== Number(nodeId) && to !== Number(nodeId)) continue;
    const key = from + '>' + to;
    if (!byKey.has(key)) continue;
    const slot = slotIndex(p);
    const v = Number(p[field] || 0);
    const next = (cells[slot].get(key) || 0) + v;
    cells[slot].set(key, next);
    if (next > max) max = next;
  }
  return { cols: cols, slots: cells, max: max };
}
root.__trafficMatrix = { slotIndex: slotIndex, canonicalOutPoints: canonicalOutPoints, matrixNodes: matrixNodes, topFlows: topFlows, buildMatrix: buildMatrix };

function renderMatrixNodeOptions() {
  const sel = document.getElementById('matrix-node');
  if (!sel) return;
  const ids = hourData ? matrixNodes(hourData.buckets || []) : [];
  if (matrixNodeFilter && !ids.some(id => String(id) === String(matrixNodeFilter))) matrixNodeFilter = '';
  sel.innerHTML = '';
  const all = document.createElement('option'); all.value = ''; all.textContent = EN ? 'All nodes' : '全部节点'; sel.appendChild(all);
  for (const id of ids) {
    const o = document.createElement('option'); o.value = String(id); o.textContent = nodeName(id); sel.appendChild(o);
  }
  sel.value = matrixNodeFilter;
}

function renderMatrix() {
  const host = document.getElementById('matrix-body');
  if (!host) return;
  const sub = document.getElementById('matrix-sub');
  if (sub) {
    sub.textContent = selDay && selHour != null
      ? hourRange(selDay, selHour) + ' · ' + TZ
      : (EN ? 'The whole hour · Top 8 directed flows' : '整小时 · Top 8 有向流向');
  }
  if (hourError) {
    host.innerHTML = '<div class="empty-inline" id="matrix-error">' + (EN ? 'Load failed: ' : '加载失败：') + esc(hourError) + '</div>';
    return;
  }
  if (hourLoading) {
    host.innerHTML = '<div class="empty-inline">' + (EN ? 'Loading…' : '加载中…') + '</div>';
    return;
  }
  if (!hourData || !slots.length) {
    host.innerHTML = '<div class="empty-inline" id="matrix-empty">' + (EN ? 'No directed flows in this hour' : '该小时没有流向流量') + '</div>';
    return;
  }
  const m = buildMatrix(hourData.buckets || [], matrixMetric, matrixNodeFilter ? Number(matrixNodeFilter) : 0);
  if (!m.cols.length) {
    host.innerHTML = '<div class="empty-inline" id="matrix-empty">' + (EN ? 'No directed flows in this hour' : '该小时没有流向流量') + '</div>';
    return;
  }
  const table = document.createElement('table');
  table.className = 'matrix-table'; table.id = 'matrix-table';
  const thead = document.createElement('thead');
  const hr = document.createElement('tr');
  const corner = document.createElement('th'); corner.className = 'matrix-corner'; corner.scope = 'col';
  corner.textContent = EN ? 'Bucket' : '时间';
  hr.appendChild(corner);
  for (const c of m.cols) {
    const th = document.createElement('th'); th.className = 'matrix-col'; th.scope = 'col';
    th.dataset.from = String(c.from); th.dataset.to = String(c.to);
    const label = nodeName(c.from) + '→' + nodeName(c.to);
    th.textContent = label;
    th.title = label + ' · ' + (EN ? 'hour total ' : '整小时 ') + (matrixMetric === 'packets' ? c.packets + (EN ? ' packets' : ' 包') : fmtBytes(c.bytes) + ' (' + c.bytes + ' B)');
    hr.appendChild(th);
  }
  thead.appendChild(hr); table.appendChild(thead);
  const tbody = document.createElement('tbody');
  for (let s = 0; s < 12; s++) {
    const tr = document.createElement('tr');
    tr.className = 'matrix-row' + (s === selSlot ? ' selected' : '');
    tr.dataset.slot = String(s);
    const lh = document.createElement('th'); lh.scope = 'row'; lh.className = 'matrix-row-label';
    const btn = document.createElement('button'); btn.type = 'button'; btn.className = 'matrix-row-btn';
    btn.textContent = pad(selHour) + ':' + pad(s * 5);
    btn.title = (EN ? 'Select bucket ' : '选择 5 分钟桶 ') + pad(selHour) + ':' + pad(s * 5);
    btn.onclick = () => setSlot(s);
    lh.appendChild(btn); tr.appendChild(lh);
    for (const c of m.cols) {
      const v = m.slots[s].get(c.key) || 0;
      const td = document.createElement('td');
      td.className = 'matrix-cell' + (v ? '' : ' zero');
      td.style.background = matrixColor(v, m.max);
      td.dataset.slot = String(s); td.dataset.from = String(c.from); td.dataset.to = String(c.to);
      td.tabIndex = 0; td.setAttribute('role', 'button');
      const flowName = nodeName(c.from) + '→' + nodeName(c.to);
      const shown = matrixMetric === 'packets' ? String(v) : fmtBytes(v);
      td.textContent = shown;
      const full = matrixMetric === 'packets' ? (v + (EN ? ' packets' : ' 包')) : (fmtBytes(v) + ' (' + v + ' B)');
      td.title = pad(selHour) + ':' + pad(s * 5) + ' · ' + flowName + ' · ' + full;
      td.setAttribute('aria-label', td.title);
      td.onclick = () => setSlot(s);
      td.onkeydown = (ev) => { if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); setSlot(s); } };
      tr.appendChild(td);
    }
    tbody.appendChild(tr);
  }
  table.appendChild(tbody);
  host.innerHTML = ''; host.appendChild(table);
}
function matrixColor(v, max) {
  if (!v) return 'var(--soft)';
  const r = Math.min(1, Math.sqrt(v / Math.max(max, 1)));
  return 'rgba(27,108,128,' + (0.10 + 0.82 * r).toFixed(3) + ')';
}

// ---- 节点流量柱图（跟随选中的 5 分钟桶）----
function nodeTrafficRows(slot) {
  const map = new Map();
  for (const p of (slot && slot.points) || []) {
    const id = Number(p.node); if (!id) continue;
    const r = map.get(id) || { id: id, inBytes: 0, outBytes: 0, inPackets: 0, outPackets: 0 };
    if (p.direction === 'in') { r.inBytes += Number(p.bytes || 0); r.inPackets += Number(p.packets || 0); }
    if (p.direction === 'out') { r.outBytes += Number(p.bytes || 0); r.outPackets += Number(p.packets || 0); }
    map.set(id, r);
  }
  return Array.from(map.values())
    .filter(r => (r.inBytes + r.outBytes) > 0 || (r.inPackets + r.outPackets) > 0)
    .sort((a, b) => (b.inBytes + b.outBytes) - (a.inBytes + a.outBytes) || a.id - b.id);
}
function selectFlowNode(id) {
  flowNode = Number(id) || null;
  renderFlowNodeOptions();
  renderNodeTraffic();
  loadFlow();
}
function renderNodeTraffic() {
  const title = document.getElementById('node-traffic-title');
  const bytesHost = document.querySelector('#node-traffic-bytes .node-traffic-body');
  const packetsHost = document.querySelector('#node-traffic-packets .node-traffic-body');
  if (!bytesHost || !packetsHost) return;
  const clear = () => { bytesHost.innerHTML = ''; packetsHost.innerHTML = ''; };
  if (hourError) {
    title.textContent = EN ? 'Node traffic' : '节点流量';
    clear();
    bytesHost.innerHTML = '<div class="empty-inline" id="node-traffic-error">' + (EN ? 'Load failed: ' : '加载失败：') + esc(hourError) + '</div>';
    packetsHost.innerHTML = '<div class="empty-inline">' + (EN ? 'Load failed: ' : '加载失败：') + esc(hourError) + '</div>';
    return;
  }
  const slot = selSlot == null ? null : slots[selSlot];
  title.textContent = (EN ? 'Node traffic' : '节点流量') + (selDay && selHour != null && selSlot != null ? ' · ' + slotRange(selDay, selHour, selSlot) : '');
  if (hourLoading) {
    clear();
    bytesHost.innerHTML = '<div class="empty-inline">' + (EN ? 'Loading…' : '加载中…') + '</div>';
    packetsHost.innerHTML = '<div class="empty-inline">' + (EN ? 'Loading…' : '加载中…') + '</div>';
    return;
  }
  const rows = nodeTrafficRows(slot);
  if (!rows.length) {
    clear();
    bytesHost.innerHTML = '<div class="empty-inline" id="node-traffic-empty">' + (EN ? 'No node traffic in this 5-minute bucket' : '该 5 分钟桶没有节点流量') + '</div>';
    packetsHost.innerHTML = '<div class="empty-inline">' + (EN ? 'No node traffic in this 5-minute bucket' : '该 5 分钟桶没有节点流量') + '</div>';
    return;
  }
  function draw(host, key, packKey, formatter) {
    host.innerHTML = '';
    const max = Math.max(1, ...rows.map(r => Math.max(r[key], r[packKey])));
    for (const r of rows) {
      const row = document.createElement('div');
      row.className = 'flow-row node-traffic-row' + (flowNode === r.id ? ' is-selected' : '');
      row.dataset.node = String(r.id);
      row.setAttribute('role', 'button');
      row.tabIndex = 0;
      row.setAttribute('aria-label', (EN ? 'Show node flow for ' : '查看节点流量流向 ') + nodeName(r.id));
      row.title = (EN ? 'Select ' : '选择 ') + nodeName(r.id) + (EN ? ' for the node flow panel' : ' 查看节点流量流向');
      row.onclick = () => selectFlowNode(r.id);
      row.onkeydown = (ev) => { if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); selectFlowNode(r.id); } };
      const name = document.createElement('span');
      name.className = 'flow-name';
      name.title = nodeName(r.id);
      name.textContent = nodeName(r.id);
      const bars = document.createElement('div');
      bars.className = 'flow-bars';
      for (const [cls, value, label] of [['flow-bar-in', r[key], EN ? 'in' : '入站'], ['flow-bar-out', r[packKey], EN ? 'out' : '出站']]) {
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
  draw(packetsHost, 'inPackets', 'outPackets', v => String(Number(v || 0)));
}

// ---- 节点流量流向面板（从拓扑页迁来，使用自己的时间窗）----
function formatFlowTime(sec) {
  try {
    return new Intl.DateTimeFormat(EN ? 'en-US' : 'zh-CN', { timeZone: TZ, month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }).format(new Date(sec * 1000));
  } catch (e) {
    return new Date(sec * 1000).toISOString().slice(5, 16).replace('T', ' ');
  }
}
function flowLabel() {
  const labels = { '5m': EN ? 'Last 5 minutes' : '最近 5 分钟', '1h': EN ? 'Last 1 hour' : '最近 1 小时', 'hour': EN ? 'Current hour' : '当前小时', 'day': EN ? 'Today' : '当天' };
  return labels[flowRange] || flowRange;
}
function renderFlowNodeOptions() {
  const sel = document.getElementById('flow-node');
  if (!sel) return;
  const ids = new Set(knownNodeIDs);
  const pts = (hourData && hourData.buckets) || [];
  for (const p of pts) for (const v of [p.node, p.from, p.to]) { const id = Number(v || 0); if (id > 0) ids.add(id); }
  if (flowNode !== null) ids.add(Number(flowNode));
  const list = Array.from(ids).sort((a, b) => a - b);
  sel.innerHTML = '';
  const ph = document.createElement('option'); ph.value = ''; ph.textContent = EN ? 'Select a node' : '选择节点'; sel.appendChild(ph);
  for (const id of list) { const o = document.createElement('option'); o.value = String(id); o.textContent = nodeName(id); sel.appendChild(o); }
  sel.value = flowNode === null ? '' : String(flowNode);
}
async function loadFlow() {
  const chart = document.getElementById('flow-chart');
  const scope = document.getElementById('flow-scope');
  const title = document.getElementById('flow-title');
  const winLabel = document.getElementById('flow-window-label');
  if (!chart) return;
  if (flowNode === null) {
    flowRequest++;
    if (title) title.textContent = EN ? 'Node traffic' : '节点流量';
    if (winLabel) winLabel.textContent = '';
    chart.innerHTML = '<div class="empty" id="flow-empty">' + (EN ? 'Select a node to see ingress and egress flows' : '选择节点查看入站/出站流量') + '</div>';
    if (scope) scope.textContent = EN
      ? 'Neighbors on the left flow into this node; neighbors on the right flow out. Width follows bytes. This is a local node view, not an end-to-end conserved total.'
      : '左侧是流入本节点的邻居，右侧是从本节点流出的邻居；线宽表示字节数。这里是节点本地的入/出分解，不是端到端守恒量。';
    return;
  }
  const seq = ++flowRequest;
  if (title) title.textContent = nodeName(flowNode) + (EN ? ' traffic' : ' 流量');
  if (winLabel) winLabel.textContent = EN ? 'Loading…' : '加载中…';
  try {
    const d = await mgrAPI('traffic/flow', { node: flowNode, window: flowRange, timezone: TZ });
    if (seq !== flowRequest) return;
    d.node_label = nodeName(d.node || flowNode);
    for (const side of ['in', 'out']) for (const row of (d[side] || [])) row.label = nodeName(row.neighbor);
    if (title) title.textContent = nodeName(flowNode) + (EN ? ' traffic' : ' 流量');
    if (winLabel) winLabel.textContent = flowLabel() + ' · ' + formatFlowTime(d.start) + ' – ' + formatFlowTime(d.end);
    if (typeof root.renderTrafficFlow === 'function') root.renderTrafficFlow(d, chart);
    else chart.textContent = EN ? 'Flow renderer is not loaded' : '流量渲染器未加载';
    const inN = (d.in || []).length, outN = (d.out || []).length;
    if (scope) scope.textContent = EN
      ? ('Local node view: ' + inN + ' ingress neighbors, ' + outN + ' egress neighbors. Lines and arrows show direction; width follows bytes. Ingress and egress are not an end-to-end conserved total. One bucket per 5 minutes.')
      : ('节点本地视角：' + inN + ' 个入站邻居、' + outN + ' 个出站邻居。线与箭头表示方向，线宽按字节数；入/出是不同方向，不是端到端守恒量。每 5 分钟一个桶。');
  } catch (e) {
    if (seq !== flowRequest) return;
    chart.innerHTML = '<div class="err" id="flow-error"></div>';
    chart.firstChild.textContent = (EN ? 'Failed to load traffic: ' : '流量加载失败：') + ((e && e.message) || e);
    if (winLabel) winLabel.textContent = EN ? 'Load failed' : '加载失败';
  }
}

// 节点中心流量图：左=进（in 桶到本节点），右=出（out 桶从本节点发）。
// 从 topology.js 迁来；仍是节点视角的分解，不把两侧拼成端到端守恒流。
function flowNodeColor(id, dark) {
  const n = Number(id);
  if (n >= 1 && n <= 299) return dark ? '#fbbf24' : '#b45309';
  if (n >= 300 && n <= 399) return dark ? '#60a5fa' : '#1d4ed8';
  if (n >= 400 && n <= 499) return dark ? '#c084fc' : '#7e22ce';
  return dark ? '#94a3b8' : '#475569';
}
function renderTrafficFlow(data, host) {
  host = host || document.getElementById('flow-chart');
  if (!host) return;
  host.textContent = '';
  const dark = document.body.classList.contains('tv');
  const en = EN;
  const textColor = dark ? '#e6edf3' : '#1f2328';
  const muted = dark ? '#94a3b8' : '#64748b';
  const inRows = (data && Array.isArray(data.in) ? data.in : []).slice(0, 8);
  const outRows = (data && Array.isArray(data.out) ? data.out : []).slice(0, 8);
  if (!inRows.length && !outRows.length) {
    const p = document.createElement('div');
    p.className = 'empty';
    p.id = 'flow-no-data';
    p.textContent = en ? 'No traffic data in this window.' : '该时间窗没有流量数据。';
    host.appendChild(p);
    return;
  }
  const NS = 'http://www.w3.org/2000/svg';
  const el = (name, attrs, text) => {
    const n = document.createElementNS(NS, name);
    for (const [k, v] of Object.entries(attrs || {})) n.setAttribute(k, String(v));
    if (text !== undefined && text !== null) n.textContent = String(text);
    return n;
  };
  const fmt = (n) => Number(n || 0) >= 1024 * 1024 * 1024 ? (Number(n) / (1024 * 1024 * 1024)).toFixed(1) + ' GB' : Number(n || 0) >= 1024 * 1024 ? (Number(n) / (1024 * 1024)).toFixed(1) + ' MB' : Number(n || 0) >= 1024 ? (Number(n) / 1024).toFixed(1) + ' KB' : Number(n || 0) + ' B';
  const W = 900;
  const sideW = 152;
  const centerW = 172;
  const leftX = 18;
  const centerX = (W - centerW) / 2;
  const rightX = W - sideW - 18;
  const top = 48;
  const nodeH = 36;
  const gap = 12;
  const sideH = Math.max(inRows.length, outRows.length) * nodeH + Math.max(0, Math.max(inRows.length, outRows.length) - 1) * gap;
  const totalIn = Number((data && data.in_bytes) || 0);
  const totalOut = Number((data && data.out_bytes) || 0);
  const maxTotal = Math.max(totalIn, totalOut, 1);
  const centerH = Math.max(120, sideH);
  const H = Math.max(sideH, centerH) + top + 42;
  const svg = el('svg', {
    viewBox: '0 0 ' + W + ' ' + H,
    role: 'img',
    'aria-label': (data && data.node_label ? data.node_label : 'node') + ' flow',
    preserveAspectRatio: 'xMidYMid meet'
  });
  svg.id = 'flow-svg'; svg.setAttribute('class', 'flow-svg');
  svg.appendChild(el('text', { x: leftX, y: 24, fill: muted, 'font-size': 12, 'font-weight': 700 }, (en ? 'IN ' : '入站 ') + fmt(totalIn)));
  svg.appendChild(el('text', { x: rightX + sideW, y: 24, fill: muted, 'font-size': 12, 'font-weight': 700, 'text-anchor': 'end' }, (en ? 'OUT ' : '出站 ') + fmt(totalOut)));

  function layoutSide(rows, x) {
    const start = top + Math.max(0, (centerH - sideH) / 2);
    return rows.map((row, i) => ({ row: row, x: x, y: start + i * (nodeH + gap), w: sideW, h: nodeH, cy: start + i * (nodeH + gap) + nodeH / 2 }));
  }
  const leftNodes = layoutSide(inRows, leftX);
  const rightNodes = layoutSide(outRows, rightX);
  const centerY = top + (centerH - 96) / 2;
  const centerBox = { x: centerX, y: centerY, w: centerW, h: 96, cy: centerY + 48 };

  function slots(widths) {
    const sum = widths.reduce((a, b) => a + b, 0) + Math.max(0, widths.length - 1) * 5;
    let y = top + (centerH - sum) / 2;
    return widths.map((w) => { const cy = y + w / 2; y += w + 5; return cy; });
  }
  const inWidths = leftNodes.map((n) => Math.max(1.5, 26 * Number(n.row.bytes || 0) / maxTotal));
  const outWidths = rightNodes.map((n) => Math.max(1.5, 26 * Number(n.row.bytes || 0) / maxTotal));
  const inSlots = slots(inWidths);
  const outSlots = slots(outWidths);

  function ribbon(x1, y1, x2, y2, width, color, title) {
    const mid = (x1 + x2) / 2;
    const path = el('path', {
      d: 'M' + x1 + ',' + y1 + ' C' + mid + ',' + y1 + ' ' + mid + ',' + y2 + ' ' + x2 + ',' + y2,
      fill: 'none', stroke: color, 'stroke-width': width, 'stroke-opacity': 0.32,
      'stroke-linecap': 'round'
    });
    if (title) path.appendChild(el('title', {}, title));
    svg.appendChild(path);
    const aw = Math.max(7, Math.min(16, width * 0.9));
    const ah = Math.max(6, Math.min(18, width * 0.9));
    svg.appendChild(el('path', {
      d: 'M' + x2 + ',' + y2 + ' L' + (x2 - aw) + ',' + (y2 - ah / 2) + ' L' + (x2 - aw) + ',' + (y2 + ah / 2) + ' Z',
      fill: color, 'fill-opacity': 0.72
    }));
  }
  leftNodes.forEach((n, i) => {
    ribbon(n.x + n.w, n.cy, centerBox.x, inSlots[i], inWidths[i], flowNodeColor(n.row.neighbor, dark),
      (n.row.label || n.row.neighbor) + ' → ' + (data.node_label || data.node) + '\n' + fmt(n.row.bytes) + ' · ' + (Number(n.row.packets || 0)) + ' packets');
  });
  rightNodes.forEach((n, i) => {
    ribbon(centerBox.x + centerBox.w, outSlots[i], n.x, n.cy, outWidths[i], flowNodeColor(n.row.neighbor, dark),
      (data.node_label || data.node) + ' → ' + (n.row.label || n.row.neighbor) + '\n' + fmt(n.row.bytes) + ' · ' + (Number(n.row.packets || 0)) + ' packets');
  });
  function sideNode(n) {
    const row = n.row;
    const color = flowNodeColor(row.neighbor, dark);
    const g = el('g', { class: 'flow-node', 'data-neighbor': row.neighbor });
    const rect = el('rect', { x: n.x, y: n.y, width: n.w, height: n.h, rx: 8, fill: color, 'fill-opacity': dark ? 0.18 : 0.10, stroke: color, 'stroke-width': 1.2 });
    rect.appendChild(el('title', {}, (row.label || String(row.neighbor)) + '\n' + fmt(row.bytes) + ' · ' + (Number(row.packets || 0)) + ' packets'));
    g.appendChild(rect);
    g.appendChild(el('text', { x: n.x + 10, y: n.y + 15, fill: textColor, 'font-size': 12, 'font-weight': 700 }, row.label || String(row.neighbor)));
    g.appendChild(el('text', { x: n.x + 10, y: n.y + 28, fill: muted, 'font-size': 11 }, fmt(row.bytes) + ' · ' + (Number(row.packets || 0)) + ' pkt'));
    svg.appendChild(g);
  }
  leftNodes.forEach(sideNode); rightNodes.forEach(sideNode);

  const centerColor = flowNodeColor(data.node, dark);
  const cg = el('g', { class: 'flow-center' });
  cg.appendChild(el('rect', { x: centerBox.x, y: centerBox.y, width: centerBox.w, height: centerBox.h, rx: 12, fill: centerColor, 'fill-opacity': dark ? 0.22 : 0.12, stroke: centerColor, 'stroke-width': 2 }));
  cg.appendChild(el('text', { x: centerBox.x + centerBox.w / 2, y: centerBox.y + 28, fill: textColor, 'font-size': 15, 'font-weight': 800, 'text-anchor': 'middle' }, data.node_label || String(data.node)));
  cg.appendChild(el('text', { x: centerBox.x + centerBox.w / 2, y: centerBox.y + 52, fill: muted, 'font-size': 11, 'text-anchor': 'middle' }, (en ? 'IN ' : '入 ') + fmt(totalIn)));
  cg.appendChild(el('text', { x: centerBox.x + centerBox.w / 2, y: centerBox.y + 70, fill: muted, 'font-size': 11, 'text-anchor': 'middle' }, (en ? 'OUT ' : '出 ') + fmt(totalOut)));
  cg.appendChild(el('text', { x: centerBox.x + centerBox.w / 2, y: centerBox.y + 88, fill: muted, 'font-size': 10, 'text-anchor': 'middle' }, data.window || ''));
  svg.appendChild(cg);

  if (!inRows.length) svg.appendChild(el('text', { x: leftX + sideW / 2, y: top + 20, fill: muted, 'font-size': 11, 'text-anchor': 'middle' }, en ? 'No ingress' : '无入站'));
  if (!outRows.length) svg.appendChild(el('text', { x: rightX + sideW / 2, y: top + 20, fill: muted, 'font-size': 11, 'text-anchor': 'middle' }, en ? 'No egress' : '无出站'));
  host.appendChild(svg);
  const hiddenIn = (data.in || []).length - inRows.length;
  const hiddenOut = (data.out || []).length - outRows.length;
  if (hiddenIn > 0 || hiddenOut > 0) {
    const note = document.createElement('div');
    note.className = 'flow-note';
    note.textContent = (en ? 'Only the top 8 flows per side are drawn. ' : '每侧只画出前 8 条流量。') + (hiddenIn + hiddenOut) + (en ? ' more.' : ' 条未显示。');
    host.appendChild(note);
  }
}

// ---- 小时加载 / 5 分钟桶 / 明细 ----
async function load() {
  const end = todayInTZ(); const days = Array.from({ length: 7 }, (_, i) => shiftDay(end, -6 + i));
  try {
    const responses = await Promise.all(days.map(d => mgrAPI('traffic/query', { day: d, timezone: TZ })));
    data = responses.map((r, i) => ({ day: days[i], hours: r.hours || Array.from({ length: 24 }, () => ({})) }));
    let inB = 0, outB = 0; for (const row of data) for (const h of row.hours) { inB += h.in_bytes || 0; outB += h.out_bytes || 0; }
    document.getElementById('k-in').textContent = fmtBytes(inB);
    document.getElementById('k-out').textContent = fmtBytes(outB);
    document.getElementById('heat-tz').textContent = TZ;
    renderHeatmap();
    if (selDay) loadHour();
    if (!selDay) {
      selDay = end; selHour = nowParts().hour; renderHeatmap(); loadHour();
    }
  } catch (e) {
    document.getElementById('heatmap').innerHTML = '<div class="empty">' + (EN ? 'Load failed: ' : '加载失败：') + esc(e) + '</div>';
    hourError = e.message; hourLoading = false; slots = []; selSlot = null;
    renderNodeTraffic(); renderMatrix();
  }
}
async function loadHour() {
  if (selDay === null || selHour === null) return;
  document.getElementById('drill').hidden = false;
  document.getElementById('drill-title').textContent = (EN ? '5-minute buckets · ' : '5 分钟桶 · ') + selDay + ' ' + pad(selHour) + ':00';
  document.getElementById('drill-sub').textContent = metricName() + ' · ' + TZ;
  hourLoading = true; hourError = null; renderNodeTraffic(); renderMatrix();
  try {
    const d = await mgrAPI('traffic/query', { day: selDay, hour: selHour, timezone: TZ });
    const next = Array.from({ length: 12 }, (_, i) => ({ slot: i, in: 0, out: 0, points: [] }));
    for (const p of d.buckets || []) {
      const min = Number((p.start || '').slice(14, 16) || 0); const slot = Math.max(0, Math.min(11, Math.floor(min / 5)));
      if (p.direction === 'in') next[slot].in += p.bytes || 0; else next[slot].out += p.bytes || 0;
      next[slot].points.push(p);
    }
    hourLoading = false; hourError = null; slots = next; hourData = d;
    selSlot = null;
    for (let i = slots.length - 1; i >= 0; i--) { if (slots[i].points.length) { selSlot = slots[i].slot; break; } }
    if (selSlot === null) {
      const now = nowParts();
      selSlot = (selDay === todayInTZ() && selHour === now.hour) ? Math.min(11, Math.floor(now.minute / 5)) : 0;
    }
    renderFlowNodeOptions();
    renderMatrixNodeOptions();
    renderFive(slots);
    renderDetail(slots);
    renderNodeTraffic();
    renderMatrix();
  } catch (e) {
    hourLoading = false; hourError = e.message; hourData = null; slots = []; selSlot = null;
    document.getElementById('five-grid').innerHTML = '<div class="empty-inline">' + (EN ? 'Load failed: ' : '加载失败：') + esc(e) + '</div>';
    renderFlowNodeOptions();
    renderMatrixNodeOptions();
    renderNodeTraffic();
    renderMatrix();
  }
}
function renderFive(slots) {
  const host = document.getElementById('five-grid'); host.innerHTML = '';
  let max = 1; for (const s of slots) { const v = metric === 'in' ? s.in : metric === 'out' ? s.out : s.in + s.out; max = Math.max(max, v); }
  for (const s of slots) {
    const v = metric === 'in' ? s.in : metric === 'out' ? s.out : s.in + s.out;
    const b = document.createElement('button'); b.type = 'button'; b.className = 'five-cell' + (s.slot === selSlot ? ' selected' : '');
    b.style.background = heatColor(v, max);
    b.style.color = v >= max * 0.45 ? '#fff' : 'var(--ink)';
    b.textContent = pad(selHour) + ':' + pad(s.slot * 5);
    b.title = pad(selHour) + ':' + pad(s.slot * 5) + ' · ' + metricName() + ' ' + fmtBytes(v) + ' · in ' + fmtBytes(s.in) + ' / out ' + fmtBytes(s.out);
    b.setAttribute('aria-label', b.title);
    b.onclick = () => setSlot(s.slot);
    host.appendChild(b);
  }
  document.getElementById('five-grid').style.opacity = '1';
}
function renderDetail(slots) {
  const slot = slots[selSlot] || slots[0]; const tb = document.getElementById('detail-rows'); tb.innerHTML = '';
  if (!slot || !slot.points.length) { document.getElementById('detail-title').textContent = (EN ? 'No traffic in this bucket' : '该 5 分钟桶没有流量'); tb.innerHTML = '<tr><td colspan="6" class="empty-inline">' + (EN ? 'No traffic in this bucket' : '该 5 分钟桶没有流量') + '</td></tr>'; return; }
  document.getElementById('detail-title').textContent = selDay + ' ' + pad(selHour) + ':' + pad(selSlot * 5) + ' · ' + (EN ? 'node and neighbor breakdown' : '节点与邻居明细');
  for (const p of slot.points) {
    const tr = document.createElement('tr');
    tr.innerHTML = '<td class="mono">' + esc((p.start || '').slice(11, 16)) + '</td><td>' + esc(p.direction) + '</td><td class="mono">' + esc(p.node_label || p.node) + '</td><td class="mono">' + esc(p.from_label || p.from) + ' → ' + esc(p.to_label || p.to) + '</td><td class="num">' + (p.packets || 0) + '</td><td class="num">' + fmtBytes(p.bytes) + '</td>';
    tb.appendChild(tr);
  }
}
// 选择 5 分钟桶：只改本页选中态（桶按钮、矩阵高亮、节点柱图、明细），
// 不改变顶部小时筛选，也不重新请求小时流量。
function setSlot(slot) {
  selSlot = slot;
  renderFive(slots);
  renderDetail(slots);
  renderNodeTraffic();
  renderMatrix();
}

function bind() {
  document.querySelectorAll('.seg button').forEach(b => b.onclick = () => {
    metric = b.dataset.metric; document.querySelectorAll('.seg button').forEach(x => x.classList.toggle('active', x === b));
    document.getElementById('metric-label').textContent = metricName();
    renderHeatmap();
    if (selDay && selHour !== null) { renderFive(slots); renderDetail(slots); renderNodeTraffic(); }
  });
  document.querySelectorAll('.matrix-seg button').forEach(b => b.onclick = () => {
    matrixMetric = b.dataset.matrixMetric;
    document.querySelectorAll('.matrix-seg button').forEach(x => x.classList.toggle('active', x === b));
    renderMatrix();
  });
  const matrixNode = document.getElementById('matrix-node');
  if (matrixNode) matrixNode.onchange = (ev) => { matrixNodeFilter = ev.target.value; renderMatrix(); };
  const flowSel = document.getElementById('flow-node');
  if (flowSel) flowSel.onchange = (ev) => {
    flowNode = ev.target.value ? Number(ev.target.value) : null;
    renderNodeTraffic();
    loadFlow();
  };
  const flowRangeSel = document.getElementById('flow-range');
  if (flowRangeSel) flowRangeSel.onchange = (ev) => { flowRange = ev.target.value; if (flowNode !== null) loadFlow(); };
  document.getElementById('heat-note').textContent = EN ? 'Hours are shown in the selected timezone; each cell is one hour of a day.' : '按所选时区显示；每格为一天中的 1 小时。';
}
async function boot() {
  bind();
  loadFlow();
  await loadNodeNames();
  load();
}

root.renderTrafficFlow = renderTrafficFlow;
if (typeof module !== 'undefined' && module.exports) module.exports = root.__trafficMatrix;
if (typeof document !== 'undefined') boot();
})();
