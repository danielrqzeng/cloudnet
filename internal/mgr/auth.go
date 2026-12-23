package mgr

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Role 是 mgr 账号的权限级别。数值越大权限越高。
type Role string

const (
	RoleViewer   Role = "viewer"
	RoleOperator Role = "operator"
	RoleAdmin    Role = "admin"

	sessionCookieName = "cloudnet_mgr_session"
	sessionTTL        = 12 * time.Hour
)

func roleRank(r Role) int {
	switch r {
	case RoleViewer:
		return 1
	case RoleOperator:
		return 2
	case RoleAdmin:
		return 3
	default:
		return 0
	}
}

// MgrAccountConfig 是 YAML 中的账号配置。
type MgrAccountConfig struct {
	Username     string `mapstructure:"username"`
	Password     string `mapstructure:"password"`
	PasswordHash string `mapstructure:"passwordHash"`
	Role         Role   `mapstructure:"role"`
}

// Account 是运行期的账号，密码只保存 bcrypt hash。
type Account struct {
	Username string
	Hash     []byte
	Role     Role
}

// LoginSession 是登录后的服务端会话。
type LoginSession struct {
	Username string
	Role     Role
	Expires  time.Time
}

type failureWindow struct {
	Count int
	Reset time.Time
}

// LoginSessionStore 保存账号、登录会话和登录失败窗口。
// 会话只在内存中，mgr 多副本时需粘性会话或外部会话存储。
type LoginSessionStore struct {
	mu       sync.Mutex
	accounts map[string]Account
	sessions map[string]LoginSession
	failures map[string]failureWindow
	ttl      time.Duration
	now      func() time.Time
}

var defaultAccountsOnce struct {
	sync.Once
	accounts []Account
	err      error
}

func defaultAccounts() ([]Account, error) {
	defaultAccountsOnce.Do(func() {
		plain := []struct {
			username string
			password string
			role     Role
		}{
			{"admin", "admin123", RoleAdmin},
			{"operator", "operator123", RoleOperator},
			{"viewer", "viewer123", RoleViewer},
		}
		for _, p := range plain {
			hash, err := bcrypt.GenerateFromPassword([]byte(p.password), bcrypt.DefaultCost)
			if err != nil {
				defaultAccountsOnce.err = err
				return
			}
			defaultAccountsOnce.accounts = append(defaultAccountsOnce.accounts, Account{Username: p.username, Hash: hash, Role: p.role})
		}
	})
	return defaultAccountsOnce.accounts, defaultAccountsOnce.err
}

type mgrAccountConfig = MgrAccountConfig

// LoadAccounts 校验并构建账号表。cfg 非空时完全替换默认账号。
func LoadAccounts(cfg []MgrAccountConfig, allowDefaults bool) ([]Account, error) {
	if len(cfg) == 0 {
		if !allowDefaults {
			return nil, errors.New("mgrAccounts is required when disableDefaultAccounts is true")
		}
		return defaultAccounts()
	}
	seen := make(map[string]bool, len(cfg))
	accounts := make([]Account, 0, len(cfg))
	admins := 0
	for _, c := range cfg {
		username := strings.TrimSpace(c.Username)
		if username == "" {
			return nil, errors.New("mgrAccounts: username is required")
		}
		if seen[username] {
			return nil, fmt.Errorf("mgrAccounts: duplicate username %q", username)
		}
		seen[username] = true
		if roleRank(c.Role) == 0 {
			return nil, fmt.Errorf("mgrAccounts: %q has invalid role %q", username, c.Role)
		}
		if c.Password != "" && c.PasswordHash != "" {
			return nil, fmt.Errorf("mgrAccounts: %q must set only one of password or passwordHash", username)
		}
		if c.Password == "" && c.PasswordHash == "" {
			return nil, fmt.Errorf("mgrAccounts: %q needs password or passwordHash", username)
		}
		hash := []byte(c.PasswordHash)
		if c.Password != "" {
			var err error
			hash, err = bcrypt.GenerateFromPassword([]byte(c.Password), bcrypt.DefaultCost)
			if err != nil {
				return nil, fmt.Errorf("mgrAccounts: hash %q: %w", username, err)
			}
		} else if _, err := bcrypt.Cost(hash); err != nil {
			return nil, fmt.Errorf("mgrAccounts: %q has invalid passwordHash: %w", username, err)
		}
		if c.Role == RoleAdmin {
			admins++
		}
		accounts = append(accounts, Account{Username: username, Hash: hash, Role: c.Role})
	}
	if admins == 0 {
		return nil, errors.New("mgrAccounts: at least one admin account is required")
	}
	sort.Slice(accounts, func(i, j int) bool { return accounts[i].Username < accounts[j].Username })
	return accounts, nil
}

