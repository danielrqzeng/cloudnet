package mgr

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/registry"
)

func authServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	ca, err := pki.NewCA("cloudnet-auth-test")
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(registry.NewMemory(), "admin-token", ca, pki.NewTokenStore([]byte("secret")))
	if err := s.SetAuthConfig([]MgrAccountConfig{
		{Username: "admin", Password: "admin123", Role: RoleAdmin},
		{Username: "operator", Password: "operator123", Role: RoleOperator},
		{Username: "viewer", Password: "viewer123", Role: RoleViewer},
	}, nil); err != nil {
		t.Fatal(err)
	}
	s.SetTopology(configstore.NewMemoryKV(), "/cloudnet")
	s.SetDrain(configstore.NewMemoryKV(), "/cloudnet")
	s.SetTraffic(configstore.NewMemoryKV(), "/cloudnet")
	return s, httptest.NewServer(s.Handler())
}

func loginClient(t *testing.T, base, username, password string) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	body, err := api.EncodeRequest(map[string]string{"username": username, "password": password})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Post(base+"/cloudnet/mgr/api/v1/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	env := readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		t.Fatalf("login %s: %d code=%d msg=%s", username, resp.StatusCode, env.Code, env.Msg)
	}
	return c
}

func TestLoadAccountsRejectsInvalid(t *testing.T) {
	if _, err := LoadAccounts(nil); err == nil {
		t.Fatal("empty mgrAccounts must fail")
	}
	bad := [][]MgrAccountConfig{
		{{Username: "a", Password: "x", Role: "root"}},
		{{Username: "a", Password: "x", PasswordHash: "$2a$10$abcdefghijklmnopqrstuuuuuuuuuuuuuuuuuuuuuuuuuuuuuuu", Role: "admin"}},
		{{Username: "a", Password: "x", Role: "viewer"}},
		{{Username: "a", Password: "x", Role: "admin"}, {Username: "a", Password: "y", Role: "viewer"}},
	}
	for _, cfg := range bad {
		if _, err := LoadAccounts(cfg); err == nil {
			t.Fatalf("accepted %+v", cfg)
		}
	}
	ok := []MgrAccountConfig{{Username: "root", Password: "secret", Role: "admin"}}
	if accounts, err := LoadAccounts(ok); err != nil || len(accounts) != 1 {
		t.Fatalf("valid config: %v %+v", err, accounts)
	}
}

func TestLoginPageAndSession(t *testing.T) {
	_, ts := authServer(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/cloudnet/mgr/login")
	if err != nil {
		t.Fatal(err)
	}
	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(buf.String(), "/cloudnet/mgr/api/v1/auth/login") || strings.Contains(buf.String(), "admin token") {
		t.Fatalf("login page status=%d body=%s", resp.StatusCode, truncate(buf.String(), 200))
	}
	if strings.Contains(buf.String(), "mgrAPI(") {
		t.Fatal("login page must not use mgrAPI")
	}
	c := loginClient(t, ts.URL, "admin", "admin123")
	resp = doAPIWith(t, c, ts.URL+"/cloudnet/mgr/api/v1/auth/me", "", nil)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("me status %d", resp.StatusCode)
	}
	var me map[string]any
	decodeAPIData(t, resp, &me)
	if me["user"].(map[string]any)["role"] != "admin" {
		t.Fatalf("me = %+v", me)
	}
}

func TestRoleMatrix(t *testing.T) {
	s, ts := authServer(t)
	defer ts.Close()
	if err := s.store.PutNode(context.Background(), model.NodeRegistration{ID: "proxy-100", Index: 100, Type: "proxy"}); err != nil {
		t.Fatal(err)
	}
	viewer := loginClient(t, ts.URL, "viewer", "viewer123")
	operator := loginClient(t, ts.URL, "operator", "operator123")
	admin := loginClient(t, ts.URL, "admin", "admin123")

	check := func(c *http.Client, path string, data any, want int) {
		t.Helper()
		resp := doAPIWith(t, c, ts.URL+"/cloudnet/mgr/api/v1/"+path, "", data)
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("POST %s = %d, want %d", path, resp.StatusCode, want)
		}
	}
	check(viewer, "nodes/list", map[string]any{}, http.StatusOK)
	check(viewer, "nodes/drain", map[string]any{"node": "100"}, http.StatusForbidden)
	check(operator, "nodes/drain", map[string]any{"node": "100"}, http.StatusOK)
	check(operator, "config/get", map[string]any{"key": "x"}, http.StatusForbidden)
	check(admin, "config/get", map[string]any{"key": "x"}, http.StatusServiceUnavailable)
}

