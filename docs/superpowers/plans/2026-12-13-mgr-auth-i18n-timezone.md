# mgr 登录、语言与时区 Implementation Plan

> **For agentic workers:** REQUIRED: Use superpowers:subagent-driven-development (if subagents available) or superpowers:executing-plans to implement this plan. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 给 mgr 加上账号登录、三角色权限、中文/English 切换和 IANA 时区显示，流量按所选时区聚合。

**Architecture:** `internal/mgr/auth.go` 负责账号/会话，`authz.go` 负责中间件/Origin/next/限流；`i18n.go` 负责词表和服务端 `localizeHTML`；`timezone.go` 负责 IANA 时区和流量分桶；页面模板只消费注入的 user/lang/tz，`server.go` 统一挂路由组。

**Tech Stack:** Go 1.25、`net/http`、`golang.org/x/crypto/bcrypt`、`time/tzdata`、原生 HTML/JS。

---

## 文件结构

- Create `internal/mgr/auth.go`：账号、默认 bcrypt、LoginSessionStore、登录/过期。
- Create `internal/mgr/authz.go`：requireAuth/requireRole、Bearer adminToken、Origin、next、限流、可信代理。
- Create `internal/mgr/i18n.go`：Lang、词表、T、localizeHTML、window 注入。
- Create `internal/mgr/timezone.go`：默认时区、请求时区、流量日期/小时换算、时区选项。
- Create `internal/mgr/login_ui.go`：登录页和登录表单 JS。
- Create `internal/mgr/auth_test.go`、`login_test.go`、`i18n_test.go`、`timezone_test.go`。
- Modify `internal/mgr/server.go`：字段、路由组、`/api/v1/me`、页面渲染。
- Modify `internal/mgr/nav.go`、`ui.go`、`topology_ui.go`、`traffic_ui.go`：去掉 token、注入用户/语言/时区。
- Modify `internal/mgr/traffic.go`：按请求时区分桶，返回 `timezone`。
- Modify `internal/app/mgr/command.go`：读取 `mgrAccounts`/`disableDefaultAccounts`/`mgrTrustedProxies`，启动校验。
- Modify `internal/app/mgr/ctl.go`：GET 带 Bearer。
- Modify `configs/mgr.yaml`、`docs/configuration.md`、`docs/mgr-operations.md`、`docs/mgr-topology.md`。

---

## Chunk 1: 账号、会话与启动装配

### Task 1: 账号与默认值

**Files:**
- Create: `internal/mgr/auth.go`
- Test: `internal/mgr/auth_test.go`

- [ ] **Step 1: 写失败测试**

```go
func TestLoadAccounts(t *testing.T) {
	accounts, err := LoadAccounts(nil, true)
	if err != nil || len(accounts) != 3 { t.Fatalf("defaults: %v %d", err, len(accounts)) }
	bad := [][]mgrAccountConfig{
		{{Username: "a", Password: "x", Role: "root"}},
		{{Username: "a", Password: "x", PasswordHash: "$2a$10$x", Role: "admin"}},
		{{Username: "a", Password: "", Role: "admin"}},
		{{Username: "a", Password: "x", Role: "viewer"}},
		{{Username: "a", Password: "x", Role: "admin"}, {Username: "a", Password: "y", Role: "viewer"}},
	}
	for _, cfg := range bad {
		if _, err := LoadAccounts(cfg, false); err == nil { t.Fatalf("accepted %+v", cfg) }
	}
	if _, err := LoadAccounts(nil, false); err == nil { t.Fatal("defaults must be disabled") }
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/mgr -run TestLoadAccounts -count=1`
Expected: FAIL，`mgrAccountConfig` 未定义。

- [ ] **Step 3: 实现**

```go
type Role string
const (
	RoleViewer Role = "viewer"
	RoleOperator Role = "operator"
	RoleAdmin Role = "admin"
)

type mgrAccountConfig struct {
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
	PasswordHash string `mapstructure:"passwordHash"`
	Role Role `mapstructure:"role"`
}

type Account struct {
	Username string
	PasswordHash []byte
	Role Role
}

func roleRank(r Role) int // viewer=1, operator=2, admin=3, 其他=0
func defaultAccounts() []Account
func LoadAccounts(cfg []mgrAccountConfig, allowDefaults bool) ([]Account, error)
```

默认 bcrypt（cost 10）：