func newAuthManager(accounts []Account, ttl time.Duration) *LoginSessionStore {
	if ttl <= 0 {
		ttl = sessionTTL
	}
	m := &LoginSessionStore{
		accounts: make(map[string]Account, len(accounts)),
		sessions: make(map[string]LoginSession),
		failures: make(map[string]failureWindow),
		ttl:      ttl,
		now:      time.Now,
	}
	for _, a := range accounts {
		m.accounts[a.Username] = a
	}
	return m
}

func (m *LoginSessionStore) login(username, password string) (string, LoginSession, error) {
	m.mu.Lock()
	acc, ok := m.accounts[username]
	m.mu.Unlock()
	if !ok {
		// 仍执行一次 bcrypt，避免通过响应时间枚举用户名。
		if defaults, err := defaultAccounts(); err == nil && len(defaults) > 0 {
			_ = bcrypt.CompareHashAndPassword(defaults[0].Hash, []byte(password))
		}
		return "", LoginSession{}, errors.New("invalid username or password")
	}
	if err := bcrypt.CompareHashAndPassword(acc.Hash, []byte(password)); err != nil {
		return "", LoginSession{}, errors.New("invalid username or password")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", LoginSession{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	sess := LoginSession{Username: acc.Username, Role: acc.Role, Expires: m.now().Add(m.ttl)}
	m.mu.Lock()
	m.sessions[token] = sess
	m.mu.Unlock()
	return token, sess, nil
}

func (m *LoginSessionStore) session(token string) (LoginSession, bool) {
	if token == "" {
		return LoginSession{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[token]
	if !ok {
		return LoginSession{}, false
	}
	if !m.now().Before(s.Expires) {
		delete(m.sessions, token)
		return LoginSession{}, false
	}
	return s, true
}

func (m *LoginSessionStore) logout(token string) {
	m.mu.Lock()
	delete(m.sessions, token)
	m.mu.Unlock()
}

func (m *LoginSessionStore) account(username string) (Account, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.accounts[username]
	return a, ok
}

func (m *LoginSessionStore) allowFailure(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	f, ok := m.failures[key]
	if !ok || now.After(f.Reset) {
		m.failures[key] = failureWindow{Count: 1, Reset: now.Add(time.Minute)}
		return true
	}
	f.Count++
	m.failures[key] = f
	return f.Count <= 10
}

func (m *LoginSessionStore) clearFailures(key string) {
	m.mu.Lock()
	delete(m.failures, key)
	m.mu.Unlock()
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	return ""
}

func sessionToken(r *http.Request) string {
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, exp time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
		Expires:  exp,
		MaxAge:   int(time.Until(exp).Seconds()),
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// safeNext validates a post-login redirect. Only paths under /cloudnet/mgr are
// allowed; everything else falls back to the mgr overview.
func safeNext(raw string) string {
	const fallback = "/cloudnet/mgr/"
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil || strings.ContainsAny(decoded, "\r\n\\") {
		return fallback
	}
	// 只接受站内绝对路径；拒绝 //evil.com 和 /\evil.com。
	if !strings.HasPrefix(decoded, "/") || strings.HasPrefix(decoded, "//") {
		return fallback
	}
	if strings.Contains(decoded, "://") {
		return fallback
	}
	if decoded != "/cloudnet/mgr" && !strings.HasPrefix(decoded, "/cloudnet/mgr/") && !strings.HasPrefix(decoded, "/cloudnet/mgr?") {
		return fallback
	}
	return raw
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return strings.TrimSpace(host)
}

func constantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
