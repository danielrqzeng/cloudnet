package mgr

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

const configHTML = `<!doctype html>
<html lang="zh">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>CloudNet · Config</title>
<style>` + consoleCSS + `</style>
</head>
<body>
{{NAV}}
<div class="page">
  <header class="page-head">
    <div><h1>配置</h1><p class="lede">签发节点加入令牌、吊销证书与写入配置。只有管理员可以操作。</p></div>
  </header>
  <p id="config-note" class="hint" hidden>当前角色只能查看，配置操作需要管理员权限。</p>
  <section class="panel" id="config-panel">
    <div class="admin-grid">
      <div class="line"><input id="node" placeholder="node id" aria-label="node id"> <input id="ttl" type="number" value="3600" style="width:96px" aria-label="ttl seconds"> <span class="hint">秒</span> <button onclick="issue()">签发 Join Token</button></div>
      <div class="line"><input id="serial" placeholder="certificate serial (hex)" aria-label="certificate serial"> <button class="ghost" onclick="revoke()">吊销证书</button></div>
      <div aria-label="cluster config">
        <div class="cfg-row"><div><strong>probe_interval_second</strong><p class="hint">探测间隔，1–3600 秒</p></div><input id="cfg-probe" type="number" min="1" max="3600" aria-label="probe_interval_second"><span id="cfg-probe-source" class="hint"></span><button class="ghost" onclick="saveConfig('probe_interval_second')">保存</button><button class="ghost" onclick="deleteConfig('probe_interval_second')">删除</button></div>
        <div class="cfg-row"><div><strong>path_probe_interval_second</strong><p class="hint">路径探测间隔，1–3600 秒</p></div><input id="cfg-path" type="number" min="1" max="3600" aria-label="path_probe_interval_second"><span id="cfg-path-source" class="hint"></span><button class="ghost" onclick="saveConfig('path_probe_interval_second')">保存</button><button class="ghost" onclick="deleteConfig('path_probe_interval_second')">删除</button></div>
        <div class="cfg-row"><div><strong>drain_default_second</strong><p class="hint">优雅下线默认窗口，30–86400 秒，默认 300</p></div><input id="cfg-drain" type="number" min="30" max="86400" aria-label="drain_default_second"><span id="cfg-drain-source" class="hint"></span><button class="ghost" onclick="saveConfig('drain_default_second')">保存</button><button class="ghost" onclick="deleteConfig('drain_default_second')">删除</button></div>
      </div>
      <pre id="result">ready</pre>
    </div>
  </section>
</div>
<script>` + consoleJS + `
const result=document.getElementById('result');
const ROLE=window.__MGR_ROLE__||'viewer';
const canAdmin=ROLE==='admin';
if(!canAdmin){
  document.getElementById('config-note').hidden=false;
  document.getElementById('config-panel').hidden=true;
}
async function call(method,path,body){
  const r=await fetch(path,{method,credentials:'same-origin',headers:{'Content-Type':'application/json'},body:body?JSON.stringify(body):undefined});
  if(r.status===401){location.replace('/login');return;}
  const text=await r.text();
  result.textContent=r.status+' '+text;
  return r;
}
function issue(){call('POST','/api/v1/join-tokens',{node_id:document.getElementById('node').value,ttl_seconds:parseInt(document.getElementById('ttl').value||'3600',10)});}
function revoke(){call('POST','/api/v1/revoke',{serial:document.getElementById('serial').value});}
const cfg={probe_interval_second:['cfg-probe','cfg-probe-source'],path_probe_interval_second:['cfg-path','cfg-path-source'],drain_default_second:['cfg-drain','cfg-drain-source']};
async function loadConfig(key){
  try{const r=await fetch('/api/v1/config/'+encodeURIComponent(key),{credentials:'same-origin'});if(r.status===401){location.replace('/login');return;}const d=await r.json();const [id,src]=cfg[key];document.getElementById(id).value=d.value||'';document.getElementById(src).textContent=d.source||'';}catch(e){}
}
function loadAllConfig(){for(const k of Object.keys(cfg))loadConfig(k);}
async function saveConfig(key){
  const input=document.getElementById(cfg[key][0]);
  const r=await call('PUT','/api/v1/config/'+encodeURIComponent(key),{value:input.value});
  if(r&&r.ok)loadConfig(key);
}
async function deleteConfig(key){
  const r=await call('DELETE','/api/v1/config/'+encodeURIComponent(key));
  if(r&&r.ok)loadConfig(key);
}
loadAllConfig();
</script>
</body>
</html>`