```text
admin      $2a$10$9L2MYTGX.KZX/IgJlvsxeus1wXt5ChMeJEeJOxPMdgtT/I5U9rOSu
operator   $2a$10$SK/34leTPSP9hLnGF94hSesL/7b47KB/FllbDlw5CAsH317rgFdPy
viewer     $2a$10$tjOFx/uuAOAIrSnMUIsBlOQ5MJqi7z2ToNmoUoV.d/opIeZDSp.Uu
```

规则：`cfg` 非空时替换默认列表；用户名唯一、角色合法、恰好一个非空密码字段、至少一个 admin；`allowDefaults=false` 且 cfg 为空时报错；错误包含账号名。

- [ ] **Step 4: 跑测试并提交**

Run: `go test ./internal/mgr -run TestLoadAccounts -count=1`
Expected: PASS。

```bash
git add internal/mgr/auth.go internal/mgr/auth_test.go
git commit -m "feat(mgr): add account model and validation"
```

### Task 2: LoginSession 与登录/过期

**Files:**
- Modify: `internal/mgr/auth.go`
- Test: `internal/mgr/auth_test.go`

- [ ] **Step 1: 写失败测试**

```go
func TestLoginSessionExpiry(t *testing.T) {
	m := newAuthManager(defaultAccounts(), time.Hour)
	m.now = func() time.Time { return time.Unix(1000, 0) }
	token, acc, err := m.login("admin", "admin123")
	if err != nil || acc.Role != RoleAdmin { t.Fatalf("login: %v %+v", err, acc) }
	m.now = func() time.Time { return time.Unix(1000+3601, 0) }
	if _, ok := m.session(token); ok { t.Fatal("expired session accepted") }
}
```

- [ ] **Step 2: 实现**

```go
type LoginSession struct { Username string; Role Role; Expires time.Time }
type LoginSessionStore struct {
	mu sync.Mutex
	accounts map[string]Account
	sessions map[string]LoginSession
	failures map[string]*failureWindow
	ttl time.Duration
	now func() time.Time
}
type failureWindow struct { count int; reset time.Time }

func newAuthManager(accounts []Account, ttl time.Duration) *LoginSessionStore
func (a *LoginSessionStore) login(username, password string) (string, Account, error)
func (a *LoginSessionStore) session(token string) (LoginSession, bool)
func (a *LoginSessionStore) logout(token string)
func (a *LoginSessionStore) account(username string) (Account, bool)
```

`login` 用 bcrypt.CompareHashAndPassword；成功生成 32 字节随机 token，base64.RawURLEncoding；`session` 过期即删除；`now` 可注入测试。

- [ ] **Step 3: 提交**

Run: `go test ./internal/mgr -run TestLoginSession -count=1`
Expected: PASS。

```bash
git add internal/mgr/auth.go internal/mgr/auth_test.go
git commit -m "feat(mgr): add login session store"
```

### Task 3: 启动装配、可信代理与 `/me`

**Files:**
- Modify: `internal/mgr/server.go`
- Modify: `internal/app/mgr/command.go`
- Test: `internal/mgr/auth_test.go`

- [ ] **Step 1: Server 字段和 setter**

```go
type Server struct {
	// 现有字段...
	auth *LoginSessionStore
	trustedProxies []*net.IPNet
	now func() time.Time
}

func (s *Server) SetAuthConfig(cfg []mgrAccountConfig, allowDefaults bool, trusted []string) error
```

`NewServer` 先 `auth: newAuthManager(defaultAccounts(), 12*time.Hour)`，`now: time.Now`；`SetAuthConfig` 调 `LoadAccounts`，解析 CIDR，失败返回错误。

- [ ] **Step 2: app 装配**

```go
var accounts []mgrAccountConfig
if err := viper.UnmarshalKey("mgrAccounts", &accounts); err != nil { return err }
trusted := viper.GetStringSlice("mgrTrustedProxies")
if err := srv.SetAuthConfig(accounts, !viper.GetBool("disableDefaultAccounts"), trusted); err != nil { return err }
if len(accounts) == 0 && !viper.GetBool("disableDefaultAccounts") {
	log.Printf("warning: using built-in mgr accounts; override mgrAccounts in production")
}
```

在 `NewServer` 之后、`Handler()` 之前调用。

- [ ] **Step 3: `/api/v1/me` 与路由**

```go
mux.HandleFunc("GET /api/v1/me", s.requireAuth(s.me))
```

