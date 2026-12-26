package mgr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/danielrqzeng/cloudnet/internal/controlproto"
	"github.com/danielrqzeng/cloudnet/internal/controlredis"
	"github.com/danielrqzeng/cloudnet/internal/controlstore"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/pki"
)

func controlTestServer(t *testing.T) (*Server, *controlstore.Store, *controlredis.RedisStore, *httptest.Server) {
	t.Helper()
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	cs, err := controlstore.Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mr.Close)
	rs, err := controlredis.New(mr.Addr(), "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(NewControlRegistry(cs, rs), "admin-token", ca, NewControlJoinTokens(cs, []byte("secret")))
	s.testBypassAuth = true
	s.SetControl(cs, rs, "http://127.0.0.1:18443", 10*time.Second)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, cs, rs, ts
}

func TestControlNodeOnlineAndNotifier(t *testing.T) {
	s, cs, rs, ts := controlTestServer(t)
	reg := model.NodeRegistration{ID: "proxy-300", Index: 300, Type: "proxy"}
	if err := cs.UpsertNode(t.Context(), reg, "aa"); err != nil {
		t.Fatal(err)
	}
	if err := rs.UpsertNode(t.Context(), reg, time.Minute); err != nil {
		t.Fatal(err)
	}
	mgrReg := model.NodeRegistration{ID: "mgr-400", Index: 400, Type: "mgr"}
	if err := cs.UpsertNode(t.Context(), mgrReg, "bb"); err != nil {
		t.Fatal(err)
	}
	if err := rs.UpsertNode(t.Context(), mgrReg, time.Minute); err != nil {
		t.Fatal(err)
	}

	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/nodes/list", "admin-token", nil)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("list status %d", resp.StatusCode)
	}
	var list struct {
		Nodes []nodeView `json:"nodes"`
	}
	decodeAPIData(t, resp, &list)
	seen := map[uint32]nodeView{}
	for _, n := range list.Nodes {
		seen[n.Index] = n
	}
	if seen[300].Online == nil || !*seen[300].Online {
		t.Fatalf("proxy online = %+v", seen[300])
	}
	if seen[400].Online == nil || !*seen[400].Online {
		t.Fatalf("mgr online = %+v", seen[400])
	}

	got := []uint32{}
	s.SetNodeNotifier(func(target uint32, _ string) { got = append(got, target) })
	s.notifyOnline(t.Context(), "config")
	if len(got) != 1 || got[0] != 300 {
		t.Fatalf("notice targets = %v, want [300]", got)
	}
}

func TestControlNodeSyncAndAck(t *testing.T) {
	_, cs, rs, ts := controlTestServer(t)
	reg := model.NodeRegistration{ID: "embed-200", Index: 200, Type: "embed"}
	if err := cs.UpsertNode(t.Context(), reg, "cc"); err != nil {
		t.Fatal(err)
	}
	token, err := cs.IssueToken(t.Context(), "embed-200")
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := cs.CreateCommand(t.Context(), "embed-200", "drain", json.RawMessage(`{}`), time.Now().Add(time.Hour).Unix())
	if err != nil {
		t.Fatal(err)
	}
	body := controlproto.SyncRequest{
		EdgeTTLSeconds: 90,
		Edges:          []controlproto.Edge{{From: 200, To: 300, RTTms: 1.2}},
		Acks:           []controlproto.Ack{{CommandID: cmd.ID, OK: true}},
	}
	resp := doAPI(t, ts.URL+"/cloudnet/node/api/v1/sync", token, body)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("sync status %d", resp.StatusCode)
	}
	var out controlproto.SyncResponse
	decodeAPIData(t, resp, &out)
	if len(out.Commands) != 0 {
		t.Fatalf("commands after ack = %+v", out.Commands)
	}
	presence, err := rs.ListPresence(t.Context())
	if err != nil || !presence[200] {
		t.Fatalf("presence 200 = %v, err %v", presence, err)
	}
	edges, err := rs.ListEdges(t.Context())
	if err != nil || len(edges) != 1 || edges[0].From != 200 || edges[0].To != 300 {
		t.Fatalf("edges = %+v, err %v", edges, err)
	}
}

