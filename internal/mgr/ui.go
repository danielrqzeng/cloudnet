package mgr

import "net/http"

const dashboardHTML = `<!doctype html>
<html lang="zh">
<head>
<meta charset="utf-8">
<title>CloudNet</title>
<style>
body{font-family:system-ui,-apple-system,"PingFang SC",sans-serif;margin:2rem;color:#202124}
h1{font-size:1.4rem}h2{margin-top:2rem}
table{border-collapse:collapse;margin-top:1rem}
td,th{border:1px solid #dadce0;padding:.4rem .7rem;text-align:left;font-size:.9rem}
th{background:#f5f8ff}code{background:#f1f3f4;padding:.1rem .3rem;border-radius:4px}
pre{background:#f8f9fa;padding:1rem;overflow:auto;max-height:20rem}
input,button{font:inherit;padding:.35rem .55rem;margin:.15rem}
input[type=password]{width:16rem}
</style>
</head>
<body>
<h1>CloudNet</h1>
<p>节点、拓扑与配置。管理操作需要 admin token。</p>
<p><input id="token" type="password" placeholder="admin token"> <button onclick="refresh()">刷新</button></p>

<h2>管理</h2>
<p>
  <input id="node" placeholder="node id"> <input id="ttl" type="number" value="3600" style="width:6rem"> 秒
  <button onclick="issue()">签发 Join Token</button>
</p>
<p>
  <input id="serial" placeholder="certificate serial (hex)">
  <button onclick="revoke()">吊销证书</button>
</p>
<p>
  <input id="ckey" placeholder="config key"> <input id="cval" placeholder="value">
  <button onclick="putConfig()">保存配置</button>
</p>
<pre id="result">ready</pre>

<h2>节点</h2>
<table id="nodes"><thead><tr><th>ID</th><th>Index</th><th>Labels</th><th>Inner</th></tr></thead><tbody></tbody></table>
<h2>会话</h2>
<table id="sessions"><thead><tr><th>时间</th><th>源→目标</th><th>协议</th><th>链路</th><th>耗时</th><th>字节 in/out</th><th>RTT</th><th>关闭</th></tr></thead><tbody></tbody></table>
<h3 id="session-title"></h3>
<table id="session-paths"><thead><tr><th>路径</th><th>RTT</th><th>主路径</th><th>切换</th><th>发送</th><th>重传</th><th>失败</th><th>窗口</th><th>带宽</th><th>cwnd</th><th>总窗口</th><th>RTO</th></tr></thead><tbody></tbody></table>
<table id="session-buckets"><thead><tr><th>时间</th><th>方向</th><th>字节</th><th>包</th><th>丢包</th><th>RTT</th><th>Jitter</th></tr></thead><tbody></tbody></table>

<h2>矩阵</h2>
<pre id="topology">loading…</pre>
<h2>配置</h2>
<pre id="config">loading…</pre>

<script>
const token=()=>document.getElementById('token').value;
const result=document.getElementById('result');
async function call(method,path,body){
  const r=await fetch(path,{method,headers:{'Content-Type':'application/json','Authorization':'Bearer '+token()},body:body?JSON.stringify(body):undefined});
  const text=await r.text();
  result.textContent=r.status+' '+text;
  if(r.ok) refresh();
}
function issue(){
  const node=document.getElementById('node').value;
  const ttl=parseInt(document.getElementById('ttl').value||'3600',10);
  call('POST','/api/v1/join-tokens',{node_id:node,ttl_seconds:ttl});
}
function revoke(){
  call('POST','/api/v1/revoke',{serial:document.getElementById('serial').value});
}
function putConfig(){
  const k=document.getElementById('ckey').value;
  const v=document.getElementById('cval').value;
  call('PUT','/api/v1/config/'+encodeURIComponent(k),{value:v});
}
async function showSession(id){
  const d=await (await fetch('/api/v1/sessions/'+encodeURIComponent(id))).json();
  document.querySelector('#session-title').textContent='会话 '+id;
  const pb=document.querySelector('#session-paths tbody'); pb.innerHTML='';
  for(const p of d.paths||[]){
    const tr=document.createElement('tr');
    tr.innerHTML='<td>'+p.addr+'</td><td>'+(p.rtt_ms?p.rtt_ms.toFixed(1)+'ms':'-')+'</td><td>'+(p.primary?'是':'-')+'</td><td>'+p.switches+'</td><td>'+p.sent+'</td><td>'+p.retransmits+'</td><td>'+p.failures+'</td><td>'+p.in_flight+'</td><td>'+(p.bw_kbps?p.bw_kbps.toFixed(1)+'KB/s':'-')+'</td><td>'+(p.cwnd||'-')+'</td><td>'+(p.coupled_cwnd||'-')+'</td><td>'+(p.rto_ms?p.rto_ms.toFixed(0)+'ms':'-')+'</td>';
    pb.appendChild(tr);
  }
  const tb=document.querySelector('#session-buckets tbody'); tb.innerHTML='';
  for(const b of d.buckets||[]){
    const tr=document.createElement('tr');
    tr.innerHTML='<td>'+new Date(b.start).toLocaleTimeString()+'</td><td>'+b.direction+'</td><td>'+b.bytes+'</td><td>'+b.packets+'</td><td>'+(b.loss*100).toFixed(2)+'%</td><td>'+(b.rtt_ms?b.rtt_ms.toFixed(1)+'ms':'-')+'</td><td>'+(b.jitter_ms?b.jitter_ms.toFixed(1)+'ms':'-')+'</td>';
    tb.appendChild(tr);
  }
}
async function refresh(){
  try{
    const n=await (await fetch('/api/v1/nodes')).json();
    const tb=document.querySelector('#nodes tbody'); tb.innerHTML='';
    for(const x of n.nodes||[]){
      const tr=document.createElement('tr');
      tr.innerHTML='<td>'+x.id+'</td><td>'+x.index+'</td><td><code>'+JSON.stringify(x.labels||{})+'</code></td><td>'+((x.inner||{}).external_addr||'')+'</td>';
      tb.appendChild(tr);
    }
    const ss=await (await fetch('/api/v1/sessions?limit=20')).json();
    const stb=document.querySelector('#sessions tbody'); stb.innerHTML='';
    for(const x of ss.sessions||[]){
      const tr=document.createElement('tr');
      tr.style.cursor='pointer';
      tr.onclick=()=>showSession(x.node_id+'-'+x.session);
      tr.innerHTML='<td>'+new Date(x.start).toLocaleString()+'</td><td>'+x.src_node+'→'+x.dst_node+':'+x.port+'</td><td>'+x.scheme+'</td><td>'+(x.scope||'-')+'</td><td>'+x.duration_ms+'ms</td><td>'+x.bytes_in+' / '+x.bytes_out+'</td><td>'+(x.rtt_ms?x.rtt_ms.toFixed(1)+'ms':'-')+'</td><td>'+x.close_reason+'</td>';
      stb.appendChild(tr);
    }
    document.querySelector('#topology').textContent=JSON.stringify(await (await fetch('/api/v1/topology')).json(),null,2);
    document.querySelector('#config').textContent=JSON.stringify(await (await fetch('/api/v1/config/probe_interval_second')).json(),null,2);
  }catch(e){
    document.querySelector('#topology').textContent='error: '+e;
  }
}
refresh();
</script>
</body>
</html>`

func (s *Server) ui(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(dashboardHTML))
}
