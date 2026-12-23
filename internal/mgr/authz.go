package mgr

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type ctxKey string

const sessionContextKey ctxKey = "mgr-session"

// SetAuthConfig 安装账号、可信代理和测试时钟。
func (s *Server) SetAuthConfig(cfg []MgrAccountConfig, allowDefaults bool, trusted []string) error {
	accounts, err := LoadAccounts(cfg, allowDefaults)
	if err != nil {
		return err
	}
	s.auth = newAuthManager(accounts, sessionTTL)
	s.trustedProxies = nil
	for _, raw := range trusted {
		cidr := strings.TrimSpace(raw)
		if cidr == "" {
			continue
		}
		if !strings.Contains(cidr, "/") {
			cidr += "/32"
		}
		_, n, err := net.ParseCIDR(cidr)
		if err != nil {
			return err
		}
		s.trustedProxies = append(s.trustedProxies, n)
	}
	return nil
}

type apiAuthMode int

const (
	authModeCookie apiAuthMode = iota
	authModeKey
)

// sessionFromRequest resolves only page-capable credentials: the login cookie
// and the test bypass. A Bearer mgr API key is never accepted for pages.
func (s *Server) sessionFromRequest(r *http.Request) (LoginSession, string, bool) {
	if s.testBypassAuth {
		return LoginSession{Username: "test-admin", Role: RoleAdmin, Expires: time.Now().Add(time.Hour)}, "", true
	}
	if s.auth == nil {
		return LoginSession{}, "", false
	}
	token := sessionToken(r)
	if sess, ok := s.auth.session(token); ok {
		return sess, token, true
	}
	return LoginSession{}, "", false
}

// apiPrincipal resolves mgr API credentials and their source. A valid Bearer
// mgr API key takes precedence over a cookie and selects key mode; the cookie
// branch keeps cookie mode so apiAuth can enforce same-origin.
func (s *Server) apiPrincipal(r *http.Request) (LoginSession, apiAuthMode, bool) {
	if s.testBypassAuth {
		return LoginSession{Username: "test-admin", Role: RoleAdmin, Expires: time.Now().Add(time.Hour)}, authModeCookie, true
	}
	if s.adminToken != "" && constantTimeEqual(bearerToken(r), s.adminToken) {
		return LoginSession{Username: "admin", Role: RoleAdmin, Expires: time.Now().Add(time.Hour)}, authModeKey, true
	}
	if s.auth != nil {
		if token := sessionToken(r); token != "" {
			if sess, ok := s.auth.session(token); ok {
				return sess, authModeCookie, true
			}
		}
	}
	return LoginSession{}, authModeCookie, false
}

func (s *Server) withSession(r *http.Request, sess LoginSession) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), sessionContextKey, sess))
}

func sessionOf(r *http.Request) (LoginSession, bool) {
	s, ok := r.Context().Value(sessionContextKey).(LoginSession)
	return s, ok
}

func (s *Server) pageAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, _, ok := s.sessionFromRequest(r)
		if !ok {
			nextPath := safeNext(r.URL.RequestURI())
			http.SetCookie(w, &http.Cookie{Name: "mgr_next", Value: nextPath, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 300})
			http.Redirect(w, r, "/cloudnet/mgr/login?next="+url.QueryEscape(nextPath), http.StatusFound)
			return
		}
		next(w, s.withSession(r, sess))
	}
}

func (s *Server) apiAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, mode, ok := s.apiPrincipal(r)
		if !ok {
			s.apiError(w, r, http.StatusUnauthorized, "authentication required")
			return
		}
		if mode == authModeCookie && !sameOrigin(r) {
			s.apiError(w, r, http.StatusForbidden, "origin not allowed")
			return
		}
		next(w, s.withSession(r, sess))
	}
}

func (s *Server) requireRole(min Role, next http.HandlerFunc) http.HandlerFunc {
	return s.apiAuth(func(w http.ResponseWriter, r *http.Request) {
		sess, _ := sessionOf(r)
		if roleRank(sess.Role) < roleRank(min) {
			s.apiError(w, r, http.StatusForbidden, "forbidden")
			return
		}
		next(w, r)
	})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		s.apiError(w, r, http.StatusForbidden, "origin not allowed")
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !s.readAPI(w, r, &in) {
		return
	}
	if s.auth == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "auth is not configured")
		return
	}
	key := s.clientIP(r)
	if !s.auth.allowFailure(key) {
		w.Header().Set("Retry-After", "60")
		s.apiError(w, r, http.StatusTooManyRequests, "too many login attempts")
		return
	}
	token, sess, err := s.auth.login(strings.TrimSpace(in.Username), in.Password)
	if err != nil {
		s.apiError(w, r, http.StatusUnauthorized, "invalid username or password")
		return
	}
	s.auth.clearFailures(key)
	setSessionCookie(w, r, token, sess.Expires)
	next := "/cloudnet/mgr/"
	if c, err := r.Cookie("mgr_next"); err == nil {
		next = safeNext(c.Value)
	}
	if raw := r.URL.Query().Get("next"); raw != "" {
		next = safeNext(raw)
	}
	http.SetCookie(w, &http.Cookie{Name: "mgr_next", Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
	s.apiData(w, r, map[string]any{"user": map[string]any{"username": sess.Username, "role": sess.Role}, "redirect": next})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if !s.readAPI(w, r, &struct{}{}) {
		return
	}
	if s.auth != nil {
		s.auth.logout(sessionToken(r))
	}
	clearSessionCookie(w, r)
	s.apiData(w, r, struct{}{})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	if !s.readAPI(w, r, &struct{}{}) {
		return
	}
	sess, _ := sessionOf(r)
	s.apiData(w, r, map[string]any{"user": map[string]any{"username": sess.Username, "role": sess.Role}})
}

func (s *Server) clientIP(r *http.Request) string {
	remote := clientIP(r)
	if len(s.trustedProxies) == 0 || !s.isTrustedProxy(remote) {
		return remote
	}
	xff := r.Header.Get("X-Forwarded-For")
	if xff == "" {
		return remote
	}
	first := strings.TrimSpace(strings.Split(xff, ",")[0])
	if net.ParseIP(first) != nil {
		return first
	}
	return remote
}

func (s *Server) isTrustedProxy(ip string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	for _, n := range s.trustedProxies {
		if n.Contains(parsed) {
			return true
		}
	}
	return false
}
