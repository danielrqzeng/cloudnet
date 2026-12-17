package mgr

import "net/http"

const consoleCSS = `
:root{--ground:#eef0f1;--surface:#fff;--ink:#1b1d1f;--muted:#66717a;--rule:#d8dee2;--soft:#f4f6f7;--accent:#1b6c80;--accent-soft:#e5f1f3;--warn:#8a4b12;--warn-soft:#fbefe3;--mono:"IBM Plex Mono",ui-monospace,SFMono-Regular,Menlo,monospace}
*{box-sizing:border-box}
body{margin:0;background:var(--ground);color:var(--ink);font:14px/1.55 "IBM Plex Sans",-apple-system,BlinkMacSystemFont,"PingFang SC","Microsoft YaHei",sans-serif}
a{color:var(--accent);text-underline-offset:3px}
.page{margin:24px 24px 48px calc(216px + 24px);max-width:1320px}
.page-head{display:flex;justify-content:space-between;align-items:flex-start;gap:24px;flex-wrap:wrap;margin-bottom:20px}
h1{font-size:26px;line-height:1.2;letter-spacing:-.02em;margin:0 0 6px}
h2{font-size:15px;letter-spacing:-.01em;margin:0}
.lede{margin:0;color:var(--muted);max-width:60ch}
.section-head{display:flex;align-items:baseline;justify-content:space-between;gap:12px;margin-bottom:10px}
.section-head a{font-size:13px}
input,button,select{font:inherit;border:1px solid var(--rule);border-radius:8px;padding:7px 10px;background:var(--surface);color:var(--ink);min-width:0;max-width:100%}
button{cursor:pointer;background:var(--accent);border-color:var(--accent);color:#fff;font-weight:600}
button.ghost{background:var(--surface);color:var(--ink);border-color:var(--rule);font-weight:500}
button.ghost:hover{border-color:var(--accent);color:var(--accent)}
button:disabled{opacity:.45;cursor:default}
.kpis{display:flex;gap:38px;flex-wrap:wrap;margin:0 0 26px;padding:0 0 18px;border-bottom:1px solid var(--rule)}
.kpi b{display:block;font:600 24px/1.1 var(--mono);letter-spacing:-.02em;font-variant-numeric:tabular-nums}
.kpi span{font:500 10px/1 var(--mono);color:var(--muted);letter-spacing:.07em;text-transform:uppercase}
.overview-grid{display:grid;grid-template-columns:minmax(0,.9fr) minmax(0,1.1fr);gap:32px;align-items:start}
.table-wrap{background:var(--surface);border:1px solid var(--rule);border-radius:12px;padding:2px 14px;overflow:auto;max-width:100%}
table{width:100%;border-collapse:collapse;font-size:13px}
th{text-align:left;font:600 10px/1 var(--mono);letter-spacing:.08em;text-transform:uppercase;color:var(--muted);padding:10px 6px 8px;border-bottom:1px solid var(--rule);white-space:nowrap}
td{padding:10px 6px;border-bottom:1px solid var(--rule);vertical-align:middle}
td.num,th.num{font-family:var(--mono);text-align:right;font-variant-numeric:tabular-nums}
tr:last-child td{border-bottom:0}
.table-wrap td:first-child{white-space:nowrap}
.tag{display:inline-flex;align-items:center;gap:5px;font:600 10px/1 var(--mono);letter-spacing:.06em;text-transform:uppercase;padding:4px 7px;border-radius:999px;background:var(--soft);color:var(--muted);white-space:nowrap}
.tag.on{background:var(--warn-soft);color:var(--warn)}
.dot{width:6px;height:6px;border-radius:50%;background:currentColor}
.mono{font-family:var(--mono)}
.hint{color:var(--muted);font-size:13px;margin:0 0 14px}
.empty{padding:22px 8px;color:var(--muted)}
code,pre{font-family:var(--mono);font-size:12px}
pre{margin:0;background:var(--soft);border:1px solid var(--rule);border-radius:9px;padding:11px;overflow:auto;max-height:280px;line-height:1.5}
.panel{background:var(--surface);border:1px solid var(--rule);border-radius:12px;padding:18px}
.admin-grid{display:grid;gap:10px}
.admin-grid .line{display:flex;gap:8px;flex-wrap:wrap;align-items:center}
.admin-grid .line .hint{margin:0}
.cfg-row{display:grid;grid-template-columns:minmax(220px,1.5fr) minmax(80px,110px) 80px auto auto;align-items:center;gap:10px;padding:12px 0;border-bottom:1px solid var(--rule)}
.cfg-row:last-child{border-bottom:0}
.cfg-row strong{font-family:var(--mono);font-size:12px;font-weight:600}
.cfg-row .hint{margin:2px 0 0}
.detail-box{margin-top:22px}
.type-row{display:flex;justify-content:space-between;align-items:center;padding:9px 2px;border-bottom:1px solid var(--rule);font-size:13px}
.type-row:last-child{border-bottom:0}
.type-row .type-name{text-transform:capitalize}
.type-row .type-nums{display:flex;gap:14px;color:var(--muted);font-family:var(--mono);font-size:12px}
.type-row .type-nums b{color:var(--ink);font-weight:600}
@media(max-width:900px){.page{margin:16px 14px 32px}.overview-grid{grid-template-columns:1fr;gap:26px}.kpis{gap:26px}.page-head{margin-bottom:16px}.cfg-row{grid-template-columns:1fr 100px;gap:8px}.cfg-row .hint{grid-column:1/-1}.cfg-row button{justify-self:start}}
`