`me` 返回 `{"user":{"username":"...","role":"..."}}`，未登录 401。加入 `public`/`auth`/`operator`/`admin` 四组，`POST /api/v1/session-batches` 留在 public。

- [ ] **Step 4: 测试**

Run: `go test ./internal/mgr -run 'TestLoadAccounts|TestLoginSession|TestMe' -count=1`
Expected: PASS。

```bash
git add internal/mgr/server.go internal/app/mgr/command.go internal/mgr/auth_test.go
git commit -m "feat(mgr): wire auth config and me endpoint"
```

### Task 4: 认证中间件、Origin、next、限流

**Files:**
- Create: `internal/mgr/authz.go`
- Test: `internal/mgr/authz_test.go`

- [ ] **Step 1: 写失败测试**

```go
func TestRequireRoleMatrix(t *testing.T) {
	// viewer GET 200, viewer drain 403, operator drain 200, operator config GET 403, admin config GET 200.
}
func TestNextRejectsOpenRedirect(t *testing.T) {
	for _, v := range []string{"//evil.com", "/%09/evil.com", "/%0a/evil.com", "/%22%3E", "/\\evil.com", "http://x"} {
		if got := safeNext(v); got != "/" { t.Fatalf("%q -> %q", v, got) }
	}
}
func TestOriginCheck(t *testing.T) { /* Host same -> ok; evil -> 403 */ }
func TestRateLimitKeyNormalizesPort(t *testing.T) { /* same IP diff ports share bucket */ }
```

- [ ] **Step 2: 实现**

```go
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc
func (s *Server) requireRole(min Role, next http.HandlerFunc) http.HandlerFunc
func (s *Server) authUser(r *http.Request) (LoginSession, bool)
func (s *Server) bearerAdmin(r *http.Request) bool
func (s *Server) clientIP(r *http.Request) string
func (s *Server) checkOrigin(r *http.Request) bool
func safeNext(raw string) string
func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, exp time.Time)
```

规则：Bearer 优先且等价 admin；页面未登录 302 `/login?next=...` 并把安全 next 放 `mgr_next` HttpOnly 5 分钟 cookie；API 401；角色不足 403；cookie 写操作和 login 都查 Origin host==r.Host；`safeNext` 用 `url.Parse`，拒绝控制字符/`\`/scheme/host/`//`；`clientIP` 默认 `SplitHostPort(RemoteAddr).Host`，仅当远程 IP 命中 trustedProxies 才用 XFF 第一项；限流按 IP 每分钟 10 次失败，429 + Retry-After。

- [ ] **Step 3: 改造路由**

```go
GET /{$}, /topology, /traffic              -> auth + page
GET /api/v1/nodes*, topology*, traffic*, sessions* -> auth
POST/DELETE drain                          -> operator
PUT nodes, POST join-tokens/revoke, GET/PUT config -> admin
GET /api/v1/me                             -> auth
```

- [ ] **Step 4: 更新现有测试**

把 `internal/mgr/api_test.go` 的 GET 改为带 `"admin-token"`；页面测试用 `loginAs(t, ts, "admin")` 拿到 cookie client；同步 `topology_test.go`、`traffic_test.go` 的受保护 GET。新增：
`TestMe`、`TestLogoutClearsCookie`、`TestCookieAttributes`、`TestSessionExpiry`、`TestRateLimit`、`TestOrigin`、`TestNext`。

- [ ] **Step 5: 验证并提交**

Run: `go test ./internal/mgr -count=1`
Expected: 全部 PASS，不再有 401 导致的旧测试失败。

```bash
git add internal/mgr/authz.go internal/mgr/authz_test.go internal/mgr/server.go internal/mgr/api_test.go internal/mgr/topology_test.go internal/mgr/traffic_test.go
git commit -m "feat(mgr): protect routes with role-aware auth"
```

---

## Chunk 2: 登录页、导航、i18n

### Task 5: 词表与服务端本地化

**Files:**
- Create: `internal/mgr/i18n.go`
- Test: `internal/mgr/i18n_test.go`

- [ ] **Step 1: 写测试**

```go
func TestT(t *testing.T) {
	if T(LangZH, "login_title") != "CloudNet · 登录" { t.Fatal(T(LangZH, "login_title")) }
	if T(LangEN, "login_title") != "CloudNet · Sign in" { t.Fatal(T(LangEN, "login_title")) }
}
func TestLocalizeHTMLEnglish(t *testing.T) {
	got := localizeHTML(`<h1>流量</h1><button>刷新</button>`, LangEN)
	if strings.Contains(got, "流量") || !strings.Contains(got, "Traffic") { t.Fatal(got) }
}
```

