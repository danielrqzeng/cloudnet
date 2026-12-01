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

// Server is the CloudNet management plane: a small HTTP API over the
// registry plus certificate issuance. It is not in the registration or data
// path.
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

// NewServer creates a management server from its dependencies.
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

// SetConfig attaches the dynamic configuration store.
func (s *Server) SetConfig(store *config.Store) { s.config = store }

// SetRevocations attaches the certificate revocation store.
func (s *Server) SetRevocations(r pki.Revocations) { s.revocations = r }

// SetReady installs the readiness check used by /readyz.
func (s *Server) SetReady(fn func(context.Context) error) { s.ready = fn }

// NodeProvisioner creates per-node etcd credentials.
type NodeProvisioner interface {
	// ProvisionNode returns the etcd user and password for a node.
	ProvisionNode(ctx context.Context, nodeID string, index uint32) (user, password string, err error)
}

// SetNodeProvisioner installs the etcd RBAC provisioner.
func (s *Server) SetNodeProvisioner(p NodeProvisioner) { s.provisioner = p }

// SetSessions attaches the session metadata store.
func (s *Server) SetSessions(kv matrix.KV, prefix string) {
	s.sessions, s.sessionPrefix = kv, prefix
}

// SetSessionStore attaches the SQLite session store.
func (s *Server) SetSessionStore(store session.Store) { s.sessionStore = store }

// SetKeyKV attaches the trusted session key store.
func (s *Server) SetKeyKV(kv matrix.KV, prefix string) {
	s.keys = newKVKeyRegistry(kv, prefix)
}

// SetKeyFile loads trusted session keys from a JSON file.
func (s *Server) SetKeyFile(path string) error {
	if path == "" {
		return nil
	}
	s.keys = newKeyRegistry(path)
	return nil
}

// Handler returns the management HTTP handler.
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

// CleanupSessions removes session data older than retain.
func (s *Server) CleanupSessions(ctx context.Context, retain time.Duration) error {
	if s.sessionStore == nil {
		return nil
	}
	return s.sessionStore.Cleanup(ctx, time.Now().Add(-retain))
}
