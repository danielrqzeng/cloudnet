package mgr

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/controlstore"
	"github.com/danielrqzeng/cloudnet/internal/drain"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	if s.ready != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.ready(ctx); err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(err.Error() + "\n"))
			return
		}
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok\n"))
}

type listNodesRequest struct {
}

func (s *Server) listNodes(w http.ResponseWriter, r *http.Request) {
	var in listNodesRequest
	if !s.readAPI(w, r, &in) {
		return
	}
	nodes, err := s.store.ListNodes(r.Context())
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	registered := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		registered[n.ID] = true
	}
	edges, err := s.topologyEdges(r.Context())
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	nodes = withTopologySyntheticNodes(nodes, edges)
	presence := s.controlPresence(r.Context())
	views := make([]nodeView, 0, len(nodes))
	for _, n := range nodes {
		_, ok := registered[n.ID]
		online := presence[n.Index]
		views = append(views, nodeView{NodeRegistration: n, Synthetic: !ok, Registered: ok, Online: &online, Gateway: n.IsGateway(), Service: n.Type == types.NodeTypeEmbed})
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Index < views[j].Index })
	var drains map[uint32]drain.State
	if s.drainKV != nil {
		drains, _ = drain.Load(r.Context(), s.drainKV, s.drainPrefix)
	}
	s.apiData(w, r, map[string]any{"nodes": views, "drains": drains})
}

type nodeRequest struct {
	Node string `json:"node"`
}

func (s *Server) getNode(w http.ResponseWriter, r *http.Request) {
	var in nodeRequest
	if !s.readAPI(w, r, &in) {
		return
	}
	id := in.Node
	if id == "" {
		s.apiError(w, r, http.StatusBadRequest, "node is required")
		return
	}
	if n, ok := s.nodeByPath(r.Context(), id); ok {
		online := s.controlPresence(r.Context())[n.Index]
		s.apiData(w, r, nodeView{NodeRegistration: n, Registered: true, Online: &online, Gateway: n.IsGateway(), Service: n.Type == types.NodeTypeEmbed})
		return
	}
	nodes, err := s.store.ListNodes(r.Context())
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	edges, err := s.topologyEdges(r.Context())
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	for _, n := range withTopologySyntheticNodes(nodes, edges) {
		if n.ID == id {
			online := s.controlPresence(r.Context())[n.Index]
			s.apiData(w, r, nodeView{NodeRegistration: n, Synthetic: true, Online: &online, Gateway: n.IsGateway(), Service: n.Type == types.NodeTypeEmbed})
			return
		}
	}
	s.apiError(w, r, http.StatusNotFound, "node not found")
}

type nodeView struct {
	model.NodeRegistration
	Synthetic  bool  `json:"synthetic,omitempty"`
	Registered bool  `json:"registered"`
	Online     *bool `json:"online,omitempty"`
	Gateway    bool  `json:"gateway,omitempty"`
	Service    bool  `json:"service,omitempty"`
}

