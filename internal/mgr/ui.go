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
.tag.off{background:var(--soft);color:var(--muted)}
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
.chart-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:22px}
.chart-card{background:var(--surface);border:1px solid var(--rule);border-radius:12px;padding:16px 18px;min-width:0}
.chart-card .section-head{margin-bottom:12px}
.chart-card .section-head h2{font-size:14px}
.chart-body{min-height:150px}
.chart-note{color:var(--muted);font-size:12px;margin-top:10px}
.node-chart{display:grid;gap:12px}
.node-chart-row{display:grid;grid-template-columns:88px minmax(0,1fr) 116px;align-items:center;gap:10px}
.node-chart-row .name{font-size:13px;font-weight:600}
.node-chart-track{height:12px;border-radius:4px;background:var(--soft);display:flex;overflow:hidden}
.node-chart-accept{background:var(--accent)}
.node-chart-drain{background:#c4884a}
.node-chart-num{font:12px/1.2 var(--mono);color:var(--muted);text-align:right;white-space:nowrap}
.node-chart-num b{color:var(--ink)}
.node-traffic{margin-top:16px;padding-top:14px;border-top:1px solid var(--rule)}
.node-traffic-head{display:flex;justify-content:space-between;gap:12px;align-items:baseline;flex-wrap:wrap;margin-bottom:4px}
.node-traffic-head h2,.node-traffic-head h3{font-size:13px;margin:0}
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
.chart-legend{display:flex;gap:14px;flex-wrap:wrap;color:var(--muted);font-size:12px;margin-bottom:12px}
.chart-legend i{display:inline-block;width:9px;height:9px;border-radius:2px;margin-right:5px;vertical-align:middle}
.traffic-chart svg{width:100%;height:auto;display:block}
.mini-stats{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:10px 18px;margin-bottom:14px}
.mini-stat b{display:block;font:600 20px/1.1 var(--mono);font-variant-numeric:tabular-nums}
.mini-stat span{font-size:12px;color:var(--muted)}
.mini-stat.in b{color:#1b6c80}.mini-stat.out b{color:#c4884a}
.share-row{display:grid;grid-template-columns:84px minmax(0,1fr) 82px;gap:10px;align-items:center;margin-top:9px;font-size:12px}
.share-track{height:10px;border-radius:4px;background:var(--soft);overflow:hidden}
.share-fill{height:100%;border-radius:4px}
.share-value{text-align:right;font-family:var(--mono);color:var(--muted)}
.chart-empty{color:var(--muted);font-size:13px;padding:18px 0}
.session-trend{position:relative;margin-top:14px;padding-top:12px;border-top:1px solid var(--rule)}
.session-trend svg{width:100%;height:auto;display:block}
.session-legend{display:flex;gap:8px 14px;flex-wrap:wrap;margin:0 0 6px;color:var(--muted);font:11px/1.2 var(--mono)}
.session-legend button{display:inline-flex;align-items:center;gap:4px;white-space:nowrap;background:none;border:0;padding:0;color:var(--muted);font:inherit;cursor:pointer}
.session-legend button:hover,.session-legend button[aria-pressed="true"]{color:var(--ink)}
.session-legend button[aria-pressed="true"]{font-weight:700}
.session-legend i{width:10px;height:2px;border-radius:1px}
.session-tooltip{position:absolute;z-index:5;display:none;pointer-events:none;background:var(--surface);border:1px solid var(--rule);border-radius:8px;padding:6px 8px;font:11px/1.45 var(--mono);color:var(--ink);box-shadow:0 2px 8px rgba(0,0,0,.08);white-space:nowrap}
.session-tooltip b{font-weight:700}
.session-tooltip .tip-row{display:flex;align-items:center;gap:5px}
.session-tooltip .tip-row i{width:8px;height:8px;border-radius:50%;display:inline-block}
.session-tooltip .tip-time{color:var(--muted);margin-bottom:3px}
.session-hover-line{stroke:#94a3b8;stroke-width:1;stroke-dasharray:3 3;pointer-events:none}
.session-hit{fill:transparent;pointer-events:all}
@media(max-width:900px){.page{margin:16px 14px 32px}.overview-grid{grid-template-columns:1fr;gap:26px}.chart-grid{grid-template-columns:1fr}.kpis{gap:26px}.page-head{margin-bottom:16px}.cfg-row{grid-template-columns:1fr 100px;gap:8px}.cfg-row .hint{grid-column:1/-1}.cfg-row button{justify-self:start}}
`

const consoleJS = `
const esc=(v)=>String(v==null?'':v).replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const fmtBytes=(n)=>{n=Number(n||0);return n>=1e9?(n/1e9).toFixed(2)+' GB':n>=1e6?(n/1e6).toFixed(2)+' MB':n>=1e3?(n/1e3).toFixed(1)+' KB':String(n)};
function sessionTime(s){return new Date(s).toLocaleTimeString(window.__MGR_LANG__==='en'?'en-US':'zh-CN',{timeZone:window.__MGR_TZ__||'Asia/Shanghai',hour12:false})}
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
    <div class="kpi"><b id="k-services">–</b><span>服务</span></div>
    <div class="kpi"><b id="k-gateways">–</b><span>网关</span></div>
    <div class="kpi"><b id="k-proxies">–</b><span>代理</span></div>
    <div class="kpi"><b id="k-draining">–</b><span>下线中</span></div>
    <div class="kpi"><b id="k-edges">–</b><span>可用链路</span></div>
    <div class="kpi"><b id="k-sessions">–</b><span>今日会话</span></div>
    <div class="kpi"><b id="k-traffic">–</b><span>今日流量</span></div>
  </div>
  <div class="chart-grid">
    <section class="chart-card">
      <div class="section-head"><h2>节点状态</h2><a href="/cloudnet/mgr/nodes">查看节点</a></div>
      <div class="chart-legend"><span><i style="background:var(--accent)"></i>可接受</span><span><i style="background:#c4884a"></i>下线中</span></div>
      <div id="node-chart" class="chart-body"><div class="chart-empty">加载中…</div></div>
      <div class="chart-note">数量：总数 / 下线中。服务与网关可重叠</div>
    </section>
    <section class="chart-card">
      <div class="section-head"><h2>今日流量</h2><a href="/cloudnet/mgr/traffic">查看流量</a></div>
      <div id="traffic-chart" class="traffic-chart"><div class="chart-empty">加载中…</div></div>
    </section>
    <section class="chart-card">
      <div class="section-head"><h2>今日会话</h2><a href="/cloudnet/mgr/sessions">查看会话</a></div>
      <div id="session-chart"><div class="chart-empty">加载中…</div></div>
      <div class="chart-note">按会话创建时间归入 5 分钟桶</div>
    </section>
    <section class="chart-card">
      <div class="section-head"><h2>最近会话</h2><a href="/cloudnet/mgr/sessions">查看全部</a></div>
      <div class="table-wrap"><table>
        <thead><tr><th>时间</th><th>经过节点</th><th class="num">字节</th></tr></thead>
        <tbody id="session-rows"></tbody>
      </table></div>
    </section>
  </div>
</div>
<script>` + consoleJS + `
const TZ=window.__MGR_TZ__||'Asia/Shanghai';
const EN=window.__MGR_LANG__==='en';
const pad2=(n)=>String(n).padStart(2,'0');
const dayInTZ=()=>new Intl.DateTimeFormat('en-CA',{timeZone:TZ,year:'numeric',month:'2-digit',day:'2-digit'}).format(new Date());
const svgEl=(name,attrs,text)=>{
  const n=document.createElementNS('http://www.w3.org/2000/svg',name);
  for(const [k,v] of Object.entries(attrs||{}))n.setAttribute(k,String(v));
  if(text!==undefined&&text!==null)n.textContent=String(text);
  return n;
};
function renderNodeChart(nodes,drains){
  const host=document.getElementById('node-chart');host.innerHTML='';
  const groups={};
  for(const x of nodes){
    const d=drains[String(x.index)]||drains[x.index];
    const keys=[];
    if(x.type==='embed'){
      if(x.service)keys.push('service');
      if(x.gateway)keys.push('gateway');
    }else keys.push(x.type||'other');
    for(const key of keys){
      if(!groups[key])groups[key]={total:0,draining:0};
      groups[key].total++;
      if(d)groups[key].draining++;
    }
  }
  const order=['proxy','service','gateway','mgr','other'];
  const types=order.filter(t=>groups[t]);
  if(!types.length){host.innerHTML='<div class="chart-empty">'+(EN?'No nodes':'暂无节点')+'</div>';return;}
  const names=EN?{gateway:'Gateways',service:'Services',proxy:'Proxies',mgr:'Mgrs',other:'Other'}:{gateway:'网关',service:'服务',proxy:'代理',mgr:'管理节点',other:'其他'};
  for(const type of types){
    const g=groups[type];
    const row=document.createElement('div');row.className='node-chart-row';
    row.title=(names[type]||type)+' · '+(EN?'total ':'总数 ')+g.total+' / '+(EN?'draining ':'下线中 ')+g.draining;
    const name=document.createElement('span');name.className='name';name.textContent=names[type]||type;
    const track=document.createElement('div');track.className='node-chart-track';
    const accept=document.createElement('span');accept.className='node-chart-accept';
    accept.style.width=(g.total?100*(g.total-g.draining)/g.total:0)+'%';
    const drain=document.createElement('span');drain.className='node-chart-drain';
    drain.style.width=(g.total?100*g.draining/g.total:0)+'%';
    track.appendChild(accept);track.appendChild(drain);
    const num=document.createElement('span');num.className='node-chart-num';
    num.innerHTML='<b>'+g.total+'</b> / '+g.draining;
    row.appendChild(name);row.appendChild(track);row.appendChild(num);host.appendChild(row);
  }
}
function renderTrafficChart(data){
  const host=document.getElementById('traffic-chart');host.innerHTML='';
  const hours=data.hours||[];
  const inB=Number(data.in_bytes||0),outB=Number(data.out_bytes||0),total=inB+outB;
  if(!total){host.innerHTML='<div class="chart-empty">'+(EN?'No traffic today':'今日暂无流量')+'</div>';return;}
  const stats=document.createElement('div');stats.className='mini-stats';
  stats.innerHTML='<div class="mini-stat in"><b>'+fmtBytes(inB)+'</b><span>'+(EN?'Ingress today':'入站流量')+'</span></div><div class="mini-stat out"><b>'+fmtBytes(outB)+'</b><span>'+(EN?'Egress today':'出站流量')+'</span></div>';
  host.appendChild(stats);
  const W=620,H=165,base=128,top=10;
  const max=Math.max(1,...hours.map(h=>Number(h.in_bytes||0)+Number(h.out_bytes||0)));
  const svg=svgEl('svg',{viewBox:'0 0 '+W+' '+H,role:'img','aria-label':EN?'Today traffic':'今日流量',preserveAspectRatio:'xMidYMid meet'});
  svg.appendChild(svgEl('line',{x1:4,y1:base,x2:W-4,y2:base,stroke:'#d8dee2','stroke-width':1}));
  for(let h=0;h<24;h++){
    const row=hours[h]||{};const inV=Number(row.in_bytes||0),outV=Number(row.out_bytes||0),sum=inV+outV;
    const x=6+h*25.4;
    if(sum>0){
      const inH=inV/max*100,outH=outV/max*100;
      const inRect=svgEl('rect',{x:x,y:base-inH,width:16,height:Math.max(0,inH),fill:'#1b6c80'});
      inRect.appendChild(svgEl('title',{},pad2(h)+':00 · '+(EN?'in ':'入站 ')+fmtBytes(inV)+' / '+(EN?'out ':'出站 ')+fmtBytes(outV)));
      svg.appendChild(inRect);
      const outRect=svgEl('rect',{x:x,y:base-inH-outH,width:16,height:Math.max(0,outH),fill:'#c4884a'});
      outRect.appendChild(svgEl('title',{},pad2(h)+':00 · '+(EN?'in ':'入站 ')+fmtBytes(inV)+' / '+(EN?'out ':'出站 ')+fmtBytes(outV)));
      svg.appendChild(outRect);
    }
    if(h%4===0||h===23)svg.appendChild(svgEl('text',{x:x+8,y:base+18,fill:'#66717a','font-size':10,'text-anchor':'middle'},pad2(h)));
  }
  host.appendChild(svg);
}
let sessionChartState={rows:[],nodes:[],selected:null};
function renderSessionChart(rows,nodes){
  const host=document.getElementById('session-chart');host.innerHTML='';
  sessionChartState.rows=rows||[];
  sessionChartState.nodes=nodes||[];
  let created=0,closed=0,selfBytes=0,externalBytes=0,selfPackets=0,externalPackets=0;
  for(const r of rows||[]){
    created+=Number(r.session_created||0);closed+=Number(r.session_closed||0);
    selfBytes+=Number(r.self_bytes||0);externalBytes+=Number(r.external_bytes||0);
    selfPackets+=Number(r.self_packets||0);externalPackets+=Number(r.external_packets||0);
  }
  const total=selfBytes+externalBytes;
  const stats=document.createElement('div');stats.className='mini-stats';
  stats.innerHTML='<div class="mini-stat"><b>'+created+'</b><span>'+(EN?'Sessions opened':'会话创建')+'</span></div><div class="mini-stat"><b>'+closed+'</b><span>'+(EN?'Sessions closed':'会话关闭')+'</span></div>';
  host.appendChild(stats);
  const bar=(label,bytes,packets,color)=>{
    const row=document.createElement('div');row.className='share-row';
    row.innerHTML='<span>'+label+'</span><div class="share-track"><div class="share-fill" style="width:'+(total?100*bytes/total:0)+'%;background:'+color+'"></div></div><span class="share-value" title="'+packets+' '+(EN?'packets':'包')+'">'+fmtBytes(bytes)+'</span>';
    host.appendChild(row);
  };
  bar(EN?'Self traffic':'自生流量',selfBytes,selfPackets,'#1b6c80');
  bar(EN?'External traffic':'网外流量',externalBytes,externalPackets,'#c4884a');
  if(!rows||!rows.length){const note=document.createElement('div');note.className='chart-empty';note.textContent=EN?'No session statistics today':'今日暂无会话统计';host.appendChild(note);}
  const targets=(nodes||[]).filter(n=>n.type==='embed').slice().sort((a,b)=>Number(a.index)-Number(b.index));
  const seen=new Set();
  const series=[];
  for(const n of targets){
    const id=Number(n.index);
    if(!Number.isFinite(id)||seen.has(id))continue;
    seen.add(id);
    series.push({id,label:(n.type||'node')+'-'+n.index,values:new Array(288).fill(0)});
  }
  if(!series.length){
    for(const r of rows||[]){
      const id=Number(r.node_id);
      if(!Number.isFinite(id)||seen.has(id))continue;
      seen.add(id);
      series.push({id,label:r.node_label||('node-'+id),values:new Array(288).fill(0)});
    }
  }
  if(!series.length)return;
  if(sessionChartState.selected!==null&&!series.some(s=>s.id===sessionChartState.selected))sessionChartState.selected=null;
  const byId=new Map(series.map(s=>[s.id,s]));
  const timeParts=(d)=>{const out={};for(const p of new Intl.DateTimeFormat('en-GB',{timeZone:TZ,hour:'2-digit',minute:'2-digit',hour12:false}).formatToParts(d))if(p.type==='hour'||p.type==='minute')out[p.type]=p.value;return out;};
  for(const r of rows||[]){
    const s=byId.get(Number(r.node_id));
    if(!s)continue;
    const t=new Date(Number(r.bucket)*1000);
    if(Number.isNaN(t.getTime()))continue;
    const p=timeParts(t),slot=Number(p.hour)*12+Math.floor(Number(p.minute)/5);
    if(slot>=0&&slot<288)s.values[slot]+=Number(r.session_created||0);
  }
  const nowParts=timeParts(new Date());
  const nowSlot=Number(nowParts.hour)*12+Math.floor(Number(nowParts.minute)/5);
  const maxSlot=Math.max(11,nowSlot, ...series.flatMap(s=>s.values.map((v,i)=>v>0?i:-1)));
  const maxY=Math.max(1,...series.flatMap(s=>s.values));
  const W=620,H=184,left=30,right=W-8,top=12,base=146;
  const sx=(slot)=>left+(right-left)*slot/Math.max(1,maxSlot);
  const sy=(v)=>base-(base-top)*v/maxY;
  const wrap=document.createElement('div');wrap.className='session-trend';
  const legend=document.createElement('div');legend.className='session-legend';
  const palette=['#1b6c80','#2f855a','#9334e6','#c4884a','#475569','#0e7490','#7c3aed','#b45309','#0369a1','#4d7c0f'];
  const selected=sessionChartState.selected;
  series.forEach((s,i)=>{
    const sw=document.createElement('i');sw.style.background=palette[i%palette.length];
    const item=document.createElement('button');item.type='button';
    item.setAttribute('aria-pressed',String(selected===null||selected===s.id));
    item.title=EN?'Click to show only this series; click again to show all':'点击只看这一条；再点恢复全部';
    item.appendChild(sw);item.appendChild(document.createTextNode(s.label));
    item.onclick=()=>{
      sessionChartState.selected=sessionChartState.selected===s.id?null:s.id;
      renderSessionChart(sessionChartState.rows,sessionChartState.nodes);
    };
    legend.appendChild(item);
  });
  wrap.appendChild(legend);
  const svg=svgEl('svg',{viewBox:'0 0 '+W+' '+H,role:'img','aria-label':EN?'Session creations per node in 5-minute buckets':'每节点 5 分钟会话创建数量',preserveAspectRatio:'xMidYMid meet'});
  for(let i=0;i<=2;i++){
    const v=maxY*i/2,y=sy(v);
    svg.appendChild(svgEl('line',{x1:left,y1:y,x2:right,y2:y,stroke:'#e3e8eb','stroke-width':1}));
    svg.appendChild(svgEl('text',{x:left-6,y:y+3,fill:'#66717a','font-size':10,'text-anchor':'end'},String(Math.round(v))));
  }
  const step=12;
  for(let slot=0;slot<=maxSlot;slot+=step){
    const hour=Math.floor(slot/12);
    svg.appendChild(svgEl('text',{x:sx(slot),y:base+17,fill:'#66717a','font-size':10,'text-anchor':'middle'},pad2(hour)));
  }
  svg.appendChild(svgEl('line',{x1:left,y1:base,x2:right,y2:base,stroke:'#d8dee2','stroke-width':1}));
  series.forEach((s,i)=>{
    const color=palette[i%palette.length];
    const visible=selected===null||selected===s.id;
    const points=s.values.slice(0,maxSlot+1).map((v,slot)=>[sx(slot),sy(v)]);
    const path=svgEl('path',{d:points.map((p,j)=>(j?'L':'M')+p[0].toFixed(1)+' '+p[1].toFixed(1)).join(' '),fill:'none',stroke:color,'stroke-width':visible?1.8:1.5,opacity:visible?1:0.14});
    svg.appendChild(path);
    points.forEach((p,slot)=>{
      const v=s.values[slot];
      if(v>0){
        const dot=svgEl('circle',{cx:p[0],cy:p[1],r:2.4,fill:color,opacity:visible?1:0.14});
        dot.appendChild(svgEl('title',{},s.label+' · '+pad2(Math.floor(slot/12))+':'+pad2((slot%12)*5)+' · '+v));
        svg.appendChild(dot);
      }
    });
  });
  const hoverLine=svgEl('line',{class:'session-hover-line',x1:left,y1:top,x2:left,y2:base,opacity:0});
  svg.appendChild(hoverLine);
  const hit=svgEl('rect',{class:'session-hit',x:left,y:top,width:right-left,height:base-top});
  svg.appendChild(hit);
  const tip=document.createElement('div');tip.className='session-tooltip';wrap.appendChild(tip);
  const showTip=(ev)=>{
    const r=svg.getBoundingClientRect();
    if(!r.width)return;
    const px=(ev.clientX-r.left)*W/r.width;
    const slot=Math.max(0,Math.min(maxSlot,Math.round((px-left)/(right-left)*maxSlot)));
    const x=sx(slot);
    hoverLine.setAttribute('x1',x);hoverLine.setAttribute('x2',x);hoverLine.setAttribute('opacity',1);
    const visible=series.filter(s=>selected===null||selected===s.id);
    let rowsHtml='';
    for(const s of visible){
      const i=series.indexOf(s),value=s.values[slot]||0;
      rowsHtml+='<div class="tip-row"><i style="background:'+palette[i%palette.length]+'"></i><span>'+esc(s.label)+'</span><b>'+value+'</b></div>';
    }
    tip.innerHTML='<div class="tip-time">'+pad2(Math.floor(slot/12))+':'+pad2((slot%12)*5)+'</div>'+rowsHtml;
    tip.style.display='block';
    const wr=wrap.getBoundingClientRect();
    let tx=ev.clientX-wr.left+12;
    if(tx+tip.offsetWidth+8>wr.width)tx=ev.clientX-wr.left-tip.offsetWidth-12;
    if(tx<0)tx=0;
    let ty=ev.clientY-wr.top+12;
    if(ty+tip.offsetHeight+4>wr.height)ty=ev.clientY-wr.top-tip.offsetHeight-12;
    if(ty<0)ty=0;
    tip.style.left=tx+'px';tip.style.top=ty+'px';
  };
  svg.addEventListener('pointermove',showTip);
  svg.addEventListener('pointerleave',()=>{tip.style.display='none';hoverLine.setAttribute('opacity',0);});
  wrap.appendChild(svg);
  host.appendChild(wrap);
}
async function refresh(){
  try{
    const day=dayInTZ();
    const [n,t,tr,st,tel]=await Promise.all([
      mgrAPI('nodes/list',{}),
      mgrAPI('topology/get',{}),
      mgrAPI('traffic/query',{day,timezone:TZ}),
      mgrAPI('sessions/stat',{day,timezone:TZ}),
      mgrAPI('sessions/list',{limit:5}),
    ]);
    const nodes=n.nodes||[], drains=n.drains||{};
    document.getElementById('k-nodes').textContent=nodes.length;
    document.getElementById('k-services').textContent=nodes.filter(x=>x.type==='embed'&&x.service).length;
    document.getElementById('k-gateways').textContent=nodes.filter(x=>x.type==='embed'&&x.gateway).length;
    document.getElementById('k-proxies').textContent=nodes.filter(x=>x.type==='proxy').length;
    let draining=0;
    for(const k of Object.keys(drains)){if(drains[k])draining++;}
    document.getElementById('k-draining').textContent=draining;
    document.getElementById('k-edges').textContent=(t.edges||[]).filter(e=>Number(e.loss||0)<1).length;
    const statRows=st.rows||[];
    let created=0;for(const row of statRows)created+=Number(row.session_created||0);
    document.getElementById('k-sessions').textContent=created;
    document.getElementById('k-traffic').textContent=fmtBytes(Number(tr.in_bytes||0)+Number(tr.out_bytes||0));
    renderNodeChart(nodes,drains);
    renderTrafficChart(tr);
    renderSessionChart(statRows,nodes);
    const stb=document.getElementById('session-rows');stb.innerHTML='';
    for(const x of (tel.sessions||[]).slice(0,5)){
      const tr=document.createElement('tr');
      const route=(x.nodes||[]).join('→');
      tr.innerHTML='<td class="mono">'+sessionTime(Number(x.start||0)*1000)+'</td><td class="mono">'+esc(route)+'</td><td class="num">'+fmtBytes(Number(x.in_bytes||0)+Number(x.out_bytes||0))+'</td>';
      tr.style.cursor='pointer';tr.onclick=()=>{location.href='/cloudnet/mgr/sessions?session='+encodeURIComponent(x.session_id)};
      stb.appendChild(tr);
    }
    if(!(tel.sessions||[]).length)stb.innerHTML='<tr><td colspan="3" class="empty">暂无会话</td></tr>';
  }catch(e){
    for(const id of ['node-chart','traffic-chart','session-chart']){const el=document.getElementById(id);if(el)el.innerHTML='<div class="empty">'+esc(e)+'</div>';}
  }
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