const nodesHTML = `<!doctype html>
<html lang="zh">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>CloudNet · Nodes</title>
<style>` + consoleCSS + `</style>
</head>
<body>
{{NAV}}
<div class="page" data-drain-default="{{DRAIN_DEFAULT}}">
  <header class="page-head">
    <div><h1>节点</h1><p class="lede">查看节点状态并执行优雅下线。下线中的节点不再承接新流量；到 N 关闭现有会话，到 2N 自动退出。</p></div>
    <button class="ghost" onclick="refreshNodes()">刷新</button>
  </header>
  <div class="table-wrap"><table>
    <thead><tr><th>节点</th><th>类型</th><th class="num">Index</th><th>内网地址</th><th>状态</th><th>操作</th><th>详情</th></tr></thead>
    <tbody id="node-rows"></tbody>
  </table></div>
  <section id="node-detail" class="detail-box" hidden>
    <div class="section-head"><h2 id="node-detail-title">节点详情</h2><button class="ghost" onclick="document.getElementById('node-detail').hidden=true">收起</button></div>
    <div id="node-detail-body" class="table-wrap"></div>
  </section>
</div>
<script>` + consoleJS + `
const ROLE=window.__MGR_ROLE__||'viewer';
const canOperate=ROLE==='admin'||ROLE==='operator';
async function call(method,path,body){
  const r=await fetch(path,{method,credentials:'same-origin',headers:{'Content-Type':'application/json'},body:body?JSON.stringify(body):undefined});
  if(r.status===401){location.replace('/login');return;}
  if(!r.ok){const t=await r.text();alert('请求失败 '+r.status+' '+t);return;}
  refreshNodes();
}
function drain(index,name){
  const raw=prompt('优雅下线窗口 N（秒）；到 N 停新流量并断已有会话，到 2N 自动退出',document.querySelector('.page').dataset.drainDefault||'300');
  if(raw===null)return;
  const body={};
  if(raw.trim()!==''){
    const n=parseInt(raw,10);
    if(!n||n<30){alert('N 至少 30 秒');return;}
    body.grace_seconds=n;
  }
  call('POST','/api/v1/nodes/'+encodeURIComponent(index)+'/drain',body);
}
function undrain(index){call('DELETE','/api/v1/nodes/'+encodeURIComponent(index)+'/drain');}
function detailValue(v){return typeof v==='string'?v:JSON.stringify(v);}
async function showNode(id){
  try{
    const n=await getJSON('/api/v1/nodes/'+encodeURIComponent(id));
    const rows=[];
    const add=(k,v)=>{if(v!==undefined&&v!==null&&v!=='')rows.push('<tr><th>'+esc(k)+'</th><td>'+esc(detailValue(v))+'</td></tr>');};
    add('注册状态',n.registered?'已注册':'仅拓扑发现');
    add('Index',n.index);
    add('类型',n.type);
    add('Region',n.region);
    add('External IP',n.external_ip);
    add('Internal IP',n.internal_ip);
    const inner=n.inner||{};
    add('Inner Scheme',inner.scheme);
    add('External Addr',inner.external_addr);
    add('Internal Addr',inner.internal_addr);
    add('Service',(n.service||[]).length?n.service:null);
    add('Access',(n.access||[]).length?n.access:null);
    add('Labels',n.labels&&Object.keys(n.labels).length?n.labels:null);
    document.getElementById('node-detail-title').textContent=id+' 详情';
    document.getElementById('node-detail-body').innerHTML='<table>'+rows.join('')+'</table>';
    document.getElementById('node-detail').hidden=false;
  }catch(e){alert('详情加载失败：'+e);}
}
async function refreshNodes(){
  try{
    const n=await getJSON('/api/v1/nodes');
    const drains=n.drains||{};
    const tb=document.getElementById('node-rows');tb.innerHTML='';
    for(const x of n.nodes||[]){
      const d=drains[String(x.index)]||drains[x.index];
      const closeLeft=d?Math.max(0,Math.round((new Date(d.close_at)-Date.now())/1000)):0;
      const status=d?'<span class="tag on"><i class="dot"></i>draining · '+closeLeft+'s 后关闭</span>':'<span class="tag"><i class="dot"></i>accepting</span>';
      const canDrain=canOperate&&["proxy","endpoint"].includes(x.type);
      const action=!canDrain?'<span class="hint" style="margin:0">—</span>':(d?'<button class="ghost" onclick="undrain(\''+x.index+'\')">取消</button>':'<button class="ghost" onclick="drain(\''+x.index+'\',\''+esc(x.id)+'\')">下线</button>');
      const tr=document.createElement('tr');
      tr.innerHTML='<td><strong>'+esc(x.id)+'</strong></td><td>'+esc(x.type||'—')+'</td><td class="num">'+x.index+'</td><td class="mono">'+esc((x.inner||{}).external_addr||'—')+'</td><td>'+status+'</td><td>'+action+'</td><td><button class="ghost" onclick="showNode(\''+esc(x.id)+'\')">详情</button></td>';
      tb.appendChild(tr);
    }
    if(!(n.nodes||[]).length)tb.innerHTML='<tr><td colspan="7" class="empty">暂无节点</td></tr>';
  }catch(e){document.getElementById('node-rows').innerHTML='<tr><td colspan="7" class="empty">加载失败：'+esc(e)+'</td></tr>';}
}
refreshNodes();
</script>
</body>
</html>`