- [ ] **Step 2: 词表**

```go
type Lang string
const (LangZH Lang = "zh"; LangEN Lang = "en")
func (l Lang) valid() bool
func T(lang Lang, key string) string
func langFromRequest(r *http.Request) Lang
func localizeHTML(html string, lang Lang) string
func i18nJSON(lang Lang) string
```

`translations` 至少覆盖：
`login_title/login_user/login_password/login_submit/invalid_credentials/too_many_attempts/forbidden/overview/nodes/sessions/topology/traffic/config/admin/logout/refresh/drain/undrain/accepting/draining/all_day/no_traffic/in_bytes/out_bytes/from/to/time/direction/packets/bytes/node/type/status/actions/source_target/paths/rtt/sent/updated/fullscreen/download_markdown/copy_markdown/show_failed`。

`localizeHTML` 用 zh→en 短语表覆盖页面模板里所有可见中文；英文时执行 `strings.NewReplacer`；中文原样返回。`i18nJSON` 输出 `map[string]string` 供 JS。

- [ ] **Step 3: 测试**

Run: `go test ./internal/mgr -run 'TestT|TestLocalize|TestLangCookie' -count=1`
Expected: PASS。

- [ ] **Step 4: 提交**

```bash
git add internal/mgr/i18n.go internal/mgr/i18n_test.go
git commit -m "feat(mgr): add service-side i18n dictionary"
```

### Task 6: 登录页与导航

**Files:**
- Create: `internal/mgr/login_ui.go`
- Modify: `internal/mgr/nav.go`
- Modify: `internal/mgr/server.go`
- Modify: `internal/mgr/ui.go`
- Modify: `internal/mgr/topology_ui.go`
- Modify: `internal/mgr/traffic_ui.go`
- Test: `internal/mgr/login_test.go`

- [ ] **Step 1: 写测试**

```go
func TestLoginPage(t *testing.T) {
	// GET /login 200，含 data-login、语言选择；不含 admin token。
}
func TestPageRedirectsToLogin(t *testing.T) {
	resp := doJSON(t, http.MethodGet, ts.URL+"/", "", nil)
	if resp.StatusCode != http.StatusFound { t.Fatalf("status %d", resp.StatusCode) }
	if loc := resp.Header.Get("Location"); !strings.HasPrefix(loc, "/login") { t.Fatal(loc) }
}
func TestLoginSetsCookieAndMe(t *testing.T) {
	// POST login admin/admin123 -> 200, Set-Cookie HttpOnly/SameSite=Lax/MaxAge=43200; GET /api/v1/me 200.
}
```

- [ ] **Step 2: 登录页**

`login_ui.go` 的 `loginHTML`：居中 framed-sheet、用户名、密码、语言下拉、提交按钮；错误用 `data-error`，不渲染 next；JS `fetch('/api/v1/login',{method:'POST'})`，成功读 `{redirect}` 后跳转；失败按 JSON error 调 `__MGR_I18N__`。

`GET /login`：
- 解析 `next`，安全值写入 `mgr_next` HttpOnly 5m cookie；
- 用 `langFromRequest` 本地化；
- 已登录直接 302 `/`。

`POST /api/v1/login`：
- 读 JSON，调 `auth.login`；
- 成功 `setSessionCookie`，读 `mgr_next` 重新 `safeNext`，返回 `{user,redirect}`，清 next cookie；
- 失败 401/429；请求 Origin 检查。

`POST /api/v1/logout` 清 session cookie 和 `mgr_next`，204。

- [ ] **Step 3: 导航**

```go
func mgrNav(active string, user LoginSession, lang Lang, tz string) string
func withNav(page, active string, user LoginSession, lang Lang, tz string) string
```

右侧：语言 select（`zh`/`en`）、时区 select（当前 tz + `Asia/Shanghai` + `UTC` + 浏览器选项）、`username · role`、退出按钮。退出 POST `/api/v1/logout` 后 `location='/login'`。语言/时区切换写 cookie `mgr_lang`/`mgr_tz`（一年、SameSite=Lax）后 reload。

- [ ] **Step 4: 去掉 token，按角色显隐**

`ui.go` 删除 `#token`、`token()`、所有 `Authorization`；`fetch` 用默认 cookie credentials。`withNav` 给 body 注入 `data-role`；viewer 隐藏 drain 按钮，operator/viewer 隐藏 `#admin`。`topology_ui.go`/`traffic_ui.go` 用 `withNav` 新签名。

