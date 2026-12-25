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
async function call(path,body){
  try{const d=await mgrAPI(path,body||{});result.textContent='200 '+JSON.stringify(d);return true;}
  catch(e){result.textContent='失败 '+e.message;return false;}
}
function issue(){call('join-tokens/create',{node_id:document.getElementById('node').value,ttl_seconds:parseInt(document.getElementById('ttl').value||'3600',10)});}
function revoke(){call('certificates/revoke',{serial:document.getElementById('serial').value});}
const cfg={probe_interval_second:['cfg-probe','cfg-probe-source'],path_probe_interval_second:['cfg-path','cfg-path-source'],drain_default_second:['cfg-drain','cfg-drain-source']};
async function loadConfig(key){
  try{const d=await mgrAPI('config/get',{key});const [id,src]=cfg[key];document.getElementById(id).value=d.value||'';document.getElementById(src).textContent=d.source||'';}catch(e){}
}
function loadAllConfig(){for(const k of Object.keys(cfg))loadConfig(k);}
async function saveConfig(key){
  const input=document.getElementById(cfg[key][0]);
  if(await call('config/set',{key,value:input.value}))loadConfig(key);
}
async function deleteConfig(key){
  if(await call('config/delete',{key}))loadConfig(key);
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
async function call(path,body){
  try{await mgrAPI(path,body||{});refreshNodes();}
  catch(e){alert('请求失败 '+e.message);}
}
function drain(index,name){
  const raw=prompt('优雅下线窗口 N（秒）；到 N 停新流量并断已有会话，到 2N 自动退出',document.querySelector('.page').dataset.drainDefault||'300');
  if(raw===null)return;
  const body={node:String(index)};
  if(raw.trim()!==''){
    const n=parseInt(raw,10);
    if(!n||n<30){alert('N 至少 30 秒');return;}
    body.grace_seconds=n;
  }
  call('nodes/drain',body);
}
function undrain(index){call('nodes/undrain',{node:String(index)});}
function detailValue(v){return typeof v==='string'?v:JSON.stringify(v);}
async function showNode(id){
  try{
    const n=await mgrAPI('nodes/get',{node:String(id)});
    const rows=[];
    const add=(k,v)=>{if(v!==undefined&&v!==null&&v!=='')rows.push('<tr><th>'+esc(k)+'</th><td>'+esc(detailValue(v))+'</td></tr>');};
    add('注册状态',n.registered?'已注册':'仅拓扑发现');
    add('Index',n.index);
    add('类型',n.type);
    add(window.__MGR_LANG__==='en'?'Service':'服务',n.service?(window.__MGR_LANG__==='en'?'Yes':'是'):null);
    add(window.__MGR_LANG__==='en'?'Gateway':'网关',n.gateway?(window.__MGR_LANG__==='en'?'Yes':'是'):null);
    add('Region',n.region);
    add(window.__MGR_LANG__==='en'?'Description':'说明',n.description);
    add('Tag list',(n.tag_list||[]).length?n.tag_list:null);
    add('External IP',n.external_ip);
    add('Internal IP',n.internal_ip);
    const inner=n.inner||{};
    add('Inner Scheme',inner.scheme);
    add('External Addr',inner.external_addr);
    add('Internal Addr',inner.internal_addr);
    add('Service',(n.service||[]).length?n.service:null);
    add('Access',(n.access||[]).length?n.access:null);
    document.getElementById('node-detail-title').textContent=id+' 详情';
    document.getElementById('node-detail-body').innerHTML='<table>'+rows.join('')+'</table>';
    document.getElementById('node-detail').hidden=false;
  }catch(e){alert('详情加载失败：'+e);}
}
async function refreshNodes(){
  try{
    const n=await mgrAPI('nodes/list',{});
    const drains=n.drains||{};
    const tb=document.getElementById('node-rows');tb.innerHTML='';
    for(const x of n.nodes||[]){
      const d=drains[String(x.index)]||drains[x.index];
      const closeLeft=d?Math.max(0,Math.round((new Date(d.close_at)-Date.now())/1000)):0;
      const status=d?'<span class="tag on"><i class="dot"></i>draining · '+closeLeft+'s 后关闭</span>':(x.online===false?'<span class="tag off"><i class="dot"></i>offline</span>':'<span class="tag"><i class="dot"></i>accepting</span>');
      const canDrain=canOperate&&(x.type==='proxy'||(x.type==='embed'&&x.gateway));
      let typeLabel=x.type||'—';
      if(x.type==='embed'){
        const en=window.__MGR_LANG__==='en';
        if(x.service&&x.gateway)typeLabel=en?'embed · service · gateway':'embed · 服务 · 网关';
        else if(x.gateway)typeLabel=en?'embed · gateway':'embed · 网关';
        else if(x.service)typeLabel=en?'embed · service':'embed · 服务';
      }
      const action=!canDrain?'<span class="hint" style="margin:0">—</span>':(d?'<button class="ghost" onclick="undrain(\''+x.index+'\')">取消</button>':'<button class="ghost" onclick="drain(\''+x.index+'\',\''+esc(x.id)+'\')">下线</button>');
      const meta=[x.region,(x.tag_list||[]).join(', '),x.description].filter(Boolean).map(esc).join(' · ');
      const nameCell='<strong>'+esc(x.id)+'</strong>'+(meta?'<div class="hint" style="margin:2px 0 0">'+meta+'</div>':'');
      const tr=document.createElement('tr');
      tr.innerHTML='<td>'+nameCell+'</td><td>'+esc(typeLabel)+'</td><td class="num">'+x.index+'</td><td class="mono">'+esc((x.inner||{}).external_addr||'—')+'</td><td>'+status+'</td><td>'+action+'</td><td><button class="ghost" onclick="showNode(\''+esc(x.id)+'\')">详情</button></td>';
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
.stat-filter input[type=datetime-local]{min-width:190px}
.head-actions{display:flex;align-items:center;gap:10px;flex-wrap:wrap}
.head-actions .hint{margin:0}
.session-records .section-head{margin-bottom:8px}
.session-records .section-head .hint{margin:2px 0 0}
.session-list-wrap{max-height:440px;overflow:auto;overscroll-behavior:contain;padding:2px 10px}
.session-list{min-width:1120px}
.session-row{cursor:pointer}
.session-row:hover{background:var(--soft)}
.session-row.selected{background:var(--accent-soft);box-shadow:inset 3px 0 0 var(--accent)}
.session-row:focus-visible{outline:2px solid var(--accent);outline-offset:-2px}
.session-row td{white-space:nowrap}
.session-row td.path-cell{white-space:normal;min-width:150px;max-width:260px;overflow-wrap:anywhere}
.session-id{overflow-wrap:anywhere}
td.missing{color:var(--muted)}
.session-inspector{margin-top:16px}
.session-inspector .section-head{margin-bottom:4px}
.detail-block{margin-top:18px;padding-top:14px;border-top:1px solid var(--rule)}
#detail-summary{margin-top:0;padding-top:0;border-top:0}
.detail-h{font-size:13px;margin:0 0 8px}
.detail-entry-note{margin:0 0 10px}
.kv-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(180px,1fr));gap:10px 18px}
.kv{min-width:0}
.kv span{display:block;font:600 10px/1.3 var(--mono);letter-spacing:.06em;text-transform:uppercase;color:var(--muted)}
.kv b{display:block;font-size:13px;font-weight:500;overflow-wrap:anywhere}
.path-grid{display:grid;gap:8px}
.path-row{display:flex;align-items:flex-start;gap:10px;flex-wrap:wrap}
.dir-badge{display:inline-flex;align-items:center;border-radius:999px;padding:3px 8px;font:600 10px/1.2 var(--mono);letter-spacing:.04em;white-space:nowrap}
.dir-badge.dir-in{background:#e5f1f3;color:#14515f}
.dir-badge.dir-out{background:#fbefe3;color:#8a4b12}
.path-nodes{font-size:12px;overflow-wrap:anywhere;word-break:break-word;min-width:0}
.path-missing,.stability-missing{color:var(--muted);font-size:13px}
.cell-stack{display:flex;flex-direction:column;gap:1px;font-size:12px;white-space:nowrap}
.detail-records-wrap{max-height:340px;overflow:auto;padding:2px 10px}
.detail-records{min-width:940px}
.stability-head{align-items:center;flex-wrap:wrap}
.stability-head .detail-h{margin:0}
.stability-seg{display:inline-flex;gap:4px}
.stability-seg button{background:var(--surface);border:1px solid var(--rule);color:var(--ink);border-radius:5px;padding:4px 9px;font-size:12px;font-weight:500}
.stability-seg button.active{background:var(--accent-soft);border-color:#b9d7dc;color:#14515f;font-weight:600}
.stability-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:16px}
.stability-card{border:1px solid var(--rule);border-radius:10px;padding:12px;min-width:0;background:var(--surface)}
.stability-card h4{font-size:12px;letter-spacing:.03em;margin:0 0 8px}
.stability-svg{width:100%;height:auto;display:block}
.stability-grid-line{stroke:#e6eaed;stroke-width:1}
.stability-axis-label,.stability-axis-time{font:10px/1 var(--mono);fill:var(--muted)}
.stability-hit{cursor:crosshair}
.stability-empty{color:var(--muted);font-size:13px;padding:18px 0}
.sample-note{margin:12px 0 0}
@media(max-width:900px){.stability-grid{grid-template-columns:1fr}.session-list-wrap{max-height:380px}}
@media(max-width:480px){.session-records,.session-inspector{padding:12px}.kv-grid{grid-template-columns:1fr 1fr;gap:8px 10px}}
</style>
</head>
<body>
{{NAV}}
<div class="page">
  <header class="page-head">
    <div><h1>会话统计</h1><p class="lede">按 5 分钟桶统计 embed 网关会话；按入口会话归属。</p></div>
    <div class="head-actions"><span id="sessions-status" class="hint" role="status" aria-live="polite"></span><button class="ghost" id="sessions-refresh" onclick="refreshAll()">刷新</button></div>
  </header>
  <section class="panel" data-stat-api="/cloudnet/mgr/api/v1/sessions/stat">
    <div class="stat-filter" id="session-top-filters" role="group" aria-label="会话统计">
      <label><span>日期</span><input id="stat-day" type="date" aria-label="日期"></label>
      <label><span>小时</span><select id="stat-hour" aria-label="小时"><option value="">全部小时</option></select></label>
      <label><span>节点</span><select id="stat-node" aria-label="节点"><option value="">全部节点</option></select></label>
      <button id="session-top-query" onclick="refreshSessionView()">查询</button>
    </div>
    <div class="node-traffic node-sessions" id="session-nodes">
      <div class="node-traffic-head">
        <h2 id="session-nodes-title">节点会话</h2>
        <div class="flow-legend"><span><i style="background:#1b6c80"></i>产生</span><span><i style="background:#c4884a"></i>处理</span></div>
      </div>
      <p class="hint" id="session-nodes-note">仅统计已完成会话；产生=入口网关，处理=目标 embed；按会话开始时间归桶。</p>
      <div id="session-nodes-chart" class="node-sessions-chart"></div>
    </div>
    <div class="table-wrap"><table>
      <thead><tr><th>时间</th><th>网关</th><th class="num">会话创建</th><th class="num">会话关闭</th><th class="num">自生包</th><th class="num">自生字节</th><th class="num">网外包</th><th class="num">网外字节</th></tr></thead>
      <tbody id="stat-rows"></tbody>
    </table></div>
    <p id="stat-note" class="hint"></p>
  </section>
  <section class="panel session-records" id="session-records" style="margin-top:16px">
    <div class="section-head">
      <div><h2>会话记录</h2><p class="hint" id="session-list-note">按 SessionID 合并入向/出向记录；点击一行查看方向记录与 5 秒稳定性。</p></div>
      <button class="ghost" id="session-list-refresh" onclick="querySessionList()">刷新</button>
    </div>
    <div class="stat-filter" id="session-list-filters" role="group" aria-label="会话记录">
      <label><span>搜索</span><input id="telemetry-q" placeholder="会话 ID / 协议" aria-label="会话 ID / 协议"></label>
      <label><span>开始</span><input id="telemetry-since" type="datetime-local" aria-label="开始"></label>
      <label><span>结束</span><input id="telemetry-until" type="datetime-local" aria-label="结束"></label>
      <label><span>条数</span><select id="telemetry-limit" aria-label="条数"><option>10</option><option>20</option><option>50</option></select></label>
      <button id="session-list-query" onclick="querySessionList()">查询</button>
    </div>
    <div class="table-wrap session-list-wrap">
      <table class="session-list" id="session-list-table">
        <thead><tr><th>会话 ID</th><th>开始时间</th><th>耗时</th><th>协议</th><th>外部来源</th><th>入口网关</th><th>目标节点</th><th>服务/端口</th><th>经过节点</th><th class="num">入向包/字节</th><th class="num">出向包/字节</th></tr></thead>
        <tbody id="telemetry-rows" aria-live="polite"></tbody>
      </table>
    </div>
  </section>
  <section class="panel session-inspector" id="session-inspector" hidden aria-labelledby="session-inspector-title">
    <div class="section-head"><h2 id="session-inspector-title">会话详情</h2><button class="ghost" onclick="closeSessionDetail()">收起</button></div>
    <div id="session-inspector-body"></div>
  </section>
</div>
<script>` + consoleJS + `</script>
<script src="/cloudnet/mgr/assets/sessions.js"></script>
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
