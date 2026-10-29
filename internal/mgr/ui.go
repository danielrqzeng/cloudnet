package mgr

import "net/http"

const dashboardHTML = `<!doctype html>
<html lang="zh">
<head>
<meta charset="utf-8">
<title>CloudNet</title>
<style>
body{font-family:system-ui,-apple-system,"PingFang SC",sans-serif;margin:2rem;color:#202124}
h1{font-size:1.4rem} table{border-collapse:collapse;margin-top:1rem}
td,th{border:1px solid #dadce0;padding:.4rem .7rem;text-align:left;font-size:.9rem}
th{background:#f5f8ff} code{background:#f1f3f4;padding:.1rem .3rem;border-radius:4px}
pre{background:#f8f9fa;padding:1rem;overflow:auto;max-height:24rem}
</style>
</head>
<body>
<h1>CloudNet</h1>
<p>节点、拓扑与配置（只读视图）。</p>
<h2>节点</h2>
<table id="nodes"><thead><tr><th>ID</th><th>Index</th><th>Labels</th><th>Inner</th></tr></thead><tbody></tbody></table>
<h2>矩阵</h2>
<pre id="topology">loading…</pre>
<h2>配置</h2>
<pre id="config">loading…</pre>
<script>
async function j(u){const r=await fetch(u);if(!r.ok)throw new Error(r.status);return r.json()}
(async()=>{
  try{
    const n=await j('/api/v1/nodes');
    const tb=document.querySelector('#nodes tbody');
    for(const x of n.nodes||[]){
      const tr=document.createElement('tr');
      tr.innerHTML='<td>'+x.id+'</td><td>'+x.index+'</td><td><code>'+JSON.stringify(x.labels||{})+'</code></td><td>'+((x.inner||{}).external_addr||'')+'</td>';
      tb.appendChild(tr);
    }
    document.querySelector('#topology').textContent=JSON.stringify(await j('/api/v1/topology'),null,2);
    document.querySelector('#config').textContent=JSON.stringify(await j('/api/v1/config/probe_interval'),null,2);
  }catch(e){
    document.querySelector('#topology').textContent='error: '+e;
  }
})();
</script>
</body>
</html>`

func (s *Server) ui(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(dashboardHTML))
}