func (s *Server) putNode(w http.ResponseWriter, r *http.Request) {
	var n model.NodeRegistration
	if !s.readAPI(w, r, &n) {
		return
	}
	if n.ID == "" {
		s.apiError(w, r, http.StatusBadRequest, "id is required")
		return
	}
	if err := n.Validate(); err != nil {
		s.apiError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.PutNode(r.Context(), n); err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	s.apiData(w, r, n)
}

type issueTokenRequest struct {
	NodeID     string `json:"node_id"`
	TTLSeconds int    `json:"ttl_seconds"`
}

func (s *Server) issueToken(w http.ResponseWriter, r *http.Request) {
	var req issueTokenRequest
	if !s.readAPI(w, r, &req) {
		return
	}
	if req.NodeID == "" {
		s.apiError(w, r, http.StatusBadRequest, "node_id is required")
		return
	}
	ttl := time.Duration(req.TTLSeconds) * time.Second
	if ttl <= 0 || ttl > 24*time.Hour {
		ttl = time.Hour
	}
	token, err := s.tokens.Issue(req.NodeID, ttl)
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	s.apiData(w, r, map[string]string{"token": token})
}

type joinRequest struct {
	Token string                 `json:"token"`
	CSR   []byte                 `json:"csr"`
	Node  model.NodeRegistration `json:"node"`
}

type joinResponse struct {
	Cert                   []byte `json:"cert"`
	CA                     []byte `json:"ca"`
	NodeIndex              uint32 `json:"node_index,omitempty"`
	ControlURL             string `json:"control_url,omitempty"`
	APIKey                 string `json:"api_key,omitempty"`
	ControlIntervalSeconds int    `json:"control_interval_seconds,omitempty"`
}

func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	var req joinRequest
	if !s.readAPI(w, r, &req) {
		return
	}
	if req.Node.ID == "" || len(req.CSR) == 0 {
		s.apiError(w, r, http.StatusBadRequest, "node.id and csr are required")
		return
	}
	if err := req.Node.Validate(); err != nil {
		s.apiError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	if req.Node.Type != types.NodeTypeEmbed && req.Node.Index == 0 {
		s.apiError(w, r, http.StatusBadRequest, "index is required for non-embed nodes")
		return
	}
	if req.Node.Index != 0 {
		if err := types.ValidateNodeID(req.Node.Type, req.Node.Index); err != nil {
			s.apiError(w, r, http.StatusBadRequest, err.Error())
			return
		}
	}
	var joinHash string
	if s.control != nil {
		if h, ok := s.tokens.(interface {
			HashJoin(raw, nodeID string) (string, error)
		}); ok {
			var err error
			joinHash, err = h.HashJoin(req.Token, req.Node.ID)
			if err != nil {
				s.apiError(w, r, http.StatusUnauthorized, err.Error())
				return
			}
		}
	}
	if joinHash == "" {
		if err := s.tokens.Consume(req.Token, req.Node.ID); err != nil {
			s.apiError(w, r, http.StatusUnauthorized, err.Error())
			return
		}
	}
	certPEM, err := s.ca.Issue(req.CSR, req.Node.ID, 7*24*time.Hour)
	if err != nil {
		s.apiError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	resp := joinResponse{
		Cert: certPEM,
		CA:   s.ca.CertPEM,
	}
	if s.control != nil {
		cert, err := pki.ParseCertificate(certPEM)
		if err != nil {
			s.apiError(w, r, http.StatusInternalServerError, err.Error())
			return
		}
		var reg model.NodeRegistration
		if joinHash != "" {
			reg, err = s.control.JoinNodeWithToken(r.Context(), joinHash, req.Node, cert.SerialNumber.Text(16))
		} else {
			reg, err = s.control.JoinNode(r.Context(), req.Node, cert.SerialNumber.Text(16))
		}
		if err != nil {
			if errors.Is(err, controlstore.ErrNodeClaimed) {
				s.apiError(w, r, http.StatusConflict, err.Error())
				return
			}
			if errors.Is(err, controlstore.ErrJoinToken) {
				s.apiError(w, r, http.StatusUnauthorized, err.Error())
				return
			}
			s.apiError(w, r, http.StatusBadRequest, err.Error())
			return
		}
		token, err := s.control.IssueToken(r.Context(), req.Node.ID)
		if err != nil {
			s.apiError(w, r, http.StatusInternalServerError, err.Error())
			return
		}
		resp.NodeIndex = reg.Index
		resp.APIKey = token
		resp.ControlURL = s.controlURL
		if resp.ControlURL == "" {
			scheme := "http"
			if r.TLS != nil {
				scheme = "https"
			}
			resp.ControlURL = scheme + "://" + r.Host
		}
		resp.ControlIntervalSeconds = int(s.controlSync / time.Second)
	}
	s.apiData(w, r, resp)
}

type configValue struct {
	Key     string `json:"key,omitempty"`
	Value   string `json:"value"`
	Source  string `json:"source,omitempty"`
	Default *int   `json:"default,omitempty"`
}

type configKeyRequest struct {
	Key string `json:"key"`
}

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	var in configKeyRequest
	if !s.readAPI(w, r, &in) {
		return
	}
	if s.config == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "config store not configured")
		return
	}
	key := in.Key
	def, known := config.Lookup(key)
	if !known {
		s.apiError(w, r, http.StatusBadRequest, "unknown config key")
		return
	}
	v, ok, err := s.config.Get(r.Context(), key)
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		if def.HasDefault {
			value := strconv.Itoa(def.Default)
			s.apiData(w, r, configValue{Key: key, Value: value, Source: "default", Default: &def.Default})
			return
		}
		s.apiData(w, r, configValue{Key: key, Value: "", Source: "unset"})
		return
	}
	if _, err := config.Parse(key, v); err != nil {
		s.apiData(w, r, configValue{Key: key, Value: v, Source: "invalid"})
		return
	}
	s.apiData(w, r, configValue{Key: key, Value: v, Source: "cluster"})
}

func (s *Server) putConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if !s.readAPI(w, r, &req) {
		return
	}
	if s.config == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "config store not configured")
		return
	}
	key := req.Key
	if err := config.Validate(key, req.Value); err != nil {
		s.apiError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.config.Put(r.Context(), key, req.Value); err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	s.notifyOnline(r.Context(), "config")
	s.apiData(w, r, configValue{Key: key, Value: req.Value, Source: "cluster"})
}

