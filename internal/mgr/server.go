package mgr

import (
	"context"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/registry"
	"github.com/danielrqzeng/cloudnet/internal/session"
)

// Server 是 CloudNet 管理平面：一个位于注册表之上的小型 HTTP API，
// 外加证书签发。它不在注册路径或数据路径中。
type Server struct {
	store          registry.Registry
	adminToken     string
	ca             *pki.CA
	tokens         pki.JoinTokens
	etcd           []string
	config         *config.Store
	topologyKV     configstore.KV
	topologyPrefix string
	drainKV        configstore.KV
	drainPrefix    string
	trafficKV      configstore.KV
	trafficPrefix  string
	statKV         configstore.KV
	statPrefix     string
	revocations    pki.Revocations
	ready          func(context.Context) error
	provisioner    NodeProvisioner
	sessions       configstore.KV
	sessionStore   session.Store
	sessionPrefix  string
	started        time.Time
	auth           *LoginSessionStore
	trustedProxies []*net.IPNet
	now            func() time.Time
	testBypassAuth bool
}

// NewServer 根据其依赖项创建一个管理服务器。
func NewServer(store registry.Registry, adminToken string, ca *pki.CA, tokens pki.JoinTokens, etcdEndpoints []string) *Server {
	s := &Server{
		store:      store,
		adminToken: adminToken,
		ca:         ca,
		tokens:     tokens,
		etcd:       etcdEndpoints,
		started:    time.Now(),
		now:        time.Now,
	}
	s.auth = newAuthManager(mustDefaultAccounts(), sessionTTL)
	return s
}

func mustDefaultAccounts() []Account {
	accounts, err := defaultAccounts()
	if err != nil {
		panic(err)
	}
	return accounts
}

// SetConfig 挂载动态配置存储。
func (s *Server) SetConfig(store *config.Store) { s.config = store }

// SetRevocations 挂载证书吊销存储。
func (s *Server) SetRevocations(r pki.Revocations) { s.revocations = r }

// SetTopology 挂载拓扑边存储。prefix 是 CloudNet 的 etcd 前缀，
// 边本身位于 {prefix}/topology/matrix/{from}/{to}。
func (s *Server) SetTopology(kv configstore.KV, prefix string) {
	s.topologyKV = kv
	s.topologyPrefix = strings.TrimRight(prefix, "/")
}

// SetReady 安装 /readyz 使用的就绪检查。
func (s *Server) SetReady(fn func(context.Context) error) { s.ready = fn }

// NodeProvisioner 创建按节点的 etcd 凭据。
type NodeProvisioner interface {
	// ProvisionNode 返回某个节点的 etcd 用户名和密码。
	ProvisionNode(ctx context.Context, nodeID string, index uint32) (user, password string, err error)
}

// SetNodeProvisioner 安装 etcd RBAC 配置器。
func (s *Server) SetNodeProvisioner(p NodeProvisioner) { s.provisioner = p }

// SetSessions 挂载会话元数据存储。
func (s *Server) SetSessions(kv configstore.KV, prefix string) {
	s.sessions, s.sessionPrefix = kv, prefix
}

// SetSessionStore 挂载 SQLite 会话存储。
func (s *Server) SetSessionStore(store session.Store) { s.sessionStore = store }

// Handler 返回管理 HTTP 处理器。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)
	mux.HandleFunc("GET /login", s.loginUI)
	mux.HandleFunc("POST /api/v1/login", s.login)
	mux.HandleFunc("POST /api/v1/logout", s.logout)
	mux.HandleFunc("GET /assets/topology.js", s.topologyAsset)

	mux.HandleFunc("GET /{$}", s.pageAuth(s.ui))
	mux.HandleFunc("GET /config", s.pageAuth(s.configUI))
	mux.HandleFunc("GET /nodes", s.pageAuth(s.nodesUI))
	mux.HandleFunc("GET /sessions", s.pageAuth(s.sessionsUI))
	mux.HandleFunc("GET /topology", s.pageAuth(s.topologyUI))
	mux.HandleFunc("GET /traffic", s.pageAuth(s.trafficUI))

	mux.HandleFunc("GET /api/v1/me", s.apiAuth(s.me))
	mux.HandleFunc("GET /api/v1/nodes", s.apiAuth(s.listNodes))
	mux.HandleFunc("GET /api/v1/nodes/{id}", s.apiAuth(s.getNode))
	mux.HandleFunc("GET /api/v1/nodes/{id}/drain", s.apiAuth(s.getDrain))
	mux.HandleFunc("POST /api/v1/nodes/{id}/drain", s.requireRole(RoleOperator, s.drainNode))
	mux.HandleFunc("DELETE /api/v1/nodes/{id}/drain", s.requireRole(RoleOperator, s.undrainNode))
	mux.HandleFunc("PUT /api/v1/nodes/{id}", s.requireRole(RoleAdmin, s.putNode))
	mux.HandleFunc("POST /api/v1/join-tokens", s.requireRole(RoleAdmin, s.issueToken))
	mux.HandleFunc("GET /api/v1/topology", s.apiAuth(s.topology))
	mux.HandleFunc("GET /api/v1/topology/markdown", s.apiAuth(s.topologyMarkdown))
	mux.HandleFunc("GET /api/v1/traffic", s.apiAuth(s.traffic))
	mux.HandleFunc("GET /api/v1/traffic/flow", s.apiAuth(s.trafficFlow))
	mux.HandleFunc("GET /api/v1/stat", s.apiAuth(s.stat))
	mux.HandleFunc("GET /api/v1/sessions", s.apiAuth(s.listSessions))
	mux.HandleFunc("GET /api/v1/sessions/{id}", s.apiAuth(s.getSession))
	mux.HandleFunc("GET /api/v1/config/{key}", s.requireRole(RoleAdmin, s.getConfig))
	mux.HandleFunc("PUT /api/v1/config/{key}", s.requireRole(RoleAdmin, s.putConfig))
	mux.HandleFunc("DELETE /api/v1/config/{key}", s.requireRole(RoleAdmin, s.deleteConfig))
	mux.HandleFunc("POST /api/v1/revoke", s.requireRole(RoleAdmin, s.revoke))

	// 节点面接口保持原有协议，不使用 mgr 登录 cookie。
	mux.HandleFunc("POST /api/v1/join", s.join)
	mux.HandleFunc("POST /api/v1/session-batches", s.ingestSessionBatch)
	mux.HandleFunc("GET /api/v1/crl", s.crl)
	mux.HandleFunc("POST /api/v1/renew", s.renew)
	return mux
}

func (s *Server) admin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.adminToken == "" || r.Header.Get("Authorization") != "Bearer "+s.adminToken {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r)
	}
}

// CleanupSessions 删除早于 retain 的会话数据。
func (s *Server) CleanupSessions(ctx context.Context, retain time.Duration) error {
	if s.sessionStore == nil {
		return nil
	}
	return s.sessionStore.Cleanup(ctx, time.Now().Add(-retain))
}
