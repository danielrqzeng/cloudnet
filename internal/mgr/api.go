package mgr

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/session"

	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/drain"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/pki"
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
			writeError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Server) listNodes(w http.ResponseWriter, r *http.Request) {
	filter := map[string]string{}
	for _, raw := range r.URL.Query()["label"] {
		k, v, ok := strings.Cut(raw, "=")
		if !ok || k == "" {
			writeError(w, http.StatusBadRequest, "label must be key=value")
			return
		}
		filter[k] = v
	}
	nodes, err := s.store.ListNodes(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	registered := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		registered[n.ID] = true
	}
	if len(filter) == 0 {
		edges, err := s.topologyEdges(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		nodes = withTopologySyntheticNodes(nodes, edges)
	}
	views := make([]nodeView, 0, len(nodes))
	for _, n := range nodes {
		_, ok := registered[n.ID]
		views = append(views, nodeView{NodeRegistration: n, Synthetic: !ok, Registered: ok})
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Index < views[j].Index })
	var drains map[uint32]drain.State
	if s.drainKV != nil {
		drains, _ = drain.Load(r.Context(), s.drainKV, s.drainPrefix)
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": views, "drains": drains})
}

func (s *Server) getNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if n, err := s.store.GetNode(r.Context(), id); err == nil {
		writeJSON(w, http.StatusOK, nodeView{NodeRegistration: n, Registered: true})
		return
	}
	nodes, err := s.store.ListNodes(r.Context(), nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	edges, err := s.topologyEdges(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, n := range withTopologySyntheticNodes(nodes, edges) {
		if n.ID == id {
			writeJSON(w, http.StatusOK, nodeView{NodeRegistration: n, Synthetic: true})
			return
		}
	}
	writeError(w, http.StatusNotFound, "node not found")
}

type nodeView struct {
	model.NodeRegistration
	Synthetic  bool `json:"synthetic,omitempty"`
	Registered bool `json:"registered"`
}

func (s *Server) putNode(w http.ResponseWriter, r *http.Request) {
	var n model.NodeRegistration
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&n); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if n.ID == "" {
		n.ID = r.PathValue("id")
	}
	if n.ID != r.PathValue("id") {
		writeError(w, http.StatusBadRequest, "id mismatch")
		return
	}
	if err := n.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.PutNode(r.Context(), n); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, n)
}

type issueTokenRequest struct {
	NodeID     string            `json:"node_id"`
	TTLSeconds int               `json:"ttl_seconds"`
	Labels     map[string]string `json:"labels"`
}

func (s *Server) issueToken(w http.ResponseWriter, r *http.Request) {
	var req issueTokenRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.NodeID == "" {
		writeError(w, http.StatusBadRequest, "node_id is required")
		return
	}
	ttl := time.Duration(req.TTLSeconds) * time.Second
	if ttl <= 0 || ttl > 24*time.Hour {
		ttl = time.Hour
	}
	token, err := s.tokens.Issue(req.NodeID, req.Labels, ttl)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

type joinRequest struct {
	Token string                 `json:"token"`
	CSR   []byte                 `json:"csr"`
	Node  model.NodeRegistration `json:"node"`
}

type joinResponse struct {
	Cert          []byte   `json:"cert"`
	CA            []byte   `json:"ca"`
	EtcdEndpoints []string `json:"etcd_endpoints"`
	EtcdUser      string   `json:"etcd_user,omitempty"`
	EtcdPassword  string   `json:"etcd_password,omitempty"`
}

func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	var req joinRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Node.ID == "" || len(req.CSR) == 0 {
		writeError(w, http.StatusBadRequest, "node.id and csr are required")
		return
	}
	if err := req.Node.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.tokens.Consume(req.Token, req.Node.ID); err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	certPEM, err := s.ca.Issue(req.CSR, req.Node.ID, 7*24*time.Hour)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	resp := joinResponse{
		Cert:          certPEM,
		CA:            s.ca.CertPEM,
		EtcdEndpoints: s.etcd,
	}
	if s.provisioner != nil {
		user, pass, err := s.provisioner.ProvisionNode(r.Context(), req.Node.ID, req.Node.Index)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		resp.EtcdUser, resp.EtcdPassword = user, pass
	}
	writeJSON(w, http.StatusOK, resp)
}

type configValue struct {
	Key     string `json:"key,omitempty"`
	Value   string `json:"value"`
	Source  string `json:"source,omitempty"`
	Default *int   `json:"default,omitempty"`
}

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	if s.config == nil {
		writeError(w, http.StatusNotImplemented, "config store not configured")
		return
	}
	key := r.PathValue("key")
	def, known := config.Lookup(key)
	if !known {
		writeError(w, http.StatusBadRequest, "unknown config key")
		return
	}
	v, ok, err := s.config.Get(r.Context(), key)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		if def.HasDefault {
			value := strconv.Itoa(def.Default)
			writeJSON(w, http.StatusOK, configValue{Key: key, Value: value, Source: "default", Default: &def.Default})
			return
		}
		writeJSON(w, http.StatusOK, configValue{Key: key, Value: "", Source: "unset"})
		return
	}
	if _, err := config.Parse(key, v); err != nil {
		writeJSON(w, http.StatusOK, configValue{Key: key, Value: v, Source: "invalid"})
		return
	}
	writeJSON(w, http.StatusOK, configValue{Key: key, Value: v, Source: "cluster"})
}

