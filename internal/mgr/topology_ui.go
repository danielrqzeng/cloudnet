package mgr

import "net/http"

const topologyHTML = `<!doctype html>
<html lang="zh">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>CloudNet 拓扑</title>
<style>
:root{--bg:#eceff1;--panel:#fff;--text:#1b1d1f;--muted:#66717a;--line:#d8dee2;--accent:#1b6c80}
*{box-sizing:border-box}
body{margin:0;min-height:100vh;display:flex;flex-direction:column;background:var(--bg);color:var(--text);font-family:"IBM Plex Sans",system-ui,-apple-system,"PingFang SC",sans-serif}
header{display:flex;align-items:flex-start;justify-content:space-between;gap:1rem;margin:1.35rem 1.5rem 0;padding:0;border:0;border-radius:0;background:transparent}
h1{margin:0;font-size:1.45rem}
h2{margin:0 0 .7rem;font-size:1rem}
p{margin:.35rem 0 0;color:var(--muted);font-size:.9rem}
.actions{display:flex;gap:.5rem;flex-wrap:wrap;justify-content:flex-end}
button,a.button{font:inherit;font-size:.84rem;color:var(--text);background:var(--panel);border:1px solid var(--line);border-radius:8px;padding:.42rem .7rem;cursor:pointer;text-decoration:none}
button:hover,a.button:hover{border-color:#b8c0cc;background:#fafbfc}
button.primary{background:var(--accent);border-color:var(--accent);color:#fff}
main{display:grid;grid-template-columns:minmax(0,1fr) 360px;gap:1rem;padding:1rem 1.5rem 1.5rem;align-items:start}
.panel,.card{background:var(--panel);border:1px solid var(--line);border-radius:16px}
.panel{display:flex;flex-direction:column;overflow:hidden}
.graph-head{display:flex;align-items:center;justify-content:space-between;padding:.75rem 1rem;border-bottom:1px solid var(--line)}
.graph-head span{color:var(--muted);font-size:.82rem}
.graph-head{gap:.8rem}
.graph-note{padding:.5rem 1rem;border-bottom:1px solid var(--line);color:var(--muted);font-size:.8rem}

#graph{flex:none;min-height:0;overflow:auto;display:flex;flex-direction:column;align-items:center;justify-content:flex-start;gap:.5rem;padding:.75rem .8rem}
#graph svg{max-width:100%;height:auto}
.legend{display:flex;flex-wrap:wrap;align-items:center;gap:.8rem;color:var(--muted);font-size:.8rem}
.legend span{display:inline-flex;align-items:center;gap:.35rem}
.legend i{width:.7rem;height:.7rem;border-radius:50%;display:inline-block}
.legend .hint{color:var(--muted)}
.node rect{transition:stroke-width .12s,opacity .12s}
.edge-active{stroke:#1f6feb;stroke-width:2.6;stroke-opacity:1}
body.tv .edge-active{stroke:#79c0ff}
.edge-dim,.label-dim{opacity:.12}
.label-active{font-weight:800}
.node-active rect{stroke-width:3}
.node-dim{opacity:.35}
.flow-panel{border-top:1px solid var(--line);padding:.7rem 1rem .8rem;display:flex;flex-direction:column;gap:.45rem}
.flow-panel[hidden]{display:none}
.flow-head{display:flex;align-items:center;justify-content:space-between;gap:.8rem;flex-wrap:wrap}
.flow-head strong{font-size:.92rem}
.flow-head small{color:var(--muted);font-size:.78rem;margin-left:.45rem}
.flow-controls{display:flex;align-items:center;gap:.5rem;flex-wrap:wrap}
.flow-controls label{display:inline-flex;align-items:center;gap:.35rem;color:var(--muted);font-size:.8rem}
.flow-controls select{font:inherit;font-size:.8rem;border:1px solid var(--line);border-radius:7px;background:var(--panel);color:var(--text);padding:.3rem .4rem}
.flow-panel button{font-size:.8rem;padding:.3rem .55rem}
#flowChart{width:100%;min-height:180px}
#flowChart svg{width:100%;height:auto;display:block}
.flow-note,.flow-scope{color:var(--muted);font-size:.76rem}
.flow-scope{line-height:1.5}
.side{display:flex;flex-direction:column;gap:1rem;min-height:0;overflow:auto}
.card{padding:1rem}
details.card summary{cursor:pointer;font-weight:600;font-size:.9rem}
details.card[open] summary{margin-bottom:.6rem}
table{width:100%;border-collapse:collapse;font-size:.82rem}
th,td{text-align:left;padding:.4rem .35rem;border-bottom:1px solid var(--line);white-space:nowrap}
th{color:var(--muted);font-weight:600}
td.num{font-variant-numeric:tabular-nums}
.src-dot{display:inline-block;width:.62rem;height:.62rem;border-radius:2px;margin-right:.4rem;vertical-align:middle}
pre{margin:0;background:#f8f9fb;border:1px solid var(--line);border-radius:7px;padding:.6rem;font-size:.72rem;line-height:1.45;max-height:280px;overflow:auto;white-space:pre-wrap;word-break:break-word}
.empty,.err{color:var(--muted);font-size:.85rem;padding:2rem;text-align:center}
.err{color:#b42318}
body.tv{background:#0d1117;color:#e6edf3}
body.tv header{background:transparent;border:0}
body.tv .panel,body.tv .card{background:#161b22;border-color:#30363d}
body.tv h1,body.tv h2{color:#e6edf3}
body.tv p,body.tv span,body.tv th{color:#8d96a0}
body.tv button,body.tv a.button{background:#21262d;border-color:#30363d;color:#e6edf3}
body.tv main{grid-template-columns:1fr;padding:.6rem}
body.tv .side{display:none}
body.tv #graph{min-height:0}
body.tv .mgr-nav{display:none}
body.tv .flow-panel{border-color:#30363d}
@media(max-width:900px){body{height:auto}header{margin:.75rem .75rem 0}main{grid-template-columns:1fr;height:auto;padding:.75rem}.side{overflow:visible}}
@media(max-width:700px){#graph{padding:.5rem;align-items:flex-start}#graph svg{min-width:700px}}
</style>
</head>
<body>
{{NAV}}
<header>
  <div>
    <h1>CloudNet 拓扑</h1>
    <p id="summary">加载中…</p>
  </div>
  <div class="actions">
    <button id="copy" type="button">复制 Markdown</button>
    <a class="button" id="download" href="/api/v1/topology/markdown" download="cloudnet-topology.md">下载 .md</a>
    <button class="primary" id="tv" type="button" onclick="toggleTV()">大屏</button>
  </div>
</header>
<main>
  <section class="panel">
    <div class="graph-head">
      <strong>拓扑图</strong>
      <span id="updated">每 5 秒刷新</span>
      <span id="visibleCount"></span>
    </div>
    <div class="graph-note">只画跨层链路；点击节点后，同层连接改为节点下方的小框，其他邻接边保留。每对节点一条线，数字贴在边上，单位 ms，颜色跟随来源节点。</div>
    <div id="graph"><div class="empty">加载中…</div></div>
    <div class="flow-panel" id="flowPanel" hidden>
      <div class="flow-head">
        <div><strong id="flowTitle">节点流量</strong><small id="flowWindowLabel"></small></div>
        <div class="flow-controls">
          <label>时间窗
            <select id="flowRange">
              <option value="5m">最近 5 分钟</option>
              <option value="1h" selected>最近 1 小时</option>
              <option value="hour">当前小时</option>
              <option value="day">当天</option>
            </select>
          </label>
          <button id="flowClose" type="button">收起</button>
        </div>
      </div>
      <div id="flowChart"><div class="empty">选择节点查看入站/出站流量</div></div>
      <div class="flow-scope" id="flowScope">左侧是流入本节点的邻居，右侧是从本节点流出的邻居；线宽表示字节数。这里是节点本地的入/出分解，不是端到端守恒量。</div>
    </div>
  </section>
  <aside class="side">
    <div class="card">
      <h2>链路明细</h2>
      <table>
        <thead><tr><th>From</th><th>To</th><th>RTT</th><th>丢包</th></tr></thead>
        <tbody id="edges"></tbody>
      </table>
    </div>
    <details class="card">
      <summary>Mermaid Markdown</summary>
      <p>可直接保存、轮播或粘贴到支持 Mermaid 的 Markdown 工具。</p>
      <pre id="markdown"></pre>
    </details>
  </aside>
</main>
<script src="/assets/topology.js?v=6"></script>
<script>
const graph=document.getElementById('graph');
const summary=document.getElementById('summary');
const updated=document.getElementById('updated');
const markdown=document.getElementById('markdown');
const edgesBody=document.getElementById('edges');
let rendering=false;
let flowNode=null;
let flowRange='1h';
let flowRequest=0;

if(new URLSearchParams(location.search).get('fullscreen')==='1'){
  document.body.classList.add('tv');
  document.getElementById('tv').textContent='退出大屏';
}

function toggleTV(){
  const on=document.body.classList.toggle('tv');
  document.getElementById('tv').textContent=on?'退出大屏':'大屏';
  const u=new URL(location.href);
  if(on){u.searchParams.set('fullscreen','1')}else{u.searchParams.delete('fullscreen')}
  history.replaceState(null,'',u);
  refresh();
}

function formatFlowTime(sec){
  const tz=window.__MGR_TZ__||'Asia/Shanghai';
  const en=window.__MGR_LANG__==='en';
  try{
    return new Intl.DateTimeFormat(en?'en-US':'zh-CN',{timeZone:tz,month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hour12:false}).format(new Date(sec*1000));
  }catch(e){
    return new Date(sec*1000).toISOString().slice(5,16).replace('T',' ');
  }
}

async function loadFlow(scrollToPanel){
  const panel=document.getElementById('flowPanel');
  const chart=document.getElementById('flowChart');
  const scope=document.getElementById('flowScope');
  const title=document.getElementById('flowTitle');
  const winLabel=document.getElementById('flowWindowLabel');
  if(flowNode===null){panel.hidden=true;return;}
  panel.hidden=false;
  const seq=++flowRequest;
  title.textContent=flowNode+' 流量';
  winLabel.textContent='加载中…';
  try{
    const tz=window.__MGR_TZ__||'Asia/Shanghai';
    const r=await fetch('/api/v1/traffic/flow?node='+encodeURIComponent(flowNode)+'&window='+encodeURIComponent(flowRange)+'&tz='+encodeURIComponent(tz),{cache:'no-store'});
    if(r.status===401){location.replace('/login');return;}
    if(!r.ok)throw new Error('HTTP '+r.status);
    const d=await r.json();
    if(seq!==flowRequest)return;
    title.textContent=(d.node_label||flowNode)+' 流量';
    const labels={'5m':'最近 5 分钟','1h':'最近 1 小时','hour':'当前小时','day':'当天'};
    const en=window.__MGR_LANG__==='en';
    const enLabels={'5m':'Last 5 minutes','1h':'Last 1 hour','hour':'Current hour','day':'Today'};
    winLabel.textContent=(en?enLabels[flowRange]:labels[flowRange])+' · '+formatFlowTime(d.start)+' – '+formatFlowTime(d.end);
    if(window.renderTopologyFlow){
      window.renderTopologyFlow(d,chart);
    }else{
      chart.textContent='流量渲染器未加载';
    }
    if(scrollToPanel){
      panel.scrollIntoView({block:'start'});
    }
    const inN=(d.in||[]).length,outN=(d.out||[]).length;
    scope.textContent=(en?('Local node view: '+inN+' ingress neighbors, '+outN+' egress neighbors. Width follows bytes; ingress and egress are not an end-to-end conserved total.'):('节点本地视角：'+inN+' 个入站邻居、'+outN+' 个出站邻居；线宽按字节数。入/出是不同方向，不是端到端守恒量。'))+(en?'':' 每 5 分钟一个桶。');
  }catch(e){
    if(seq!==flowRequest)return;
    chart.innerHTML='<div class="err"></div>';
    chart.firstChild.textContent='流量加载失败：'+e;
    winLabel.textContent='加载失败';
  }
}

document.addEventListener('topology:select',(ev)=>{
  const panel=document.getElementById('flowPanel');
  const wasHidden=panel.hidden;
  const userAction=Boolean(ev.detail&&ev.detail.user);
  flowNode=(ev.detail&&ev.detail.node)?Number(ev.detail.node):null;
  if(flowNode===null){
    panel.hidden=true;
    flowRequest++;
    return;
  }
  loadFlow(wasHidden||userAction);
});

document.getElementById('flowRange').onchange=(ev)=>{
  flowRange=ev.target.value;
  if(flowNode!==null)loadFlow(false);
};

document.getElementById('flowClose').onclick=()=>{
  if(window.topologySelect){
    window.topologySelect(null);
  }else{
    flowNode=null;
    document.getElementById('flowPanel').hidden=true;
  }
};

function addCell(row,text,cls){
  const td=document.createElement('td');
  td.textContent=text;
  if(cls)td.className=cls;
  row.appendChild(td);
  return td;
}

function renderEdges(edges,nodes){
  const edgeLabel=(id,label)=>{
    if(label)return label;
    const t=window.topologyType?window.topologyType(Number(id)):'node';
    return t+'-'+id;
  };
  edgesBody.textContent='';
  if(!edges||!edges.length){
    const tr=document.createElement('tr');
    const td=addCell(tr,'暂无链路');
    td.colSpan=4;
    td.className='empty';
    edgesBody.appendChild(tr);
    return;
  }
  for(const e of edges){
    const tr=document.createElement('tr');
    const fromTd=document.createElement('td');
    const dot=document.createElement('i');
    dot.className='src-dot';
    dot.style.background=window.topologyColor
      ? window.topologyColor(Number(e.from),document.body.classList.contains('tv'))
      : '#94a3b8';
    fromTd.appendChild(dot);
    fromTd.appendChild(document.createTextNode(edgeLabel(e.from,e.from_label)));
    tr.appendChild(fromTd);
    addCell(tr,edgeLabel(e.to,e.to_label));
    addCell(tr,(e.rtt_ms||0).toFixed(2)+'ms','num');
    addCell(tr,((e.loss||0)*100).toFixed(1)+'%','num');
    edgesBody.appendChild(tr);
  }
}

function layerOf(id){
  return window.topologyType ? window.topologyType(Number(id)) : 'other';
}

async function refresh(){
  if(rendering)return;
  rendering=true;
  try{
    document.getElementById('download').href='/api/v1/topology/markdown';
    const r=await fetch('/api/v1/topology',{cache:'no-store'});
    if(r.status===401){location.replace('/login');return;}
    if(!r.ok)throw new Error('HTTP '+r.status);
    const d=await r.json();
    const edges=d.edges||[];
    const nodes=d.nodes||[];
    const activeEdges=edges.filter(e=>(e.loss||0)<1);
    const shownEdges=activeEdges.filter(e=>layerOf(e.from)!==layerOf(e.to));
    summary.textContent=nodes.length+' 个节点 · '+shownEdges.length+' 条可用边';
    updated.textContent='更新于 '+new Date(d.generated_at).toLocaleTimeString(window.__MGR_LANG__==='en'?'en-US':'zh-CN',{timeZone:window.__MGR_TZ__||'Asia/Shanghai',hour12:false});
    renderEdges(shownEdges,nodes);
    markdown.textContent=d.markdown||'';
    if(window.renderTopologyGraph){
      window.renderTopologyGraph(nodes,activeEdges,graph);
    }else{
      graph.textContent='拓扑渲染器未加载';
    }
  }catch(e){
    graph.innerHTML='<div class="err"></div>';
    graph.firstChild.textContent='拓扑加载失败：'+e;
    summary.textContent='加载失败';
  }finally{
    rendering=false;
  }
}

document.getElementById('copy').onclick=async()=>{
  const text=markdown.textContent||'';
  try{
    await navigator.clipboard.writeText(text);
    document.getElementById('copy').textContent='已复制';
  }catch(e){
    const ta=document.createElement('textarea');
    ta.value=text;document.body.appendChild(ta);ta.select();
    document.execCommand('copy');ta.remove();
    document.getElementById('copy').textContent='已复制';
  }
  setTimeout(()=>{document.getElementById('copy').textContent='复制 Markdown'},1500);
};

refresh();
setInterval(refresh,5000);
</script>
</body>
</html>`

func (s *Server) topologyUI(w http.ResponseWriter, r *http.Request) {
	sess, _ := sessionOf(r)
	lang := s.pageLang(w, r)
	_, tz := timezoneFromRequest(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	page := localizeHTML(withNav(topologyHTML, "topology", sess, lang, tz), lang)
	_, _ = w.Write([]byte(page))
}