- [ ] **Step 5: 测试并提交**

Run: `go test ./internal/mgr -run 'TestLogin|TestPageRedirect|TestNav|TestDashboard' -count=1`
Expected: PASS；页面不含 `admin token`。

```bash
git add internal/mgr/login_ui.go internal/mgr/login_test.go internal/mgr/nav.go internal/mgr/server.go internal/mgr/ui.go internal/mgr/topology_ui.go internal/mgr/traffic_ui.go
git commit -m "feat(mgr): add login page and user nav"
```

- [ ] **Step 6: 接入 localizeHTML**

`server` 渲染页面时：`page := withNav(html,...); page = localizeHTML(page, lang)`。登录页也走 `localizeHTML`。`window.__MGR_I18N__` 用 `i18nJSON(lang)` 注入到 `<head>` 或 nav script。

Run: `go test ./internal/mgr -run 'TestI18n|TestLogin|TestDashboard' -count=1`
Expected: PASS。

```bash
git add internal/mgr/*_ui.go internal/mgr/server.go
git commit -m "feat(mgr): localize pages in selected language"
```

---

## Chunk 3: 时区与流量

### Task 7: 时区工具和流量 API

**Files:**
- Create: `internal/mgr/timezone.go`
- Test: `internal/mgr/timezone_test.go`
- Modify: `internal/mgr/traffic.go`
- Modify: `internal/app/mgr/command.go`

- [ ] **Step 1: 写测试**

```go
func TestTimezoneFromRequest(t *testing.T) {
	// ?tz=UTC 优先；非法 ?tz 回退 cookie；空 ?tz 回退 cookie；都非法回退 Asia/Shanghai。
}
func TestTrafficBucketsUseRequestTimezone(t *testing.T) {
	s.now = func() time.Time { return time.Date(2026,12,13,3,30,0,0,time.UTC) }
	// 桶 2026-12-13T03:30Z 在 +8 的 11:30；hours[11].in_bytes 有值，小时 3 为 0。
}
func TestTrafficHoursSumPreservedOnDST(t *testing.T) {
	// America/New_York 2026-11-01：Σ hours bytes == Σ raw buckets bytes，每个桶只计一次。
}
```

- [ ] **Step 2: 实现**

```go
const DefaultTimezone = "Asia/Shanghai"
func LoadTimezone(name string) (*time.Location, error)
func timezoneFromRequest(r *http.Request) (*time.Location, string)
func timezoneOptions() []string
```

`timezoneFromRequest`：`?tz=` 非空有效用；否则 cookie 有效用；否则默认。`LoadTimezone("")` 不能直接 `time.LoadLocation("")`，空值按未提供。

- [ ] **Step 3: 改 traffic.go**

`traffic` handler：
- `loc, tzName := timezoneFromRequest(r)`；
- `now := s.now().In(loc)`；`day` 为空用 `now.Format("2006-01-02")`；
- 解析 day 用 `time.ParseInLocation("2006-01-02", day, loc)`；
- bucket 用 `time.Unix(sec,0).In(loc)` 归日期/小时；
- `start` 用 `bucket.In(loc).Format(time.RFC3339)`；
- 响应 `timezone: tzName`；
- `hours` 按本地小时累加；DST 重复小时合并、加总不丢；测试按总和。

`Server` 加 `now func() time.Time`，`NewServer` 初始化，测试替换。

- [ ] **Step 4: command.go 导入 tzdata**

```go
import _ "time/tzdata"
```

- [ ] **Step 5: 测试并提交**

Run: `go test ./internal/mgr -run 'TestTimezone|TestTraffic.*Timezone|TestTrafficHours' -count=1`
Expected: PASS。

```bash
git add internal/mgr/timezone.go internal/mgr/timezone_test.go internal/mgr/traffic.go internal/app/mgr/command.go internal/mgr/server.go
git commit -m "feat(mgr): bucket traffic in requested timezone"
```

### Task 8: 页面时区

**Files:**
- Modify: `internal/mgr/traffic_ui.go`
- Modify: `internal/mgr/ui.go`
- Modify: `internal/mgr/topology_ui.go`
- Modify: `internal/mgr/nav.go`
- Test: `internal/mgr/timezone_test.go`

- [ ] **Step 1: 注入**