const consoleJS = `
const esc=(v)=>String(v==null?'':v).replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const fmtBytes=(n)=>{n=Number(n||0);return n>=1e9?(n/1e9).toFixed(2)+' GB':n>=1e6?(n/1e6).toFixed(2)+' MB':n>=1e3?(n/1e3).toFixed(1)+' KB':String(n)};
function sessionTime(s){return new Date(s).toLocaleTimeString(window.__MGR_LANG__==='en'?'en-US':'zh-CN',{timeZone:window.__MGR_TZ__||'Asia/Shanghai',hour12:false})}
async function getJSON(path){
  const r=await fetch(path,{credentials:'same-origin',cache:'no-store'});
  if(r.status===401){location.replace('/login');throw new Error('unauthorized');}
  if(!r.ok)throw new Error('HTTP '+r.status);
  return r.json();
}
`

const dashboardHTML = `<!doctype html>
<html lang="zh">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>CloudNet · Operations</title>
<style>` + consoleCSS + `</style>
</head>
<body>
{{NAV}}
<div class="page">
  <header class="page-head">
    <div><h1>概况</h1><p class="lede">节点、链路与会话的当前状态。配置和下线操作在各自页面进行。</p></div>
    <button class="ghost" onclick="refresh()">刷新</button>
  </header>
  <div class="kpis">
    <div class="kpi"><b id="k-nodes">–</b><span>节点</span></div>
    <div class="kpi"><b id="k-draining">–</b><span>下线中</span></div>
    <div class="kpi"><b id="k-edges">–</b><span>链路</span></div>
    <div class="kpi"><b id="k-sessions">–</b><span>会话</span></div>
  </div>
  <div class="overview-grid">
    <section>
      <div class="section-head"><h2>节点状态</h2><a href="/nodes">查看节点</a></div>
      <div id="node-summary"><div class="empty">加载中…</div></div>
    </section>
    <section>
      <div class="section-head"><h2>最近会话</h2><a href="/sessions">查看全部</a></div>
      <div class="table-wrap"><table>
        <thead><tr><th>时间</th><th>源→目标</th><th class="num">字节</th></tr></thead>
        <tbody id="session-rows"></tbody>
      </table></div>
    </section>
  </div>
</div>
<script>` + consoleJS + `
async function refresh(){
  try{
    const n=await getJSON('/api/v1/nodes');
    const t=await getJSON('/api/v1/topology');
    const ss=await getJSON('/api/v1/sessions?limit=200');
    const nodes=n.nodes||[], drains=n.drains||{};
    document.getElementById('k-nodes').textContent=nodes.length;
    let draining=0;
    for(const k of Object.keys(drains)){if(drains[k])draining++;}
    document.getElementById('k-draining').textContent=draining;
    document.getElementById('k-edges').textContent=(t.edges||[]).length;
    document.getElementById('k-sessions').textContent=(ss.sessions||[]).length;
    const groups={};
    for(const x of nodes){
      const key=x.type||'other';
      if(!groups[key])groups[key]={total:0,draining:0};
      groups[key].total++;
      const d=drains[String(x.index)]||drains[x.index];
      if(d)groups[key].draining++;
    }
    const box=document.getElementById('node-summary');
    box.innerHTML='';
    const types=Object.keys(groups).sort();
    if(!types.length){box.innerHTML='<div class="empty">暂无节点</div>';}
    const typeNames={endpoint:'端点',proxy:'代理',mgr:'管理节点',embed:'嵌入'};
    for(const type of types){
      const g=groups[type];const row=document.createElement('div');row.className='type-row';
      row.innerHTML='<span class="type-name">'+esc(typeNames[type]||type)+'</span><span class="type-nums"><span>总数 <b>'+g.total+'</b></span><span>下线中 <b>'+g.draining+'</b></span><span>可接受 <b>'+(g.total-g.draining)+'</b></span></span>';
      box.appendChild(row);
    }
    const stb=document.getElementById('session-rows');stb.innerHTML='';
    for(const x of (ss.sessions||[]).slice(0,5)){
      const tr=document.createElement('tr');
      tr.innerHTML='<td class="mono">'+sessionTime(x.start)+'</td><td class="mono">'+x.src_node+'→'+x.dst_node+'</td><td class="num">'+fmtBytes((x.bytes_in||0)+(x.bytes_out||0))+'</td>';
      tr.style.cursor='pointer';tr.onclick=()=>{location.href='/sessions?session='+encodeURIComponent(x.node_id+'-'+x.session)};
      stb.appendChild(tr);
    }
    if(!(ss.sessions||[]).length)stb.innerHTML='<tr><td colspan="3" class="empty">暂无会话</td></tr>';
  }catch(e){document.getElementById('node-summary').innerHTML='<div class="empty">加载失败：'+esc(e)+'</div>';}
}
refresh();
setInterval(refresh,10000);
</script>
</body>
</html>`

func (s *Server) ui(w http.ResponseWriter, r *http.Request) {
	sess, _ := sessionOf(r)
	lang := s.pageLang(w, r)
	_, tz := timezoneFromRequest(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	page := localizeHTML(withNav(dashboardHTML, "overview", sess, lang, tz), lang)
	_, _ = w.Write([]byte(page))
}
