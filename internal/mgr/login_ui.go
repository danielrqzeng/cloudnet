package mgr

import (
	"net/http"
	"strings"
)

const loginTemplate = `<!doctype html>
<html lang="{{LANG}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{TITLE}}</title>
<style>
:root{--ink:#17211f;--muted:#697571;--ground:#e9eeea;--sheet:#fbfcf9;--line:#cfd9d3;--accent:#1b6c80;--accent-2:#d97736;--mono:"IBM Plex Mono",ui-monospace,SFMono-Regular,Menlo,monospace}
*{box-sizing:border-box}
html,body{height:100%}
body{margin:0;background:
 radial-gradient(900px 560px at 8% 0%,#dce9e2 0%,transparent 62%),
 radial-gradient(720px 480px at 100% 100%,#f3e4d7 0%,transparent 58%),
 var(--ground);
color:var(--ink);font:14px/1.55 "IBM Plex Sans",-apple-system,BlinkMacSystemFont,"PingFang SC",sans-serif}
.page{min-height:100%;display:grid;place-items:center;padding:34px 22px}
.wrap{width:min(980px,100%);display:grid;grid-template-columns:1.05fr .95fr;background:var(--sheet);border:1px solid var(--line);border-radius:18px;overflow:hidden;box-shadow:0 24px 70px rgba(23,33,31,.10)}
.left{position:relative;padding:38px 40px;background:
 linear-gradient(135deg,rgba(27,108,128,.08),transparent 55%),
 repeating-linear-gradient(0deg,transparent 0 31px,rgba(27,108,128,.055) 31px 32px),
 repeating-linear-gradient(90deg,transparent 0 31px,rgba(27,108,128,.055) 31px 32px),
 #f7faf7;border-right:1px solid var(--line);display:flex;flex-direction:column;justify-content:space-between;min-height:470px}
.brand{display:flex;align-items:center;gap:10px;font-weight:800;letter-spacing:-.02em;color:#123f49}
.mark{width:30px;height:30px;border:1.5px solid #1b6c80;border-radius:9px;display:grid;place-items:center;background:#fff;position:relative}
.mark:after{content:"";width:11px;height:11px;border:1.5px solid #d97736;border-radius:50%;position:absolute;right:-4px;bottom:-4px;background:#fbfcf9}
h1{font-size:34px;line-height:1.12;letter-spacing:-.03em;margin:0 0 12px;max-width:9ch}
.lede{margin:0;color:#4f5d58;max-width:32ch}
.foot{font:11px/1.5 var(--mono);letter-spacing:.06em;color:#6d7b75;text-transform:uppercase}
.right{padding:38px 38px 34px;display:flex;flex-direction:column;justify-content:center}
.kicker{font:700 10px/1 var(--mono);letter-spacing:.16em;color:var(--accent);text-transform:uppercase;margin-bottom:20px}
label{display:block;font-size:12px;font-weight:650;color:#3d4b46;margin:14px 0 6px}
input,select{width:100%;font:inherit;border:1px solid #bfcbc4;border-radius:9px;padding:11px 12px;background:#fff;color:var(--ink);outline:none}
input:focus,select:focus{border-color:var(--accent);box-shadow:0 0 0 3px rgba(27,108,128,.12)}
button{width:100%;margin-top:20px;padding:12px;border:0;border-radius:9px;background:var(--accent);color:#fff;font:700 14px/1 inherit;cursor:pointer;letter-spacing:.01em}
button:hover{background:#155a6b}
button:disabled{opacity:.6;cursor:wait}
.err{min-height:19px;margin:12px 0 0;color:#a33a25;font-size:12.5px}
.hint{margin:16px 0 0;color:var(--muted);font-size:12px}
.lang{display:flex;justify-content:flex-end;margin-bottom:4px}
.lang select{width:auto;padding:5px 8px;font-size:12px;border-radius:7px;background:#f5f8f4}
@media(max-width:780px){.wrap{grid-template-columns:1fr}.left{min-height:220px;padding:26px 24px;border-right:0;border-bottom:1px solid var(--line)}h1{font-size:26px;max-width:none}.right{padding:26px 24px 30px}.page{padding:16px}}
</style>
</head>
<body>
<div class="page">
<main class="wrap">
  <section class="left">
    <div>
      <div class="brand"><span class="mark"></span><span>CloudNet</span></div>
      <div style="height:48px"></div>
      <h1>{{HERO}}</h1>
      <p class="lede">{{SUB}}</p>
    </div>
    <div class="foot">overlay mesh · management plane</div>
  </section>
  <section class="right">
    <div class="lang"><select id="lang" aria-label="language" onchange="setLang(this.value)"><option value="zh"{{ZH_SEL}}>中文</option><option value="en"{{EN_SEL}}>English</option></select></div>
    <div class="kicker">CloudNet / Sign in</div>
    <form id="form" autocomplete="on">
      <label for="username">{{USER}}</label>
      <input id="username" name="username" autocomplete="username" required autofocus>
      <label for="password">{{PASSWORD}}</label>
      <input id="password" name="password" type="password" autocomplete="current-password" required>
      <button id="submit" type="submit">{{SUBMIT}}</button>
      <p class="err" id="err" role="alert"></p>
    </form>
    <p class="hint">{{HINT}}</p>
  </section>
</main>
</div>
<script>
const lang={{LANG_JSON}};
const i18n={{I18N_JSON}};
const t=(k)=>i18n[k]||k;
function setLang(v){document.cookie='mgr_lang='+v+'; Path=/; Max-Age=31536000; SameSite=Lax';location.reload();}
function loginRequestID(){
  if(window.crypto&&typeof window.crypto.randomUUID==='function')return window.crypto.randomUUID().replace(/-/g,'');
  const b=new Uint8Array(16);
  if(window.crypto&&window.crypto.getRandomValues)window.crypto.getRandomValues(b);else for(let i=0;i<16;i++)b[i]=Math.floor(Math.random()*256);
  return Array.from(b,x=>('0'+x.toString(16)).slice(-2)).join('');
}
document.getElementById('form').addEventListener('submit',async(e)=>{
  e.preventDefault();
  const b=document.getElementById('submit'); b.disabled=true;
  document.getElementById('err').textContent='';
  try{
    const next=new URLSearchParams(location.search).get('next');
    const url='/cloudnet/mgr/api/v1/auth/login'+(next?'?next='+encodeURIComponent(next):'');
    const r=await fetch(url,{method:'POST',credentials:'same-origin',headers:{'Content-Type':'application/json'},body:JSON.stringify({request_id:loginRequestID(),time:Date.now(),data:{username:document.getElementById('username').value,password:document.getElementById('password').value}})});
    let d=null; try{d=await r.json();}catch(_){}
    const data=(d&&d.data)||{};
    if(!r.ok||!d||d.code!==0){const raw=d&&(d.msg||d.error);const msg=raw==='invalid username or password'?t('invalid_credentials'):(raw||t('invalid_credentials'));document.getElementById('err').textContent=msg;b.disabled=false;return;}
    location.replace(data.redirect||'/cloudnet/mgr/');
  }catch(err){document.getElementById('err').textContent=String(err);b.disabled=false;}
});
</script>
</body>
</html>`

