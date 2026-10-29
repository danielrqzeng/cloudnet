package mgr

import (
	"net/http"
	"time"

	"github.com/yourorg/cloudnet/internal/pki"
	"github.com/yourorg/cloudnet/internal/registry"
)

// Server is the CloudNet management plane: a small HTTP API over the
// registry plus certificate issuance. It is not in the registration or data
// path.
type Server struct {
	store      registry.Store
	adminToken string
	ca         *pki.CA
	tokens     *pki.TokenStore
	etcd       []string
	started    time.Time
}

func NewServer(store registry.Store, adminToken string, ca *pki.CA, tokens *pki.TokenStore, etcdEndpoints []string) *Server {
	return &Server{
		store:      store,
		adminToken: adminToken,
		ca:         ca,
		tokens:     tokens,
		etcd:       etcdEndpoints,
		started:    time.Now(),
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /api/v1/nodes", s.listNodes)
	mux.HandleFunc("GET /api/v1/nodes/{id}", s.getNode)
	mux.HandleFunc("PUT /api/v1/nodes/{id}", s.admin(s.putNode))
	mux.HandleFunc("POST /api/v1/join-tokens", s.admin(s.issueToken))
	mux.HandleFunc("POST /api/v1/join", s.join)
	mux.HandleFunc("GET /api/v1/topology", s.topology)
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