func (s *Server) putConfig(w http.ResponseWriter, r *http.Request) {
	if s.config == nil {
		writeError(w, http.StatusNotImplemented, "config store not configured")
		return
	}
	var req configValue
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	key := r.PathValue("key")
	if err := config.Validate(key, req.Value); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.config.Put(r.Context(), key, req.Value); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, configValue{Key: key, Value: req.Value, Source: "cluster"})
}

func (s *Server) deleteConfig(w http.ResponseWriter, r *http.Request) {
	if s.config == nil {
		writeError(w, http.StatusNotImplemented, "config store not configured")
		return
	}
	key := r.PathValue("key")
	if _, known := config.Lookup(key); !known {
		writeError(w, http.StatusBadRequest, "unknown config key")
		return
	}
	if err := s.config.Delete(r.Context(), key); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, configValue{Key: key, Value: "", Source: "unset"})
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
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	cert, err := pki.ParseCertificate(req.Cert)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := cert.CheckSignatureFrom(s.ca.Cert); err != nil {
		writeError(w, http.StatusUnauthorized, "certificate is not signed by this CA")
		return
	}
	if time.Now().After(cert.NotAfter) {
		writeError(w, http.StatusUnauthorized, "certificate expired")
		return
	}
	nodeID, err := pki.NodeIDFromCert(cert)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	if s.revocations != nil {
		serials, _ := s.revocations.List(r.Context())
		for _, serial := range serials {
			if serial == cert.SerialNumber.Text(16) {
				writeError(w, http.StatusUnauthorized, "certificate revoked")
				return
			}
		}
	}
	csr, err := x509.ParseCertificateRequest(req.CSR)
	if err != nil || csr.CheckSignature() != nil {
		writeError(w, http.StatusBadRequest, "invalid csr")
		return
	}
	if csr.Subject.CommonName != nodeID {
		writeError(w, http.StatusBadRequest, "csr subject does not match certificate")
		return
	}
	pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || !pki.Verify(pub, append(append([]byte{}, req.CSR...), req.Nonce...), req.Signature) {
		writeError(w, http.StatusUnauthorized, "renewal proof is invalid")
		return
	}
	newCert, err := s.ca.Issue(req.CSR, nodeID, 7*24*time.Hour)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, renewResponse{
		Cert: newCert,
		CA:   s.ca.CertPEM,
	})
}

func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	if s.revocations == nil {
		writeError(w, http.StatusNotImplemented, "revocation store not configured")
		return
	}
	var req struct {
		Serial string `json:"serial"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || req.Serial == "" {
		writeError(w, http.StatusBadRequest, "serial is required")
		return
	}
	if err := s.revocations.Revoke(r.Context(), req.Serial); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, req)
}

func (s *Server) crl(w http.ResponseWriter, r *http.Request) {
	if s.revocations == nil {
		writeError(w, http.StatusNotImplemented, "revocation store not configured")
		return
	}
	serials, err := s.revocations.List(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	pemBytes, err := s.ca.CRL(serials, 24*time.Hour)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/pkix-crl")
	_, _ = w.Write(pemBytes)
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request) {
	type response struct {
		Sessions []session.Stats `json:"sessions"`
	}
	if s.sessionStore != nil {
		filter := session.Filter{
			Since: time.Now().Add(-24 * time.Hour),
			Limit: 100,
		}
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 1000 {
				filter.Limit = n
			}
		}
		if raw := r.URL.Query().Get("since"); raw != "" {
			if d, err := time.ParseDuration(raw); err == nil {
				filter.Since = time.Now().Add(-d)
			}
		}
		if raw := r.URL.Query().Get("node"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil {
				filter.NodeID = uint32(n)
			}
		}
		rows, err := s.sessionStore.List(r.Context(), filter)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, response{Sessions: rows})
		return
	}
	if s.sessions == nil {
		writeJSON(w, http.StatusOK, response{})
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}
	since := time.Now().Add(-24 * time.Hour)
	if raw := r.URL.Query().Get("since"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil {
			since = time.Now().Add(-d)
		} else if t, err := time.Parse(time.RFC3339, raw); err == nil {
			since = t
		}
	}
	nodeFilter := r.URL.Query().Get("node")

	all, err := s.sessions.List(r.Context(), s.sessionPrefix+"/sessions/")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]session.Stats, 0, len(all))
	for _, raw := range all {
		var st session.Stats
		if json.Unmarshal([]byte(raw), &st) != nil {
			continue
		}
		if st.Start.Before(since) {
			continue
		}
		if nodeFilter != "" && strconv.FormatUint(uint64(st.NodeID), 10) != nodeFilter {
			continue
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.After(out[j].Start) })
	if len(out) > limit {
		out = out[:limit]
	}
	writeJSON(w, http.StatusOK, response{Sessions: out})
}

func (s *Server) ingestSessionBatch(w http.ResponseWriter, r *http.Request) {
	if s.sessionStore == nil {
		writeError(w, http.StatusNotImplemented, "session store not configured")
		return
	}
	var batch session.Batch
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&batch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := s.sessionStore.Ingest(r.Context(), batch); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{
		"stats":   len(batch.Stats),
		"buckets": len(batch.Buckets),
	})
}

func (s *Server) getSession(w http.ResponseWriter, r *http.Request) {
	if s.sessionStore == nil {
		writeError(w, http.StatusNotImplemented, "session store not configured")
		return
	}
	st, buckets, err := s.sessionStore.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "session not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	paths, _ := s.sessionStore.Paths(r.Context(), st.Session)
	writeJSON(w, http.StatusOK, map[string]any{
		"session": st,
		"buckets": buckets,
		"paths":   paths,
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