func TestNodeAPIStatsEnvelope(t *testing.T) {
	_, cs, _, ts := controlTestServer(t)
	reg := model.NodeRegistration{ID: "embed-201", Index: 201, Type: "embed"}
	if err := cs.UpsertNode(t.Context(), reg, "cc"); err != nil {
		t.Fatal(err)
	}
	token, err := cs.IssueToken(t.Context(), reg.ID)
	if err != nil {
		t.Fatal(err)
	}
	bucket := time.Now().Unix()
	body := controlproto.StatsRequest{Rows: []controlproto.StatRow{
		{ID: "traffic-1", Kind: "traffic", Bucket: bucket, Direction: "in", FromNode: 201, ToNode: 300, Packets: 5, Bytes: 500},
		{ID: "session-1", Kind: "session", Bucket: bucket, Type: "session", Created: 1, Closed: 2, Packets: 1, Bytes: 10},
	}}
	resp := doAPI(t, ts.URL+"/cloudnet/node/api/v1/stats", token, body)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("stats status %d", resp.StatusCode)
	}
	var out controlproto.StatsResponse
	decodeAPIData(t, resp, &out)
	if out.Accepted != 2 {
		t.Fatalf("accepted = %d, want 2", out.Accepted)
	}
	traffic, err := cs.TrafficSince(t.Context(), 0)
	if err != nil || len(traffic) != 1 || traffic[0].NodeID != reg.ID || traffic[0].Bytes != 500 {
		t.Fatalf("traffic = %+v, err = %v", traffic, err)
	}
	stats, err := cs.SessionStatsSince(t.Context(), 0)
	if err != nil || len(stats) != 1 || stats[0].NodeID != reg.ID || stats[0].Bytes != 10 {
		t.Fatalf("session stats = %+v, err = %v", stats, err)
	}
}

func TestCredentialIsolationBetweenMgrAndNodeAPIs(t *testing.T) {
	s, cs, _, ts := controlTestServer(t)
	s.testBypassAuth = false
	if err := cs.UpsertNode(t.Context(), model.NodeRegistration{ID: "embed-200", Index: 200, Type: "embed"}, "cc"); err != nil {
		t.Fatal(err)
	}
	nodeToken, err := cs.IssueToken(t.Context(), "embed-200")
	if err != nil {
		t.Fatal(err)
	}
	// A valid node control token is not accepted by the mgr user API.
	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/nodes/list", nodeToken, map[string]any{})
	env := readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusUnauthorized || env.Code != http.StatusUnauthorized {
		t.Fatalf("node token on mgr API = %d code=%d, want 401", resp.StatusCode, env.Code)
	}
	// A node API key is not a manager login; the manager page redirects to login.
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	pageReq, err := http.NewRequest(http.MethodGet, ts.URL+"/cloudnet/mgr/", nil)
	if err != nil {
		t.Fatal(err)
	}
	pageReq.Header.Set("Authorization", "Bearer "+nodeToken)
	pageResp, err := noRedirect.Do(pageReq)
	if err != nil {
		t.Fatal(err)
	}
	pageResp.Body.Close()
	if pageResp.StatusCode != http.StatusFound || !strings.HasPrefix(pageResp.Header.Get("Location"), "/cloudnet/mgr/login?next=") {
		t.Fatalf("node token on mgr page = %d %q, want 302 login", pageResp.StatusCode, pageResp.Header.Get("Location"))
	}
	// The mgr API key is not accepted by the new node API.
	resp = doAPI(t, ts.URL+"/cloudnet/node/api/v1/sync", "admin-token", map[string]any{})
	env = readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusUnauthorized || env.Code != http.StatusUnauthorized {
		t.Fatalf("mgr key on node API = %d code=%d, want 401 envelope", resp.StatusCode, env.Code)
	}
}

func TestNodeStatsBodyLimitPreservesLargePayloads(t *testing.T) {
	_, cs, _, ts := controlTestServer(t)
	reg := model.NodeRegistration{ID: "embed-202", Index: 202, Type: "embed"}
	if err := cs.UpsertNode(t.Context(), reg, "cc"); err != nil {
		t.Fatal(err)
	}
	token, err := cs.IssueToken(t.Context(), reg.ID)
	if err != nil {
		t.Fatal(err)
	}
	bucket := time.Now().Unix()
	body := controlproto.StatsRequest{Rows: []controlproto.StatRow{{
		ID: strings.Repeat("x", 1<<20), Kind: "traffic", Bucket: bucket, Direction: "in",
		FromNode: 202, ToNode: 300, Packets: 1, Bytes: 2,
	}}}
	resp := doAPI(t, ts.URL+"/cloudnet/node/api/v1/stats", token, body)
	var out controlproto.StatsResponse
	decodeAPIData(t, resp, &out)
	if out.Accepted != 1 {
		t.Fatalf("large stats accepted = %d, want 1", out.Accepted)
	}

	tooBig := controlproto.StatsRequest{Rows: []controlproto.StatRow{{
		ID: strings.Repeat("x", 9<<20), Kind: "traffic", Bucket: bucket,
		Direction: "in", FromNode: 202, ToNode: 300, Packets: 1, Bytes: 2,
	}}}
	resp = doAPI(t, ts.URL+"/cloudnet/node/api/v1/stats", token, tooBig)
	env := readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusRequestEntityTooLarge || env.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize stats = %d code=%d, want 413", resp.StatusCode, env.Code)
	}
}