const sessionsHTML = `<!doctype html>
<html lang="zh">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>CloudNet · Session statistics</title>
<style>` + consoleCSS + `
.stat-filter{display:flex;gap:10px;align-items:end;flex-wrap:wrap;margin-bottom:16px}
.stat-filter label{display:flex;flex-direction:column;gap:4px;font-size:12px;color:var(--muted)}
.stat-filter input,.stat-filter select{font:13px/1.2 "IBM Plex Sans",system-ui,-apple-system,"PingFang SC",sans-serif;border:1px solid var(--rule);background:var(--surface);color:var(--ink);border-radius:7px;padding:.4rem .55rem;min-width:120px}
.stat-filter input[type=date]{min-width:150px}
</style>
</head>
<body>
{{NAV}}
<div class="page">
  <header class="page-head">
    <div><h1>会话统计</h1><p class="lede">按 5 分钟桶统计 endpoint 会话；只统计 endpoint 作为终端的会话。</p></div>
    <button class="ghost" onclick="refreshStats()">刷新</button>
  </header>
  <section class="panel">
    <div class="stat-filter">
      <label><span>日期</span><input id="stat-day" type="date"></label>
      <label><span>小时</span><select id="stat-hour"><option value="">全部小时</option></select></label>
      <label><span>节点</span><select id="stat-node"><option value="">全部节点</option></select></label>
      <button onclick="refreshStats()">查询</button>
    </div>
    <div class="table-wrap"><table>
      <thead><tr><th>时间</th><th>endpoint</th><th class="num">会话创建</th><th class="num">会话关闭</th><th class="num">自生包</th><th class="num">自生字节</th><th class="num">网外包</th><th class="num">网外字节</th></tr></thead>
      <tbody id="stat-rows"></tbody>
    </table></div>
    <p id="stat-note" class="hint"></p>
  </section>
</div>
<script>` + consoleJS + `
const TZ=window.__MGR_TZ__||'Asia/Shanghai';
const EN=window.__MGR_LANG__==='en';
const pad=n=>String(n).padStart(2,'0');
const todayInTZ=()=>new Intl.DateTimeFormat('en-CA',{timeZone:TZ,year:'numeric',month:'2-digit',day:'2-digit'}).format(new Date());
function loadHours(){
  const sel=document.getElementById('stat-hour');
  for(let h=0;h<24;h++){const o=document.createElement('option');o.value=String(h);o.textContent=pad(h);sel.appendChild(o);}
}
async function loadNodes(){
  const sel=document.getElementById('stat-node');
  try{
    const d=await getJSON('/api/v1/nodes');
    for(const n of (d.nodes||[])){
      if(n.type&&n.type!=='endpoint')continue;
      const o=document.createElement('option');o.value=String(n.index);o.textContent=n.id||('endpoint-'+n.index);sel.appendChild(o);
    }
  }catch(e){}
}
async function refreshStats(){
  const dayEl=document.getElementById('stat-day');
  if(!dayEl.value)dayEl.value=todayInTZ();
  const hour=document.getElementById('stat-hour').value;
  const node=document.getElementById('stat-node').value;
  const params=new URLSearchParams({tz:TZ,day:dayEl.value});
  if(hour!=='')params.set('hour',hour);
  if(node!=='')params.set('node',node);
  const tb=document.getElementById('stat-rows');
  try{
    const d=await getJSON('/api/v1/stat?'+params.toString());
    tb.innerHTML='';
    for(const r of (d.rows||[])){
      const tr=document.createElement('tr');
      const t=(r.time||'').slice(11,16);
      tr.innerHTML='<td class="mono">'+esc(t)+'</td><td class="mono">'+esc(r.node_label||r.node_id)+'</td><td class="num">'+Number(r.session_created||0)+'</td><td class="num">'+Number(r.session_closed||0)+'</td><td class="num">'+Number(r.self_packets||0)+'</td><td class="num">'+fmtBytes(r.self_bytes)+'</td><td class="num">'+Number(r.external_packets||0)+'</td><td class="num">'+fmtBytes(r.external_bytes)+'</td>';
      tb.appendChild(tr);
    }
    if(!(d.rows||[]).length)tb.innerHTML='<tr><td colspan="8" class="empty">'+(EN?'No session buckets in this period':'该时间段没有会话桶')+'</td></tr>';
    document.getElementById('stat-note').textContent=(EN?'Timezone: ':'时区：')+(d.timezone||TZ)+(EN?' · 5-minute buckets by session creation time.':' · 按会话创建时间归入 5 分钟桶。');
  }catch(e){
    tb.innerHTML='<tr><td colspan="8" class="empty">'+(EN?'Load failed: ':'加载失败：')+esc(e)+'</td></tr>';
  }
}
loadHours();
loadNodes().then(()=>{
  const p=new URLSearchParams(location.search);
  document.getElementById('stat-day').value=p.get('day')||todayInTZ();
  document.getElementById('stat-hour').value=p.get('hour')||'';
  document.getElementById('stat-node').value=p.get('node')||'';
  refreshStats();
});
</script>
</body>
</html>`

func (s *Server) pageHTML(w http.ResponseWriter, r *http.Request, page, active string) {
	sess, _ := sessionOf(r)
	lang := s.pageLang(w, r)
	_, tz := timezoneFromRequest(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write([]byte(localizeHTML(withNav(page, active, sess, lang, tz), lang)))
}

func (s *Server) configUI(w http.ResponseWriter, r *http.Request) {
	s.pageHTML(w, r, configHTML, "config")
}
func (s *Server) nodesUI(w http.ResponseWriter, r *http.Request) {
	def := 300
	if s.config != nil {
		def = s.config.Int(r.Context(), types.ConfigDrainDefaultSecond, 300)
	}
	if def < 30 || def > 86400 {
		def = 300
	}
	page := strings.ReplaceAll(nodesHTML, "{{DRAIN_DEFAULT}}", strconv.Itoa(def))
	s.pageHTML(w, r, page, "nodes")
}
func (s *Server) sessionsUI(w http.ResponseWriter, r *http.Request) {
	s.pageHTML(w, r, sessionsHTML, "sessions")
}
