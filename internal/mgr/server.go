package mgr

import (
	"context"
	"net/http"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/registry"
	"github.com/danielrqzeng/cloudnet/internal/session"
)

// Server 是 CloudNet 管理平面：一个位于注册表之上的小型 HTTP API，
// 外加证书签发。它不在注册路径或数据路径中。
type Server struct {
	store         registry.Store
	adminToken    string
	ca            *pki.CA
	tokens        pki.JoinTokens
	etcd          []string
	config        *config.Store
	revocations   pki.Revocations
	ready         func(context.Context) error
	provisioner   NodeProvisioner
	sessions      matrix.KV
	sessionStore  session.Store
	sessionPrefix string
	keys          *keyRegistry
	started       time.Time
}

// NewServer 根据其依赖项创建一个管理服务器。
func NewServer(store registry.Store, adminToken string, ca *pki.CA, tokens pki.JoinTokens, etcdEndpoints []string) *Server {
	return &Server{
		store:      store,
		adminToken: adminToken,
		ca:         ca,
		tokens:     tokens,
		etcd:       etcdEndpoints,
		keys:       newKeyRegistry(""),
		started:    time.Now(),
	}
}

// SetConfig 挂载动态配置存储。
func (s *Server) SetConfig(store *config.Store) { s.config = store }

// SetRevocations 挂载证书吊销存储。
func (s *Server) SetRevocations(r pki.Revocations) { s.revocations = r }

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
func (s *Server) SetSessions(kv matrix.KV, prefix string) {
	s.sessions, s.sessionPrefix = kv, prefix
}

// SetSessionStore 挂载 SQLite 会话存储。
func (s *Server) SetSessionStore(store session.Store) { s.sessionStore = store }

// SetKeyKV 挂载受信任的会话密钥存储。
func (s *Server) SetKeyKV(kv matrix.KV, prefix string) {
	s.keys = newKVKeyRegistry(kv, prefix)
}

// SetKeyFile 从 JSON 文件加载受信任的会话密钥。
func (s *Server) SetKeyFile(path string) error {
	if path == "" {
		return nil
	}
	s.keys = newKeyRegistry(path)
	return nil
}

// Handler 返回管理 HTTP 处理器。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)
	mux.HandleFunc("GET /{$}", s.ui)
	mux.HandleFunc("GET /api/v1/nodes", s.listNodes)
	mux.HandleFunc("GET /api/v1/nodes/{id}", s.getNode)
	mux.HandleFunc("PUT /api/v1/nodes/{id}", s.admin(s.putNode))
	mux.HandleFunc("POST /api/v1/join-tokens", s.admin(s.issueToken))
	mux.HandleFunc("POST /api/v1/join", s.join)
	mux.HandleFunc("GET /api/v1/topology", s.topology)
	mux.HandleFunc("GET /api/v1/sessions", s.listSessions)
	mux.HandleFunc("GET /api/v1/sessions/{id}", s.getSession)
	mux.HandleFunc("POST /api/v1/session-batches", s.ingestSessionBatch)
	mux.HandleFunc("GET /api/v1/config/{key}", s.getConfig)
	mux.HandleFunc("PUT /api/v1/config/{key}", s.admin(s.putConfig))
	mux.HandleFunc("POST /api/v1/revoke", s.admin(s.revoke))
	mux.HandleFunc("GET /api/v1/crl", s.crl)
	mux.HandleFunc("GET /api/v1/session-keys", s.listSessionKeys)
	mux.HandleFunc("GET /api/v1/session-keys/watch", s.watchSessionKeys)
	mux.HandleFunc("POST /api/v1/session-keys", s.admin(s.addSessionKey))
	mux.HandleFunc("DELETE /api/v1/session-keys/{id}", s.admin(s.revokeSessionKey))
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