func TestUnauthenticatedRedirects(t *testing.T) {
	_, ts := authServer(t)
	defer ts.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(ts.URL + "/cloudnet/mgr/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "/cloudnet/mgr/login") {
		t.Fatalf("redirect = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	// A Bearer mgr API key is not a page credential: the page route must
	// redirect to the new login URL rather than render admin HTML.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/cloudnet/mgr/", nil)
	req.Header.Set("Authorization", "Bearer admin-token")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "/cloudnet/mgr/login") {
		t.Fatalf("bearer page redirect = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestSafeNext(t *testing.T) {
	for _, v := range []string{"//evil.com", "http://evil.com", `/\evil.com`, "/%0a/evil", "", "/traffic", "/api/v1/nodes"} {
		if got := safeNext(v); got != "/cloudnet/mgr/" {
			t.Fatalf("%q -> %q", v, got)
		}
	}
	if got := safeNext("/cloudnet/mgr/traffic?day=2026-01-01"); got != "/cloudnet/mgr/traffic?day=2026-01-01" {
		t.Fatalf("safe next = %q", got)
	}
}

func TestTrafficDefaultTimezone(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	s.now = func() time.Time { return time.Date(2026, 12, 13, 3, 30, 0, 0, time.UTC) }
	kv := configstore.NewMemoryKV()
	s.SetTraffic(kv, "/cloudnet")
	if err := kv.Put(context.Background(), "/cloudnet/traffic/100/1765600200/in/200/100", `{"packets":1,"bytes":10}`); err != nil {
		t.Fatal(err)
	}
	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/traffic/query", "", map[string]any{})
	var out trafficResponse
	decodeAPIData(t, resp, &out)
	if out.Timezone != defaultTimezone || out.Day != "2026-12-13" {
		t.Fatalf("tz=%q day=%q", out.Timezone, out.Day)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func TestEnglishLoginAndDashboard(t *testing.T) {
	s, ts := authServer(t)
	defer ts.Close()
	body := func(path string) string {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	if page := body("/cloudnet/mgr/login?lang=en"); !strings.Contains(page, "Operate your overlay mesh") || !strings.Contains(page, "Sign in") {
		t.Fatalf("english login missing: %s", page[:200])
	}
	s.testBypassAuth = true
	if page := body("/cloudnet/mgr/?lang=en"); !strings.Contains(page, "Node, link, and session status") || !strings.Contains(page, "Overview") {
		t.Fatalf("english dashboard missing key text")
	}
}

func TestCookieOriginRulesAndBearerKeyPrecedence(t *testing.T) {
	_, ts := authServer(t)
	defer ts.Close()
	admin := loginClient(t, ts.URL, "admin", "admin123")
	post := func(c *http.Client, path, origin, bearer string, data any) *http.Response {
		t.Helper()
		req := newAPIRequest(t, http.MethodPost, ts.URL+"/cloudnet/mgr/api/v1/"+path, data)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// Cookie mode rejects cross-origin POST even for a read-only route.
	resp := post(admin, "nodes/list", "http://evil.example", "", map[string]any{})
	env := readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusForbidden || env.Code != http.StatusForbidden {
		t.Fatalf("cookie cross-origin nodes/list = %d code=%d", resp.StatusCode, env.Code)
	}
	// Role-protected routes still reject an admin cookie from another origin.
	resp = post(admin, "config/get", "http://evil.example", "", map[string]string{"key": "x"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cookie cross-origin config/get = %d, want 403", resp.StatusCode)
	}
	// A valid API key wins over both the cookie and the Origin check.
	resp = post(admin, "nodes/list", "http://evil.example", "admin-token", map[string]any{})
	env = readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		t.Fatalf("key precedence nodes/list = %d code=%d msg=%s", resp.StatusCode, env.Code, env.Msg)
	}
	// Key mode alone also skips the same-origin check.
	resp = post(http.DefaultClient, "nodes/list", "http://evil.example", "admin-token", map[string]any{})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("key cross-origin nodes/list = %d, want 200", resp.StatusCode)
	}
	// An invalid Bearer falls back to the cookie branch, so Origin is checked.
	resp = post(admin, "nodes/list", "http://evil.example", "wrong-token", map[string]any{})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("invalid bearer + cookie cross-origin = %d, want 403", resp.StatusCode)
	}
}

func TestLoginCrossOriginRejected(t *testing.T) {
	_, ts := authServer(t)
	defer ts.Close()
	req := newAPIRequest(t, http.MethodPost, ts.URL+"/cloudnet/mgr/api/v1/auth/login", map[string]string{"username": "admin", "password": "admin123"})
	req.Header.Set("Origin", "http://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	env := readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusForbidden || env.Code != http.StatusForbidden {
		t.Fatalf("cross-origin login = %d code=%d, want 403", resp.StatusCode, env.Code)
	}
}

func TestLogoutAuthMatrix(t *testing.T) {
	_, ts := authServer(t)
	defer ts.Close()
	logout := func(c *http.Client, origin string) *http.Response {
		t.Helper()
		req := newAPIRequest(t, http.MethodPost, ts.URL+"/cloudnet/mgr/api/v1/auth/logout", map[string]any{})
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	resp := logout(http.DefaultClient, "")
	env := readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusUnauthorized || env.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous logout = %d code=%d, want 401", resp.StatusCode, env.Code)
	}

	admin := loginClient(t, ts.URL, "admin", "admin123")
	resp = logout(admin, "http://evil.example")
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin logout = %d, want 403", resp.StatusCode)
	}

	resp = logout(admin, "")
	env = readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		t.Fatalf("logout = %d code=%d msg=%s", resp.StatusCode, env.Code, env.Msg)
	}
	if string(env.Data) != "{}" {
		t.Fatalf("logout data = %q, want {}", env.Data)
	}
	if env.RequestID == "" || env.Time <= 0 {
		t.Fatalf("logout envelope request_id=%q time=%d", env.RequestID, env.Time)
	}
	cleared := false
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookieName && (c.MaxAge < 0 || c.Value == "") {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("logout did not clear %s cookie", sessionCookieName)
	}
	// The cleared cookie no longer authenticates the session.
	resp = doAPIWith(t, admin, ts.URL+"/cloudnet/mgr/api/v1/auth/me", "", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("me after logout = %d, want 401", resp.StatusCode)
	}
}

func TestLogoutWithBearerKey(t *testing.T) {
	_, ts := authServer(t)
	defer ts.Close()
	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/auth/logout", "admin-token", map[string]any{})
	env := readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		t.Fatalf("bearer logout = %d code=%d msg=%s", resp.StatusCode, env.Code, env.Msg)
	}
	if string(env.Data) != "{}" {
		t.Fatalf("bearer logout data = %q, want {}", env.Data)
	}
}

// Early auth, origin, and role rejections happen before readAPI. They must
// still echo the request_id carried in the JSON envelope.
func TestEarlyRejectionsEchoRequestID(t *testing.T) {
	_, ts := authServer(t)
	defer ts.Close()
	admin := loginClient(t, ts.URL, "admin", "admin123")
	viewer := loginClient(t, ts.URL, "viewer", "viewer123")

	post := func(c *http.Client, path, id, origin string) *http.Response {
		t.Helper()
		payload, err := json.Marshal(map[string]any{
			"request_id": id,
			"time":       time.Now().UnixMilli(),
			"data":       map[string]any{},
		})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, ts.URL+"/cloudnet/mgr/api/v1/"+path, bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	check := func(name string, resp *http.Response, want int, id string) {
		t.Helper()
		env := readAPIEnvelope(t, resp)
		if resp.StatusCode != want || env.Code != want {
			t.Fatalf("%s = %d code=%d msg=%s, want %d", name, resp.StatusCode, env.Code, env.Msg, want)
		}
		if env.RequestID != id {
			t.Fatalf("%s request_id = %q, want %q", name, env.RequestID, id)
		}
	}

	check("unauthenticated", post(http.DefaultClient, "nodes/list", "rid-unauth", ""), http.StatusUnauthorized, "rid-unauth")
	check("cookie cross-origin", post(admin, "nodes/list", "rid-origin", "http://evil.example"), http.StatusForbidden, "rid-origin")
	check("insufficient role", post(viewer, "nodes/update", "rid-role", ""), http.StatusForbidden, "rid-role")
	check("login cross-origin", post(http.DefaultClient, "auth/login", "rid-login", "http://evil.example"), http.StatusForbidden, "rid-login")
}

func TestLoginRedirectIgnoresNextQuery(t *testing.T) {
	_, ts := authServer(t)
	defer ts.Close()

	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	// Visiting a page stores the intended target in the mgr_next cookie.
	resp, err := c.Get(ts.URL + "/cloudnet/mgr/traffic?day=2026-01-01")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login page after redirect = %d", resp.StatusCode)
	}

	body, err := api.EncodeRequest(map[string]string{"username": "admin", "password": "admin123"})
	if err != nil {
		t.Fatal(err)
	}
	resp, err = c.Post(ts.URL+"/cloudnet/mgr/api/v1/auth/login?next=/cloudnet/mgr/config", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	env := readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		t.Fatalf("login = %d code=%d msg=%s", resp.StatusCode, env.Code, env.Msg)
	}
	var out struct {
		User     map[string]string `json:"user"`
		Redirect string            `json:"redirect"`
	}
	if err := json.Unmarshal(env.Data, &out); err != nil {
		t.Fatalf("login data %q: %v", env.Data, err)
	}
	if out.User["username"] != "admin" || out.User["role"] != "admin" {
		t.Fatalf("login user = %+v", out.User)
	}
	if out.Redirect != "/cloudnet/mgr/traffic?day=2026-01-01" {
		t.Fatalf("redirect = %q, want target stored in mgr_next cookie", out.Redirect)
	}

	// With no redirect cookie, the query string alone cannot choose a target.
	jar2, _ := cookiejar.New(nil)
	c2 := &http.Client{Jar: jar2}
	body2, err := api.EncodeRequest(map[string]string{"username": "admin", "password": "admin123"})
	if err != nil {
		t.Fatal(err)
	}
	resp, err = c2.Post(ts.URL+"/cloudnet/mgr/api/v1/auth/login?next=/cloudnet/mgr/config", "application/json", bytes.NewReader(body2))
	if err != nil {
		t.Fatal(err)
	}
	env = readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		t.Fatalf("login without cookie = %d code=%d msg=%s", resp.StatusCode, env.Code, env.Msg)
	}
	out.Redirect = ""
	if err := json.Unmarshal(env.Data, &out); err != nil {
		t.Fatalf("login data %q: %v", env.Data, err)
	}
	if out.Redirect != "/cloudnet/mgr/" {
		t.Fatalf("redirect with query only = %q, want /cloudnet/mgr/", out.Redirect)
	}
}

func TestLoginRateLimitAndReset(t *testing.T) {
	_, ts := authServer(t)
	defer ts.Close()
	attempt := func(password string) *http.Response {
		t.Helper()
		return doAPIWith(t, http.DefaultClient, ts.URL+"/cloudnet/mgr/api/v1/auth/login", "", map[string]string{
			"username": "admin",
			"password": password,
		})
	}
	for i := 0; i < 5; i++ {
		env := readAPIEnvelope(t, attempt("wrong-password"))
		if env.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d code = %d, want 401", i, env.Code)
		}
	}
	// A successful login clears the failure counter.
	env := readAPIEnvelope(t, attempt("admin123"))
	if env.Code != 0 {
		t.Fatalf("reset login code = %d msg=%s", env.Code, env.Msg)
	}
	for i := 0; i < 10; i++ {
		env = readAPIEnvelope(t, attempt("wrong-password"))
		if env.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d after reset code = %d, want 401", i, env.Code)
		}
	}
	resp := attempt("wrong-password")
	env = readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusTooManyRequests || env.Code != http.StatusTooManyRequests {
		t.Fatalf("over limit = %d code=%d, want 429", resp.StatusCode, env.Code)
	}
	if got := resp.Header.Get("Retry-After"); got != "60" {
		t.Fatalf("Retry-After = %q, want 60", got)
	}
}

func TestMgrUserAPIMethodMatrix(t *testing.T) {
	_, ts := authServer(t)
	defer ts.Close()
	paths := []string{
		"auth/login", "auth/logout", "auth/me",
		"nodes/list", "nodes/get", "nodes/update", "nodes/drain", "nodes/drain-status", "nodes/undrain",
		"join-tokens/create",
		"config/get", "config/set", "config/delete",
		"topology/get", "topology/markdown",
		"traffic/query", "traffic/flow",
		"sessions/stat", "sessions/nodes", "sessions/list", "sessions/get",
		"certificates/revoke",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			resp, err := http.Get(ts.URL + "/cloudnet/mgr/api/v1/" + path)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusMethodNotAllowed {
				t.Fatalf("GET %s = %d, want 405", path, resp.StatusCode)
			}
			if allow := resp.Header.Get("Allow"); !strings.Contains(allow, http.MethodPost) {
				t.Fatalf("GET %s Allow = %q, want POST", path, allow)
			}
		})
	}
}