页面模板输出 `window.__MGR_TZ__ = "...";`，nav 时区 select 的选项由 JS：
```js
const zones = Intl.supportedValuesOf ? Intl.supportedValuesOf('timeZone') : __MGR_TZ_FALLBACK__;
```
选择后写 `mgr_tz` cookie 并 reload。

- [ ] **Step 2: 流量页日期**

删除 `new Date().toISOString().slice(0,10)`；`day` 初始为空，`load()` 省略 `day` 参数；显示日期用 `todayInTZ(tz)`（`Intl.DateTimeFormat('en-CA',{timeZone:tz,...})`）；桶时间用 `fmtTime(start,tz)`；小时标题用所选时区，不写 UTC。

- [ ] **Step 3: 其他时间**

`ui.go` 的会话时间、`topology_ui.go` 的“更新于”、drain 倒计时统一用 `fmtTime`/`fmtCountdown`，以 `__MGR_TZ__` 格式化。

- [ ] **Step 4: 手动/自动验证**

Run: `go test ./internal/mgr -run 'TestTrafficPage|TestTopologyPage|TestTimezone' -count=1`
Expected: PASS；浏览器截图显示 `Asia/Shanghai · UTC+08:00`，日期默认 +8。

```bash
git add internal/mgr/*_ui.go internal/mgr/nav.go internal/mgr/timezone_test.go
git commit -m "feat(mgr): show times in selected timezone"
```

---

## Chunk 4: CLI 与文档

### Task 9: ctl GET 带 Bearer

**Files:**
- Modify: `internal/app/mgr/ctl.go`
- Test: `internal/app/mgr/ctl_test.go`

- [ ] **Step 1: 测试**

```go
func TestCtlGetRequiresToken(t *testing.T) {
	// httptest mgr 要求 Bearer；无 token 返回错误，有 token 200。
}
```

- [ ] **Step 2: 实现**

```go
get := func(path string, out io.Writer) error {
	req, _ := http.NewRequest(http.MethodGet, *mgrURL+path, nil)
	if *token != "" { req.Header.Set("Authorization", "Bearer "+*token) }
	// 其余同现有
}
```

空 token 时不要统一报错（`crl` 不用 token）；只在 GET 收到 401 时提示 `ctl requires --token (adminToken) for authenticated reads`。

- [ ] **Step 3: 提交**

Run: `go test ./internal/app/mgr -run TestCtlGet -count=1`
Expected: PASS。

```bash
git add internal/app/mgr/ctl.go internal/app/mgr/ctl_test.go
git commit -m "feat(mgr): authenticate ctl reads with bearer token"
```

### Task 10: 配置和文档

**Files:**
- Modify: `configs/mgr.yaml`
- Modify: `docs/configuration.md`
- Modify: `docs/mgr-operations.md`
- Modify: `docs/mgr-topology.md`

- [ ] **Step 1: 配置**

```yaml
mgrAccounts: [] # 空=使用内置 admin/operator/viewer；非空=完全替换
disableDefaultAccounts: false
mgrTrustedProxies: [] # 只有这些 CIDR 才信任 X-Forwarded-For
```

提示生产覆盖默认密码；`adminToken` 仍必填。

- [ ] **Step 2: 文档**

- 读接口需要登录；CLI 需要 `--token`；拓扑 cron 加 Bearer。
- 流量文档改“所选时区日期/小时”，补 `timezone` 字段。
- drain 权限 operator/admin；默认账号风险。
- 单 mgr 会话说明。

- [ ] **Step 3: 提交**

```bash
git add configs/mgr.yaml docs/configuration.md docs/mgr-operations.md docs/mgr-topology.md
git commit -m "docs(mgr): document auth, i18n, and timezone"
```

---

## Final Verification

- [ ] `go test ./... -count=1`
- [ ] `go test -race ./internal/mgr ./internal/app/mgr -count=1`
- [ ] `make verify`
- [ ] `make race`
- [ ] 启动 3 proxy + 3 endpoint + mgr + embed；分别用 admin/operator/viewer 登录；
- [ ] 截图：登录页、中文/英文概览、时区 UTC/New York、流量 +8 日界；
- [ ] 确认 viewer 无 drain、operator 有 drain 无配置、admin 全有；
- [ ] 确认页面 Network 无 Authorization header，etcd 时间戳未变。

**Plan complete and saved to `docs/superpowers/plans/2026-12-13-mgr-auth-i18n-timezone.md`. Ready to execute?**