func (s *Server) deleteConfig(w http.ResponseWriter, r *http.Request) {
	var in configKeyRequest
	if !s.readAPI(w, r, &in) {
		return
	}
	if s.config == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "config store not configured")
		return
	}
	key := in.Key
	if _, known := config.Lookup(key); !known {
		s.apiError(w, r, http.StatusBadRequest, "unknown config key")
		return
	}
	if err := s.config.Delete(r.Context(), key); err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	s.notifyOnline(r.Context(), "config")
	s.apiData(w, r, configValue{Key: key, Value: "", Source: "unset"})
}

type renewRequest struct {
	Cert      []byte `json:"cert"`
	CSR       []byte `json:"csr"`
	Nonce     []byte `json:"nonce"`
	Signature []byte `json:"signature"`
}

type renewResponse struct {
	Cert []byte `json:"cert"`
	CA   []byte `json:"ca"`
}

func (s *Server) renew(w http.ResponseWriter, r *http.Request) {
	var req renewRequest
	if !s.readAPI(w, r, &req) {
		return
	}
	cert, err := pki.ParseCertificate(req.Cert)
	if err != nil {
		s.apiError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	if err := cert.CheckSignatureFrom(s.ca.Cert); err != nil {
		s.apiError(w, r, http.StatusUnauthorized, "certificate is not signed by this CA")
		return
	}
	if time.Now().After(cert.NotAfter) {
		s.apiError(w, r, http.StatusUnauthorized, "certificate expired")
		return
	}
	nodeID, err := pki.NodeIDFromCert(cert)
	if err != nil {
		s.apiError(w, r, http.StatusUnauthorized, err.Error())
		return
	}
	if s.revocations != nil {
		serials, _ := s.revocations.List(r.Context())
		for _, serial := range serials {
			if serial == cert.SerialNumber.Text(16) {
				s.apiError(w, r, http.StatusUnauthorized, "certificate revoked")
				return
			}
		}
	}
	csr, err := x509.ParseCertificateRequest(req.CSR)
	if err != nil || csr.CheckSignature() != nil {
		s.apiError(w, r, http.StatusBadRequest, "invalid csr")
		return
	}
	if csr.Subject.CommonName != nodeID {
		s.apiError(w, r, http.StatusBadRequest, "csr subject does not match certificate")
		return
	}
	pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || !pki.Verify(pub, append(append([]byte{}, req.CSR...), req.Nonce...), req.Signature) {
		s.apiError(w, r, http.StatusUnauthorized, "renewal proof is invalid")
		return
	}
	newCert, err := s.ca.Issue(req.CSR, nodeID, 7*24*time.Hour)
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	if s.control != nil {
		newParsed, parseErr := pki.ParseCertificate(newCert)
		if parseErr != nil {
			s.apiError(w, r, http.StatusInternalServerError, parseErr.Error())
			return
		}
		if err := s.control.RenewCertSerial(r.Context(), nodeID, cert.SerialNumber.Text(16), newParsed.SerialNumber.Text(16)); err != nil {
			s.apiError(w, r, http.StatusUnauthorized, err.Error())
			return
		}
	}
	s.apiData(w, r, renewResponse{
		Cert: newCert,
		CA:   s.ca.CertPEM,
	})
}

func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Serial string `json:"serial"`
	}
	if !s.readAPI(w, r, &req) {
		return
	}
	if s.revocations == nil && s.control == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "revocation store not configured")
		return
	}
	if req.Serial == "" {
		s.apiError(w, r, http.StatusBadRequest, "serial is required")
		return
	}
	if s.control != nil {
		nodeID, err := s.control.RevokeBySerial(r.Context(), req.Serial)
		if err != nil {
			s.apiError(w, r, http.StatusInternalServerError, err.Error())
			return
		}
		if nodeID != "" && s.controlRedis != nil {
			if n, err := s.control.Node(r.Context(), nodeID); err == nil {
				_ = s.controlRedis.ClearNode(r.Context(), n.Registration.Index)
			}
		}
		s.apiData(w, r, req)
		return
	}
	if err := s.revocations.Revoke(r.Context(), req.Serial); err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	s.apiData(w, r, req)
}

func (s *Server) crl(w http.ResponseWriter, r *http.Request) {
	var req struct{}
	if !s.readAPI(w, r, &req) {
		return
	}
	if s.revocations == nil {
		s.apiError(w, r, http.StatusNotImplemented, "revocation store not configured")
		return
	}
	serials, err := s.revocations.List(r.Context())
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	pemBytes, err := s.ca.CRL(serials, 24*time.Hour)
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	s.apiData(w, r, map[string]string{"crl_pem": string(pemBytes)})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
