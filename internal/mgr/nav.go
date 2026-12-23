package mgr

import "strings"

// mgrNav 返回所有 mgr 页面共用的左侧主导航。每个入口都是独立页面。
func mgrNav(active string, user LoginSession, lang Lang, tz string) string {
	items := []struct {
		key   string
		label string
		href  string
	}{
		{"overview", T(lang, "overview"), "/cloudnet/mgr/"},
		{"config", T(lang, "config"), "/cloudnet/mgr/config"},
		{"nodes", T(lang, "nodes"), "/cloudnet/mgr/nodes"},
		{"topology", T(lang, "topology"), "/cloudnet/mgr/topology"},
		{"traffic", T(lang, "traffic"), "/cloudnet/mgr/traffic"},
		{"sessions", T(lang, "sessions"), "/cloudnet/mgr/sessions"},
	}
	zhSel, enSel := " selected", ""
	if lang == LangEN {
		zhSel, enSel = "", " selected"
	}
	var b strings.Builder
	b.WriteString(`<style>
.mgr-nav{position:fixed;inset:0 auto 0 0;z-index:30;width:216px;display:flex;flex-direction:column;gap:22px;padding:22px 14px 16px;background:#fff;border-right:1px solid #d8dee2;font:13px/1.4 "IBM Plex Sans",system-ui,-apple-system,"PingFang SC",sans-serif;overflow-y:auto}
.mgr-nav *{box-sizing:border-box}
.mgr-nav .brand{display:flex;align-items:baseline;gap:7px;font-weight:700;color:#1b6c80;text-decoration:none;padding:4px 10px;margin:0;letter-spacing:-.01em;white-space:nowrap}
.mgr-nav .brand-sub{font:10px/1 "IBM Plex Mono",ui-monospace,monospace;letter-spacing:.08em;color:#8a969c;font-weight:500}
.mgr-nav .nav-links{display:flex;flex-direction:column;gap:3px}
.mgr-nav .nav-links a{display:flex;align-items:center;min-height:36px;padding:0 12px;border-radius:8px;color:#4b555c;text-decoration:none;white-space:nowrap}
.mgr-nav .nav-links a:hover{background:#f4f6f7;color:#1b1d1f}
.mgr-nav .nav-links a.active{background:#e5f1f3;color:#14515f;font-weight:600}
.mgr-nav .nav-foot{margin-top:auto;display:flex;flex-direction:column;gap:9px;padding-top:14px;border-top:1px solid #edf0f2}
.mgr-nav .nav-field{display:flex;flex-direction:column;gap:4px;font-size:11px;color:#66717a;letter-spacing:.02em}
.mgr-nav .nav-field span{padding-left:2px}
.mgr-nav select{width:100%;font:12px/1.2 "IBM Plex Sans",system-ui;border:1px solid #d8dee2;background:#fff;color:#3d4b46;border-radius:7px;padding:.32rem .4rem;max-width:none}
.mgr-nav .who{font-size:12px;color:#66717a;white-space:nowrap;padding:2px 2px 0;overflow:hidden;text-overflow:ellipsis}
.mgr-nav .who b{color:#1b1d1f;font-weight:600}
.mgr-nav button{width:100%;font:12px/1.2 "IBM Plex Sans",system-ui;border:1px solid #d8dee2;background:#fff;color:#4b555c;border-radius:7px;padding:.42rem .5rem;cursor:pointer}
.mgr-nav button:hover{border-color:#1b6c80;color:#1b6c80}
.mgr-nav ~ .frame{margin:24px 20px 48px 216px;max-width:1320px}
.mgr-nav ~ header{margin:24px 24px 0 calc(216px + 24px)}
.mgr-nav ~ main{margin-left:216px}
body.tv .mgr-nav ~ header{margin:1.5rem 1.5rem 0}
body.tv .mgr-nav ~ main{margin-left:0}

@media(max-width:600px){
  .mgr-nav{gap:6px;padding:8px 12px}
  .mgr-nav .nav-foot{order:4;flex:0 0 100%;min-width:0;justify-content:flex-start;flex-wrap:wrap;gap:6px;padding-top:6px;border-top:1px solid #edf0f2}
  .mgr-nav .who{display:none}
  .mgr-nav select{width:92px;max-width:92px;min-width:0}
  .mgr-nav button{width:auto;padding:.34rem .55rem}
}
@media(max-width:900px){
  .mgr-nav{position:sticky;top:0;inset:auto;width:auto;height:auto;max-height:none;flex-direction:row;flex-wrap:wrap;align-items:center;gap:8px;padding:10px 14px;border-right:0;border-bottom:1px solid #d8dee2;overflow:visible}
  .mgr-nav .brand{padding:0 4px;margin-right:2px}
  .mgr-nav .nav-links{flex-direction:row;flex:1;min-width:0;overflow-x:auto;gap:2px;order:3;flex-basis:100%}
  .mgr-nav .nav-links a{min-height:32px;padding:0 10px}
  .mgr-nav .nav-foot{margin:0;padding:0;border:0;flex-direction:row;align-items:center;gap:6px}
  .mgr-nav .nav-field{flex-direction:row;align-items:center;gap:4px}
  .mgr-nav .nav-field span{display:none}
  .mgr-nav select{width:auto;max-width:112px}
  .mgr-nav .who{display:none}
  .mgr-nav button{width:auto;padding:.32rem .45rem}
  .mgr-nav ~ .frame{margin:16px 14px 32px;max-width:none}
  .mgr-nav ~ header{margin:14px 14px 0}
  .mgr-nav ~ main{margin-left:0}
  body.tv .mgr-nav ~ header{margin:.75rem .75rem 0}
  body.tv .mgr-nav ~ main{margin-left:0}
}
.mgr-nav ~ .frame,.mgr-nav ~ header,.mgr-nav ~ main{scroll-margin-top:24px}
</style>
<aside class="mgr-nav" aria-label="主导航" data-role="` + string(user.Role) + `">
<a class="brand" href="/cloudnet/mgr/">CloudNet<span class="brand-sub">OPERATIONS</span></a>
<nav class="nav-links" aria-label="主导航">`)
	for _, it := range items {
		cls := ""
		if it.key == active {
			cls = ` class="active" aria-current="page"`
		}
		b.WriteString(`<a href="` + it.href + `" data-key="` + it.key + `"` + cls + `>` + it.label + `</a>`)
	}
	b.WriteString(`</nav>`)
	b.WriteString(`<div class="nav-foot">`)
	b.WriteString(`<label class="nav-field"><span>` + T(lang, "language") + `</span><select id="mgr-lang" aria-label="language" onchange="mgrSetLang(this.value)">`)
	b.WriteString(`<option value="zh"` + zhSel + `>中文</option><option value="en"` + enSel + `>English</option></select>`)
	b.WriteString(`</label>`)
	b.WriteString(`<label class="nav-field"><span>` + T(lang, "timezone") + `</span><select id="mgr-tz" aria-label="timezone" onchange="mgrSetTZ(this.value)"></select></label>`)
	b.WriteString(`<span class="who"><b>` + htmlEscape(user.Username) + `</b> · ` + htmlEscape(string(user.Role)) + `</span>`)
	b.WriteString(`<button type="button" onclick="mgrLogout()">` + T(lang, "logout") + `</button>`)
	b.WriteString(`</div>
</aside>
<script src="/cloudnet/mgr/assets/api.js"></script>
<script>
window.__MGR_ROLE__=` + strconvQuote(string(user.Role)) + `;window.__MGR_LANG__=` + strconvQuote(string(lang)) + `;window.__MGR_TZ__=` + strconvQuote(tz) + `;
function mgrSetLang(v){document.cookie='mgr_lang='+v+'; Path=/; Max-Age=31536000; SameSite=Lax';location.reload();}
function mgrSetTZ(v){document.cookie='mgr_tz='+encodeURIComponent(v)+'; Path=/; Max-Age=31536000; SameSite=Lax';location.reload();}
function mgrLogout(){mgrAPI('auth/logout',{}).catch(()=>{}).finally(()=>location.replace('/cloudnet/mgr/login'));}
(function(){
  const sel=document.getElementById('mgr-tz'); if(!sel) return;
  const base=['Asia/Shanghai','UTC','Asia/Tokyo','Asia/Singapore','Europe/London','Europe/Berlin','America/New_York','America/Los_Angeles'];
  let zones=base;
  try{if(Intl.supportedValuesOf) zones=Array.from(new Set(base.concat(Intl.supportedValuesOf('timeZone'))));}catch(e){}
  const cur=window.__MGR_TZ__||'Asia/Shanghai';
  if(!zones.includes(cur)) zones.unshift(cur);
  sel.innerHTML=zones.map(z=>'<option value="'+z.replace(/"/g,'&quot;')+'"'+(z===cur?' selected':'')+'>'+z+'</option>').join('');
})();
(function(){
  function key(){
    const p=location.pathname.replace(/\/+$/,'')||'/';
    return ({'/cloudnet/mgr':'overview','/cloudnet/mgr/config':'config','/cloudnet/mgr/nodes':'nodes','/cloudnet/mgr/sessions':'sessions','/cloudnet/mgr/topology':'topology','/cloudnet/mgr/traffic':'traffic'})[p]||'';
  }
  function mark(){
    const k=key();
    document.querySelectorAll('.mgr-nav .nav-links a').forEach(a=>{
      const on=a.dataset.key===k;
      a.classList.toggle('active',on);
      if(on) a.setAttribute('aria-current','page'); else a.removeAttribute('aria-current');
    });
  }
  window.addEventListener('hashchange',mark);
  if(document.readyState==='loading') document.addEventListener('DOMContentLoaded',mark); else mark();
})();
</script>
`)
	return b.String()
}

func withNav(page, active string, user LoginSession, lang Lang, tz string) string {
	return strings.Replace(page, "{{NAV}}", mgrNav(active, user, lang, tz), 1)
}

func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;").Replace(s)
}