func loginPage(lang Lang) string {
	zhSel, enSel := " selected", ""
	if lang == LangEN {
		zhSel, enSel = "", " selected"
	}
	sub := "登录后查看节点、拓扑与流量。"
	hero := "管理你的 overlay mesh。"
	hint := "使用 mgr 账号登录；生产环境请覆盖默认密码。"
	if lang == LangEN {
		sub = "Nodes, topology, and traffic behind one sign-in."
		hero = "Operate your overlay mesh."
		hint = "Use a mgr account. Override the default passwords in production."
	}
	r := strings.NewReplacer(
		"{{LANG}}", string(lang), "{{TITLE}}", T(lang, "login_title"),
		"{{HERO}}", hero, "{{SUB}}", sub, "{{USER}}", T(lang, "login_user"),
		"{{PASSWORD}}", T(lang, "login_password"), "{{SUBMIT}}", T(lang, "login_submit"),
		"{{HINT}}", hint, "{{ZH_SEL}}", zhSel, "{{EN_SEL}}", enSel,
		"{{LANG_JSON}}", strconvQuote(string(lang)), "{{I18N_JSON}}", i18nJSON(lang),
	)
	return r.Replace(loginTemplate)
}

func (s *Server) loginUI(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.sessionFromRequest(r); ok {
		http.Redirect(w, r, "/cloudnet/mgr/", http.StatusFound)
		return
	}
	lang := langFromRequest(r)
	if raw := r.URL.Query().Get("lang"); raw != "" && Lang(raw).valid() {
		langCookie(w, r, lang)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(loginPage(lang)))
}

func (s *Server) pageLang(w http.ResponseWriter, r *http.Request) Lang {
	lang := langFromRequest(r)
	if raw := r.URL.Query().Get("lang"); raw != "" && Lang(raw).valid() {
		langCookie(w, r, lang)
	}
	return lang
}
