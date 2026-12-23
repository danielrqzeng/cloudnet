package controlstore

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state", "control.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open(%q): %v", path, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func testRegistration(id string, index uint32, typ string) model.NodeRegistration {
	return model.NodeRegistration{
		ID:         id,
		Index:      index,
		Type:       typ,
		Region:     "hkg",
		Labels:     map[string]string{"role": "test"},
		Inner:      model.Inner{Scheme: "quic", ExternalAddr: "127.0.0.1:1"},
		ExternalIP: "192.0.2.1",
	}
}

func seedNode(t *testing.T, s *Store, reg model.NodeRegistration, serial string) {
	t.Helper()
	if err := s.UpsertNode(context.Background(), reg, serial); err != nil {
		t.Fatalf("UpsertNode(%s): %v", reg.ID, err)
	}
}

func seedToken(t *testing.T, s *Store, nodeID string) string {
	t.Helper()
	token, err := s.IssueToken(context.Background(), nodeID)
	if err != nil {
		t.Fatalf("IssueToken(%s): %v", nodeID, err)
	}
	return token
}

func countRows(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

func queryInt64(t *testing.T, s *Store, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := s.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return n
}

func trafficTotals(rows []TrafficDelta, nodeID string, bucket int64, direction string, from, to uint32) (packets, bytes uint64) {
	for _, r := range rows {
		if r.NodeID == nodeID && r.Bucket == bucket && r.Direction == direction && r.FromNode == from && r.ToNode == to {
			packets += r.Packets
			bytes += r.Bytes
		}
	}
	return packets, bytes
}

func sessionTotals(rows []SessionStatDelta, nodeID string, bucket int64, typ string) (created, closed, packets, bytes uint64) {
	for _, r := range rows {
		if r.NodeID == nodeID && r.Bucket == bucket && r.Type == typ {
			created += r.Created
			closed += r.Closed
			packets += r.Packets
			bytes += r.Bytes
		}
	}
	return created, closed, packets, bytes
}

func TestOpenRequiresPath(t *testing.T) {
	if _, err := Open(""); err == nil {
		t.Fatal(`Open("") should fail`)
	}
}

func TestPersistenceAcrossReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "nested", "state", "control.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open(%q): %v", path, err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = s.Close()
		}
	}()

	proxy := testRegistration("proxy-300", 300, "proxy")
	embed := testRegistration("embed-200", 200, "embed")
	seedNode(t, s, proxy, "serial-proxy")
	seedNode(t, s, embed, "serial-embed")
	proxyToken := seedToken(t, s, proxy.ID)
	embedToken := seedToken(t, s, embed.ID)
	if _, err := s.AuthenticateToken(ctx, proxyToken); err != nil {
		t.Fatalf("AuthenticateToken: %v", err)
	}

	rev, err := s.SetConfig(ctx, "probe_interval_second", "30")
	if err != nil || rev != 1 {
		t.Fatalf("SetConfig(probe)=%d,%v want 1,nil", rev, err)
	}
	if rev, err = s.SetConfig(ctx, "drain_default_second", "60"); err != nil || rev != 2 {
		t.Fatalf("SetConfig(drain)=%d,%v want 2,nil", rev, err)
	}

	cmd, err := s.CreateCommand(ctx, proxy.ID, "drain",
		map[string]any{"grace_seconds": 30, "close_at": 1650, "exit_at": 1680}, 9999)
	if err != nil {
		t.Fatalf("CreateCommand: %v", err)
	}
	if err := s.AckCommand(ctx, proxy.ID, cmd.ID, true, "applied"); err != nil {
		t.Fatalf("AckCommand: %v", err)
	}

	traffic := TrafficRow{ID: "traffic-1", Bucket: 300, Direction: "in", FromNode: 200, ToNode: 300, Packets: 5, Bytes: 500}
	session := SessionStatRow{ID: "session-1", Bucket: 300, Type: "session", Created: 2, Closed: 1, Packets: 7, Bytes: 70}
	if err := s.IngestTraffic(ctx, proxy.ID, []TrafficRow{traffic}); err != nil {
		t.Fatalf("IngestTraffic: %v", err)
	}
	if err := s.IngestSessionStats(ctx, proxy.ID, []SessionStatRow{session}); err != nil {
		t.Fatalf("IngestSessionStats: %v", err)
	}

	expires := time.Now().Add(time.Hour).Unix()
	if err := s.SaveJoinToken(ctx, "used-jti", embed.ID, expires); err != nil {
		t.Fatalf("SaveJoinToken: %v", err)
	}
	if err := s.ConsumeJoinToken(ctx, "used-jti", embed.ID); err != nil {
		t.Fatalf("ConsumeJoinToken: %v", err)
	}
	if err := s.SaveJoinToken(ctx, "fresh-jti", embed.ID, expires); err != nil {
		t.Fatalf("SaveJoinToken: %v", err)
	}

	if err := s.RevokeNode(ctx, embed.ID, "serial-embed"); err != nil {
		t.Fatalf("RevokeNode: %v", err)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	closed = true
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen(%q): %v", path, err)
	}
	t.Cleanup(func() { _ = s2.Close() })

	n, err := s2.Node(ctx, proxy.ID)
	if err != nil {
		t.Fatalf("Node after reopen: %v", err)
	}
	if n.Registration.ID != proxy.ID || n.Registration.Index != 300 || n.Registration.Type != "proxy" {
		t.Fatalf("node identity not persisted: %+v", n.Registration)
	}
	if n.CertSerial != "serial-proxy" || n.CreatedAt == 0 || n.UpdatedAt == 0 || n.RevokedAt != 0 {
		t.Fatalf("node metadata not persisted: %+v", n)
	}
	if n.Registration.Region != "hkg" || n.Registration.Labels["role"] != "test" ||
		n.Registration.Inner.Scheme != "quic" || n.Registration.ExternalIP != "192.0.2.1" {
		t.Fatalf("registration JSON not round-tripped: %+v", n.Registration)
	}

	all, err := s2.Nodes(ctx)
	if err != nil {
		t.Fatalf("Nodes after reopen: %v", err)
	}
	if len(all) != 2 || all[0].Registration.Index != 200 || all[1].Registration.Index != 300 {
		t.Fatalf("Nodes after reopen = %+v, want sorted 200,300", all)
	}

	if _, err := s2.AuthenticateToken(ctx, proxyToken); err != nil {
		t.Fatalf("token not persisted across reopen: %v", err)
	}
	if _, err := s2.AuthenticateToken(ctx, embedToken); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("revoked token after reopen err=%v, want ErrTokenInvalid", err)
	}

	cfg, cfgRev, err := s2.Config(ctx)
	if err != nil {
		t.Fatalf("Config after reopen: %v", err)
	}
	if cfgRev != 2 || cfg["probe_interval_second"] != "30" || cfg["drain_default_second"] != "60" || len(cfg) != 2 {
		t.Fatalf("config after reopen = %v rev %d", cfg, cfgRev)
	}

	cmds, err := s2.ListCommands(ctx, proxy.ID, false)
	if err != nil {
		t.Fatalf("ListCommands after reopen: %v", err)
	}
	if len(cmds) != 1 || cmds[0].ID != cmd.ID || cmds[0].Seq != 1 || !cmds[0].OK ||
		cmds[0].Result != "applied" || cmds[0].AckedAt == 0 || cmds[0].ExpiresAt != 9999 {
		t.Fatalf("command after reopen = %+v", cmds)
	}
	var params map[string]float64
	if err := json.Unmarshal(cmds[0].Params, &params); err != nil || params["grace_seconds"] != 30 || params["exit_at"] != 1680 {
		t.Fatalf("command params after reopen = %s, err %v", cmds[0].Params, err)
	}

	tr, err := s2.TrafficSince(ctx, 0)
	if err != nil {
		t.Fatalf("TrafficSince after reopen: %v", err)
	}
	if p, b := trafficTotals(tr, proxy.ID, 300, "in", 200, 300); p != 5 || b != 500 {
		t.Fatalf("traffic after reopen = %d/%d, want 5/500", p, b)
	}
	ss, err := s2.SessionStatsSince(ctx, 0)
	if err != nil {
		t.Fatalf("SessionStatsSince after reopen: %v", err)
	}
	if c, cl, p, b := sessionTotals(ss, proxy.ID, 300, "session"); c != 2 || cl != 1 || p != 7 || b != 70 {
		t.Fatalf("session stats after reopen = %d/%d/%d/%d, want 2/1/7/70", c, cl, p, b)
	}

	if err := s2.ConsumeJoinToken(ctx, "used-jti", embed.ID); err == nil {
		t.Fatal("consumed join token was usable again after reopen")
	}
	if err := s2.ConsumeJoinToken(ctx, "fresh-jti", embed.ID); err != nil {
		t.Fatalf("unused join token not persisted across reopen: %v", err)
	}
	if err := s2.ConsumeJoinToken(ctx, "fresh-jti", embed.ID); err == nil {
		t.Fatal("join token was usable twice")
	}

	en, err := s2.Node(ctx, embed.ID)
	if err != nil {
		t.Fatalf("Node(embed) after reopen: %v", err)
	}
	if en.RevokedAt == 0 {
		t.Fatal("node revocation not persisted across reopen")
	}
	if n := countRows(t, s2, `SELECT COUNT(*) FROM revocations WHERE serial=?`, "serial-embed"); n != 1 {
		t.Fatalf("revocation rows for serial-embed = %d, want 1", n)
	}
}

func TestUpsertNodeAndLookup(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	reg := testRegistration("proxy-300", 300, "proxy")
	seedNode(t, s, reg, "serial-1")

	n, err := s.Node(ctx, reg.ID)
	if err != nil {
		t.Fatalf("Node: %v", err)
	}
	if n.Registration.ID != reg.ID || n.Registration.Index != 300 || n.Registration.Type != "proxy" ||
		n.CertSerial != "serial-1" || n.CreatedAt == 0 || n.UpdatedAt == 0 || n.RevokedAt != 0 {
		t.Fatalf("Node = %+v", n)
	}
	byIndex, err := s.NodeByIndex(ctx, 300)
	if err != nil || byIndex.Registration.ID != reg.ID {
		t.Fatalf("NodeByIndex = %+v, %v", byIndex, err)
	}

	reg2 := reg
	reg2.Region = "deu"
	reg2.Labels = map[string]string{"role": "updated"}
	reg2.Inner.ExternalAddr = "10.0.0.1:443"
	if err := s.UpsertNode(ctx, reg2, ""); err != nil {
		t.Fatalf("UpsertNode metadata update: %v", err)
	}
	n2, err := s.Node(ctx, reg.ID)
	if err != nil {
		t.Fatalf("Node after metadata update: %v", err)
	}
	if n2.Registration.Region != "deu" || n2.Registration.Labels["role"] != "updated" ||
		n2.Registration.Inner.ExternalAddr != "10.0.0.1:443" {
		t.Fatalf("metadata not updated: %+v", n2.Registration)
	}
	if n2.CertSerial != "serial-1" {
		t.Fatalf("empty cert serial overwrote stored serial: %q", n2.CertSerial)
	}
	if n2.CreatedAt != n.CreatedAt || n2.UpdatedAt < n.UpdatedAt {
		t.Fatalf("timestamps changed unexpectedly: before=%+v after=%+v", n, n2)
	}

	seedNode(t, s, testRegistration("embed-200", 200, "embed"), "serial-2")
	nodes, err := s.Nodes(ctx)
	if err != nil {
		t.Fatalf("Nodes: %v", err)
	}
	if len(nodes) != 2 || nodes[0].Registration.Index != 200 || nodes[1].Registration.Index != 300 {
		t.Fatalf("Nodes = %+v, want ordered by index", nodes)
	}

	if _, err := s.Node(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Node(missing) err = %v, want ErrNotFound", err)
	}
	if _, err := s.NodeByIndex(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("NodeByIndex(999) err = %v, want ErrNotFound", err)
	}

	for _, bad := range []model.NodeRegistration{
		{Index: 1, Type: "proxy"},
		{ID: "x", Type: "proxy"},
		{ID: "x", Index: 1},
	} {
		if err := s.UpsertNode(ctx, bad, "s"); err == nil {
			t.Fatalf("UpsertNode(%+v) with missing required fields succeeded", bad)
		}
	}
}

func TestUpsertNodeImmutableIndexAndType(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	reg := testRegistration("proxy-300", 300, "proxy")
	seedNode(t, s, reg, "serial-a")

	badIndex := reg
	badIndex.Index = 301
	if err := s.UpsertNode(ctx, badIndex, "serial-b"); !errors.Is(err, ErrNodeClaimed) {
		t.Fatalf("same id new index err = %v, want ErrNodeClaimed", err)
	}

	badType := reg
	badType.Type = "embed"
	if err := s.UpsertNode(ctx, badType, "serial-b"); !errors.Is(err, ErrNodeClaimed) {
		t.Fatalf("same id new type err = %v, want ErrNodeClaimed", err)
	}

	otherID := testRegistration("proxy-999", 300, "proxy")
	if err := s.UpsertNode(ctx, otherID, "serial-b"); !errors.Is(err, ErrNodeClaimed) {
		t.Fatalf("different id same index err = %v, want ErrNodeClaimed", err)
	}
	otherID.Type = "embed"
	if err := s.UpsertNode(ctx, otherID, "serial-b"); !errors.Is(err, ErrNodeClaimed) {
		t.Fatalf("different id same index (other type) err = %v, want ErrNodeClaimed", err)
	}

	n, err := s.Node(ctx, reg.ID)
	if err != nil {
		t.Fatalf("Node after rejected upserts: %v", err)
	}
	if n.Registration.Index != 300 || n.Registration.Type != "proxy" || n.CertSerial != "serial-a" {
		t.Fatalf("rejected upserts modified the original node: %+v", n)
	}
	nodes, err := s.Nodes(ctx)
	if err != nil {
		t.Fatalf("Nodes: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("rejected upserts created nodes: %+v", nodes)
	}
}

func TestTokenIssueAuthenticateRevoke(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	reg := testRegistration("proxy-300", 300, "proxy")
	seedNode(t, s, reg, "serial-1")

	if _, err := s.IssueToken(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("IssueToken(missing) err = %v, want ErrNotFound", err)
	}

	token := seedToken(t, s, reg.ID)
	if token == "" {
		t.Fatal("IssueToken returned an empty token")
	}
	hash := queryInt64String(t, s, `SELECT token_hash FROM node_tokens WHERE node_id=?`, reg.ID)
	if hash != tokenHash(token) {
		t.Fatalf("stored token hash = %q, want SHA-256 %q", hash, tokenHash(token))
	}
	if hash == token {
		t.Fatal("node token stored in plaintext")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM node_tokens WHERE token_hash=?`, tokenHash(token)); n != 1 {
		t.Fatalf("token hash rows = %d, want 1", n)
	}

	if _, err := s.AuthenticateToken(ctx, ""); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("AuthenticateToken(empty) err = %v, want ErrTokenInvalid", err)
	}
	if _, err := s.AuthenticateToken(ctx, "wrong"); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("AuthenticateToken(wrong) err = %v, want ErrTokenInvalid", err)
	}
	auth, err := s.AuthenticateToken(ctx, token)
	if err != nil {
		t.Fatalf("AuthenticateToken: %v", err)
	}
	if auth.Registration.ID != reg.ID || auth.Registration.Index != 300 || auth.Registration.Type != "proxy" {
		t.Fatalf("AuthenticateToken returned wrong node: %+v", auth.Registration)
	}
	if n := queryInt64(t, s, `SELECT last_used_at FROM node_tokens WHERE node_id=?`, reg.ID); n == 0 {
		t.Fatal("AuthenticateToken did not record last_used_at")
	}

	rotated := seedToken(t, s, reg.ID)
	if rotated == token {
		t.Fatal("IssueToken reused the previous token")
	}
	if _, err := s.AuthenticateToken(ctx, token); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("old token after rotation err = %v, want ErrTokenInvalid", err)
	}
	if _, err := s.AuthenticateToken(ctx, rotated); err != nil {
		t.Fatalf("rotated token invalid: %v", err)
	}

	if err := s.RevokeNode(ctx, reg.ID, ""); err != nil {
		t.Fatalf("RevokeNode: %v", err)
	}
	n, err := s.Node(ctx, reg.ID)
	if err != nil {
		t.Fatalf("Node after revoke: %v", err)
	}
	if n.RevokedAt == 0 {
		t.Fatal("RevokeNode did not set nodes.revoked_at")
	}
	if _, err := s.AuthenticateToken(ctx, rotated); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("AuthenticateToken after revoke err = %v, want ErrTokenInvalid", err)
	}
	if _, err := s.IssueToken(ctx, reg.ID); !errors.Is(err, ErrNodeRevoked) {
		t.Fatalf("IssueToken(revoked node) err = %v, want ErrNodeRevoked", err)
	}
}

func queryInt64String(t *testing.T, s *Store, query string, args ...any) string {
	t.Helper()
	var v string
	if err := s.db.QueryRow(query, args...).Scan(&v); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return v
}

func TestSetCertSerial(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	reg := testRegistration("proxy-300", 300, "proxy")
	seedNode(t, s, reg, "serial-1")
	if err := s.SetCertSerial(ctx, reg.ID, "serial-2"); err != nil {
		t.Fatalf("SetCertSerial: %v", err)
	}
	n, err := s.Node(ctx, reg.ID)
	if err != nil {
		t.Fatalf("Node: %v", err)
	}
	if n.CertSerial != "serial-2" {
		t.Fatalf("cert serial = %q, want serial-2", n.CertSerial)
	}

	if err := s.SetCertSerial(ctx, "missing", "serial-3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetCertSerial(missing) err = %v, want ErrNotFound", err)
	}
	if err := s.SetCertSerial(ctx, reg.ID, ""); err == nil {
		t.Fatal("SetCertSerial accepted an empty serial")
	}
}

func TestRevokeNode(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	reg := testRegistration("proxy-300", 300, "proxy")
	seedNode(t, s, reg, "serial-1")
	token := seedToken(t, s, reg.ID)

	if err := s.RevokeNode(ctx, reg.ID, "serial-1"); err != nil {
		t.Fatalf("RevokeNode: %v", err)
	}
	n, err := s.Node(ctx, reg.ID)
	if err != nil {
		t.Fatalf("Node after revoke: %v", err)
	}
	if n.RevokedAt == 0 {
		t.Fatal("RevokeNode did not set nodes.revoked_at")
	}
	if n := queryInt64(t, s, `SELECT revoked_at FROM node_tokens WHERE node_id=?`, reg.ID); n == 0 {
		t.Fatal("RevokeNode did not revoke the node token")
	}
	if _, err := s.AuthenticateToken(ctx, token); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("AuthenticateToken after RevokeNode err = %v, want ErrTokenInvalid", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM revocations WHERE serial=?`, "serial-1"); n != 1 {
		t.Fatalf("revocation rows for serial-1 = %d, want 1", n)
	}

	firstRevokedAt := n.RevokedAt
	if err := s.RevokeNode(ctx, reg.ID, "serial-1"); err != nil {
		t.Fatalf("second RevokeNode: %v", err)
	}
	n, err = s.Node(ctx, reg.ID)
	if err != nil {
		t.Fatalf("Node after second revoke: %v", err)
	}
	if n.RevokedAt != firstRevokedAt {
		t.Fatalf("second RevokeNode changed revoked_at: %d -> %d", firstRevokedAt, n.RevokedAt)
	}

	other := testRegistration("embed-200", 200, "embed")
	seedNode(t, s, other, "serial-2")
	otherToken := seedToken(t, s, other.ID)
	if err := s.RevokeNode(ctx, "", "orphan-serial"); err != nil {
		t.Fatalf("RevokeNode serial-only: %v", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM revocations WHERE serial=?`, "orphan-serial"); n != 1 {
		t.Fatalf("serial-only revocation rows = %d, want 1", n)
	}
	if _, err := s.AuthenticateToken(ctx, otherToken); err != nil {
		t.Fatalf("serial-only revocation affected an unrelated node: %v", err)
	}

	if err := s.RevokeNode(ctx, "missing", "serial-missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RevokeNode(missing) err = %v, want ErrNotFound", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM revocations WHERE serial=?`, "serial-missing"); n != 0 {
		t.Fatalf("failed RevokeNode wrote %d revocation rows, want 0", n)
	}
	if err := s.RevokeNode(ctx, "", ""); err == nil {
		t.Fatal("RevokeNode with no node id and no serial succeeded")
	}
}

func TestRevokeBySerial(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	a := testRegistration("proxy-300", 300, "proxy")
	b := testRegistration("embed-200", 200, "embed")
	seedNode(t, s, a, "serial-a")
	seedNode(t, s, b, "serial-b")
	tokenA := seedToken(t, s, a.ID)
	tokenB := seedToken(t, s, b.ID)

	nodeID, err := s.RevokeBySerial(ctx, "serial-a")
	if err != nil {
		t.Fatalf("RevokeBySerial: %v", err)
	}
	if nodeID != a.ID {
		t.Fatalf("RevokeBySerial returned %q, want %q", nodeID, a.ID)
	}
	na, err := s.Node(ctx, a.ID)
	if err != nil {
		t.Fatalf("Node(a): %v", err)
	}
	if na.RevokedAt == 0 {
		t.Fatal("RevokeBySerial did not set the matched node's revoked_at")
	}
	if n := queryInt64(t, s, `SELECT revoked_at FROM node_tokens WHERE node_id=?`, a.ID); n == 0 {
		t.Fatal("RevokeBySerial did not revoke the matched node's token")
	}
	if _, err := s.AuthenticateToken(ctx, tokenA); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("token of revoked node err = %v, want ErrTokenInvalid", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM revocations WHERE serial=?`, "serial-a"); n != 1 {
		t.Fatalf("revocation rows for serial-a = %d, want 1", n)
	}

	nb, err := s.Node(ctx, b.ID)
	if err != nil {
		t.Fatalf("Node(b): %v", err)
	}
	if nb.RevokedAt != 0 {
		t.Fatal("RevokeBySerial revoked an unrelated node")
	}
	if _, err := s.AuthenticateToken(ctx, tokenB); err != nil {
		t.Fatalf("RevokeBySerial invalidated an unrelated node's token: %v", err)
	}

	nodeID, err = s.RevokeBySerial(ctx, "unknown-serial")
	if err != nil {
		t.Fatalf("RevokeBySerial(unknown): %v", err)
	}
	if nodeID != "" {
		t.Fatalf("RevokeBySerial(unknown) returned node %q, want empty", nodeID)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM revocations WHERE serial=?`, "unknown-serial"); n != 1 {
		t.Fatalf("unknown serial revocation rows = %d, want 1", n)
	}
	serials, err := s.ListRevocations(ctx)
	if err != nil {
		t.Fatalf("ListRevocations: %v", err)
	}
	if len(serials) != 2 || serials[0] != "serial-a" || serials[1] != "unknown-serial" {
		t.Fatalf("ListRevocations = %v, want [serial-a unknown-serial]", serials)
	}

	if _, err := s.RevokeBySerial(ctx, ""); err == nil {
		t.Fatal("RevokeBySerial accepted an empty serial")
	}
}

func TestRevokeBySerialIsAtomic(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	reg := testRegistration("proxy-300", 300, "proxy")
	seedNode(t, s, reg, "serial-a")
	token := seedToken(t, s, reg.ID)

	if _, err := s.db.Exec(`CREATE TRIGGER fail_node_revoke BEFORE UPDATE ON nodes BEGIN SELECT RAISE(ABORT, 'injected revoke failure'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if _, err := s.RevokeBySerial(ctx, "serial-a"); err == nil {
		t.Fatal("RevokeBySerial succeeded despite injected node update failure")
	}
	if _, err := s.db.Exec(`DROP TRIGGER fail_node_revoke`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}

	n, err := s.Node(ctx, reg.ID)
	if err != nil {
		t.Fatalf("Node after rolled back revoke: %v", err)
	}
	if n.RevokedAt != 0 {
		t.Fatal("failed RevokeBySerial left nodes.revoked_at set")
	}
	if got := queryInt64(t, s, `SELECT revoked_at FROM node_tokens WHERE node_id=?`, reg.ID); got != 0 {
		t.Fatal("failed RevokeBySerial left node_tokens.revoked_at set")
	}
	if got := countRows(t, s, `SELECT COUNT(*) FROM revocations WHERE serial=?`, "serial-a"); got != 0 {
		t.Fatalf("failed RevokeBySerial left %d revocation rows, want 0", got)
	}
	if _, err := s.AuthenticateToken(ctx, token); err != nil {
		t.Fatalf("token invalid after rolled back revoke: %v", err)
	}

	// Without the injected failure the same revocation succeeds and is complete.
	nodeID, err := s.RevokeBySerial(ctx, "serial-a")
	if err != nil || nodeID != reg.ID {
		t.Fatalf("RevokeBySerial after rollback = %q, %v", nodeID, err)
	}
	if n, err := s.Node(ctx, reg.ID); err != nil || n.RevokedAt == 0 {
		t.Fatalf("completed RevokeBySerial node = %+v, %v", n, err)
	}
}

func TestConfigSetDeleteAndRevision(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	cfg, rev, err := s.Config(ctx)
	if err != nil || rev != 0 || len(cfg) != 0 {
		t.Fatalf("initial Config = %v, rev %d, err %v", cfg, rev, err)
	}
	if got, err := s.ConfigRevision(ctx); err != nil || got != 0 {
		t.Fatalf("initial ConfigRevision = %d, %v", got, err)
	}

	rev, err = s.SetConfig(ctx, "probe_interval_second", "30")
	if err != nil || rev != 1 {
		t.Fatalf("SetConfig = %d, %v, want 1", rev, err)
	}
	rev, err = s.SetConfig(ctx, "drain_default_second", "60")
	if err != nil || rev != 2 {
		t.Fatalf("SetConfig = %d, %v, want 2", rev, err)
	}
	// Re-setting the same value is still a write and advances the revision.
	rev, err = s.SetConfig(ctx, "probe_interval_second", "30")
	if err != nil || rev != 3 {
		t.Fatalf("same-value SetConfig = %d, %v, want 3", rev, err)
	}

	cfg, rev, err = s.Config(ctx)
	if err != nil {
		t.Fatalf("Config: %v", err)
	}
	if rev != 3 || cfg["probe_interval_second"] != "30" || cfg["drain_default_second"] != "60" || len(cfg) != 2 {
		t.Fatalf("Config = %v, rev %d", cfg, rev)
	}

	rev, err = s.DeleteConfig(ctx, "drain_default_second")
	if err != nil || rev != 4 {
		t.Fatalf("DeleteConfig = %d, %v, want 4", rev, err)
	}
	cfg, rev, err = s.Config(ctx)
	if err != nil {
		t.Fatalf("Config after delete: %v", err)
	}
	if rev != 4 || len(cfg) != 1 || cfg["probe_interval_second"] != "30" {
		t.Fatalf("Config after delete = %v, rev %d", cfg, rev)
	}
	if _, exists := cfg["drain_default_second"]; exists {
		t.Fatal("deleted config key still present")
	}

	rev, err = s.DeleteConfig(ctx, "missing")
	if err != nil || rev != 5 {
		t.Fatalf("DeleteConfig(missing) = %d, %v, want 5", rev, err)
	}
	if got, err := s.ConfigRevision(ctx); err != nil || got != 5 {
		t.Fatalf("ConfigRevision = %d, %v, want 5", got, err)
	}
}

func TestCommandsIdempotentAckAndOwnership(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	a := testRegistration("proxy-300", 300, "proxy")
	b := testRegistration("proxy-301", 301, "proxy")
	seedNode(t, s, a, "serial-a")
	seedNode(t, s, b, "serial-b")

	if _, err := s.CreateCommand(ctx, "missing", "drain", nil, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CreateCommand(missing) err = %v, want ErrNotFound", err)
	}

	c1, err := s.CreateCommand(ctx, a.ID, "drain",
		map[string]any{"grace_seconds": 30, "close_at": 1650, "exit_at": 1680}, 1700)
	if err != nil {
		t.Fatalf("CreateCommand: %v", err)
	}
	if c1.ID == "" || c1.NodeID != a.ID || c1.Seq != 1 || c1.Kind != "drain" ||
		c1.CreatedAt == 0 || c1.ExpiresAt != 1700 {
		t.Fatalf("CreateCommand = %+v", c1)
	}
	var params map[string]float64
	if err := json.Unmarshal(c1.Params, &params); err != nil ||
		params["grace_seconds"] != 30 || params["close_at"] != 1650 || params["exit_at"] != 1680 {
		t.Fatalf("params = %s, err %v", c1.Params, err)
	}
	c2, err := s.CreateCommand(ctx, a.ID, "undrain", map[string]any{}, 0)
	if err != nil {
		t.Fatalf("CreateCommand 2: %v", err)
	}
	if c2.Seq != 2 {
		t.Fatalf("second command seq = %d, want 2", c2.Seq)
	}
	cb, err := s.CreateCommand(ctx, b.ID, "drain", nil, 0)
	if err != nil {
		t.Fatalf("CreateCommand B: %v", err)
	}
	if cb.Seq != 1 {
		t.Fatalf("node B first command seq = %d, want 1", cb.Seq)
	}

	unacked, err := s.ListCommands(ctx, a.ID, true)
	if err != nil {
		t.Fatalf("ListCommands(unacked): %v", err)
	}
	if len(unacked) != 2 || unacked[0].ID != c1.ID || unacked[1].ID != c2.ID ||
		unacked[0].Seq != 1 || unacked[1].Seq != 2 {
		t.Fatalf("unacked commands = %+v", unacked)
	}
	for _, c := range unacked {
		if c.AckedAt != 0 {
			t.Fatalf("unacked command has acked_at: %+v", c)
		}
	}
	if list, err := s.ListCommands(ctx, b.ID, true); err != nil || len(list) != 1 || list[0].ID != cb.ID {
		t.Fatalf("node B unacked commands = %+v, %v", list, err)
	}

	// Another node cannot ack someone else's command.
	if err := s.AckCommand(ctx, b.ID, c1.ID, true, "stolen"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("AckCommand by non-owner err = %v, want ErrNotFound", err)
	}
	all, err := s.ListCommands(ctx, a.ID, false)
	if err != nil {
		t.Fatalf("ListCommands(all): %v", err)
	}
	if len(all) != 2 || all[0].AckedAt != 0 || all[0].OK || all[0].Result != "" {
		t.Fatalf("non-owner ack changed the command: %+v", all)
	}

	if err := s.AckCommand(ctx, a.ID, c1.ID, true, "applied"); err != nil {
		t.Fatalf("AckCommand: %v", err)
	}
	all, err = s.ListCommands(ctx, a.ID, false)
	if err != nil {
		t.Fatalf("ListCommands(all): %v", err)
	}
	if len(all) != 2 || !all[0].OK || all[0].Result != "applied" || all[0].AckedAt == 0 {
		t.Fatalf("acked command = %+v", all[0])
	}
	firstAck := all[0].AckedAt
	unacked, err = s.ListCommands(ctx, a.ID, true)
	if err != nil {
		t.Fatalf("ListCommands(unacked) after ack: %v", err)
	}
	if len(unacked) != 1 || unacked[0].ID != c2.ID {
		t.Fatalf("unacked after ack = %+v", unacked)
	}

	// Re-acking is idempotent and does not overwrite the first result.
	if err := s.AckCommand(ctx, a.ID, c1.ID, false, "changed"); err != nil {
		t.Fatalf("re-ack: %v", err)
	}
	all, _ = s.ListCommands(ctx, a.ID, false)
	if !all[0].OK || all[0].Result != "applied" || all[0].AckedAt != firstAck {
		t.Fatalf("re-ack changed the stored ack: %+v", all[0])
	}
	if err := s.AckCommand(ctx, b.ID, c1.ID, true, "late"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("non-owner re-ack err = %v, want ErrNotFound", err)
	}

	if err := s.AckCommand(ctx, a.ID, c2.ID, false, "failed"); err != nil {
		t.Fatalf("AckCommand(c2): %v", err)
	}
	unacked, err = s.ListCommands(ctx, a.ID, true)
	if err != nil || len(unacked) != 0 {
		t.Fatalf("unacked after all acked = %+v, %v", unacked, err)
	}
	all, _ = s.ListCommands(ctx, a.ID, false)
	if all[1].OK || all[1].Result != "failed" || all[1].AckedAt == 0 {
		t.Fatalf("failed ack = %+v", all[1])
	}

	if err := s.AckCommand(ctx, a.ID, "missing", true, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("AckCommand(missing) err = %v, want ErrNotFound", err)
	}
	if err := s.AckCommand(ctx, "missing", c1.ID, true, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("AckCommand(missing node) err = %v, want ErrNotFound", err)
	}

	c3, err := s.CreateCommand(ctx, a.ID, "drain", nil, 0)
	if err != nil {
		t.Fatalf("CreateCommand 3: %v", err)
	}
	if c3.Seq != 3 {
		t.Fatalf("seq after acks = %d, want 3", c3.Seq)
	}
}

func TestIngestTrafficDedupeAndAccumulation(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	a := testRegistration("proxy-300", 300, "proxy")
	b := testRegistration("proxy-301", 301, "proxy")
	seedNode(t, s, a, "serial-a")
	seedNode(t, s, b, "serial-b")

	r1 := TrafficRow{ID: "t-1", Bucket: 300, Direction: "in", FromNode: 200, ToNode: 300, Packets: 5, Bytes: 500}
	r2 := TrafficRow{ID: "t-2", Bucket: 300, Direction: "in", FromNode: 200, ToNode: 300, Packets: 3, Bytes: 300}
	r3 := TrafficRow{ID: "t-3", Bucket: 300, Direction: "out", FromNode: 300, ToNode: 200, Packets: 1, Bytes: 100}
	if err := s.IngestTraffic(ctx, a.ID, []TrafficRow{r1, r2, r3}); err != nil {
		t.Fatalf("IngestTraffic: %v", err)
	}
	rows, err := s.TrafficSince(ctx, 0)
	if err != nil {
		t.Fatalf("TrafficSince: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("traffic rows = %d, want 2 aggregated rows", len(rows))
	}
	if p, b := trafficTotals(rows, a.ID, 300, "in", 200, 300); p != 8 || b != 800 {
		t.Fatalf("in totals = %d/%d, want 8/800", p, b)
	}
	if p, b := trafficTotals(rows, a.ID, 300, "out", 300, 200); p != 1 || b != 100 {
		t.Fatalf("out totals = %d/%d, want 1/100", p, b)
	}

	// Replaying the same upload is a no-op.
	if err := s.IngestTraffic(ctx, a.ID, []TrafficRow{r1, r2, r3}); err != nil {
		t.Fatalf("replay IngestTraffic: %v", err)
	}
	rows, _ = s.TrafficSince(ctx, 0)
	if len(rows) != 2 {
		t.Fatalf("rows after replay = %d, want 2", len(rows))
	}
	if p, b := trafficTotals(rows, a.ID, 300, "in", 200, 300); p != 8 || b != 800 {
		t.Fatalf("in totals after replay = %d/%d, want 8/800", p, b)
	}

	// A new row id for the same key accumulates into the existing bucket.
	r4 := TrafficRow{ID: "t-4", Bucket: 300, Direction: "in", FromNode: 200, ToNode: 300, Packets: 2, Bytes: 200}
	if err := s.IngestTraffic(ctx, a.ID, []TrafficRow{r4}); err != nil {
		t.Fatalf("IngestTraffic(r4): %v", err)
	}
	rows, _ = s.TrafficSince(ctx, 0)
	if p, b := trafficTotals(rows, a.ID, 300, "in", 200, 300); p != 10 || b != 1000 {
		t.Fatalf("in totals after accumulation = %d/%d, want 10/1000", p, b)
	}

	// Dedupe is per node: the same row id from another node is accepted.
	if err := s.IngestTraffic(ctx, b.ID, []TrafficRow{r1}); err != nil {
		t.Fatalf("IngestTraffic other node: %v", err)
	}
	if err := s.IngestTraffic(ctx, b.ID, []TrafficRow{r1}); err != nil {
		t.Fatalf("replay IngestTraffic other node: %v", err)
	}
	rows, _ = s.TrafficSince(ctx, 0)
	if p, bBytes := trafficTotals(rows, b.ID, 300, "in", 200, 300); p != 5 || bBytes != 500 {
		t.Fatalf("other node totals = %d/%d, want 5/500", p, bBytes)
	}
	if p, bBytes := trafficTotals(rows, a.ID, 300, "in", 200, 300); p != 10 || bBytes != 1000 {
		t.Fatalf("original node totals changed by other node: %d/%d", p, bBytes)
	}

	// Since filtering and bucket persistence.
	rFuture := TrafficRow{ID: "t-future", Bucket: 600, Direction: "in", FromNode: 1, ToNode: 300, Packets: 9, Bytes: 90}
	if err := s.IngestTraffic(ctx, a.ID, []TrafficRow{rFuture}); err != nil {
		t.Fatalf("IngestTraffic future: %v", err)
	}
	filtered, err := s.TrafficSince(ctx, 301)
	if err != nil {
		t.Fatalf("TrafficSince(301): %v", err)
	}
	if len(filtered) != 1 || filtered[0].Bucket != 600 || filtered[0].ID != "" || filtered[0].NodeID != a.ID {
		t.Fatalf("TrafficSince(301) = %+v", filtered)
	}
	empty, err := s.TrafficSince(ctx, 1000)
	if err != nil || len(empty) != 0 {
		t.Fatalf("TrafficSince(1000) = %+v, %v", empty, err)
	}

	// A bad row rolls back the whole batch, including the earlier good row.
	badBatch := []TrafficRow{
		{ID: "t-rollback", Bucket: 300, Direction: "in", FromNode: 1, ToNode: 300, Packets: 1, Bytes: 1},
		{ID: "t-bad", Bucket: 0, Direction: "in", FromNode: 1, ToNode: 300},
	}
	if err := s.IngestTraffic(ctx, a.ID, badBatch); err == nil {
		t.Fatal("IngestTraffic accepted a zero bucket")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM stat_ingest WHERE node_id=? AND row_id=?`, a.ID, "t-rollback"); n != 0 {
		t.Fatal("failed traffic batch left its earlier row ingested")
	}
	for _, bad := range []TrafficRow{
		{ID: "", Bucket: 300, Direction: "in"},
		{ID: "t-zero", Bucket: 0, Direction: "in"},
		{ID: "t-dir", Bucket: 300, Direction: "sideways"},
	} {
		if err := s.IngestTraffic(ctx, a.ID, []TrafficRow{bad}); err == nil {
			t.Fatalf("IngestTraffic accepted invalid row %+v", bad)
		}
	}
}

func TestIngestSessionStatsDedupeAccumulationAndLifecycle(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	a := testRegistration("proxy-300", 300, "proxy")
	b := testRegistration("proxy-301", 301, "proxy")
	seedNode(t, s, a, "serial-a")
	seedNode(t, s, b, "serial-b")

	s1 := SessionStatRow{ID: "ss-1", Bucket: 300, Type: "session", Created: 2, Closed: 1, Packets: 5, Bytes: 100}
	s2 := SessionStatRow{ID: "ss-2", Bucket: 300, Type: "self", Packets: 3, Bytes: 30}
	s3 := SessionStatRow{ID: "ss-3", Bucket: 300, Type: "external", Packets: 4, Bytes: 40}
	if err := s.IngestSessionStats(ctx, a.ID, []SessionStatRow{s1, s2, s3}); err != nil {
		t.Fatalf("IngestSessionStats: %v", err)
	}
	rows, err := s.SessionStatsSince(ctx, 0)
	if err != nil {
		t.Fatalf("SessionStatsSince: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("session stat rows = %d, want 3", len(rows))
	}
	if c, cl, p, bw := sessionTotals(rows, a.ID, 300, "session"); c != 2 || cl != 1 || p != 5 || bw != 100 {
		t.Fatalf("session totals = %d/%d/%d/%d, want 2/1/5/100", c, cl, p, bw)
	}
	if c, cl, p, bw := sessionTotals(rows, a.ID, 300, "self"); c != 0 || cl != 0 || p != 3 || bw != 30 {
		t.Fatalf("self totals = %d/%d/%d/%d, want 0/0/3/30", c, cl, p, bw)
	}
	if c, cl, p, bw := sessionTotals(rows, a.ID, 300, "external"); c != 0 || cl != 0 || p != 4 || bw != 40 {
		t.Fatalf("external totals = %d/%d/%d/%d, want 0/0/4/40", c, cl, p, bw)
	}

	// Replaying the same upload is a no-op.
	if err := s.IngestSessionStats(ctx, a.ID, []SessionStatRow{s1, s2, s3}); err != nil {
		t.Fatalf("replay IngestSessionStats: %v", err)
	}
	rows, _ = s.SessionStatsSince(ctx, 0)
	if len(rows) != 3 {
		t.Fatalf("rows after replay = %d, want 3", len(rows))
	}
	if c, cl, p, bw := sessionTotals(rows, a.ID, 300, "session"); c != 2 || cl != 1 || p != 5 || bw != 100 {
		t.Fatalf("session totals after replay = %d/%d/%d/%d", c, cl, p, bw)
	}

	// New row ids accumulate every session counter, including created/closed.
	s4 := SessionStatRow{ID: "ss-4", Bucket: 300, Type: "session", Created: 1, Closed: 2, Packets: 1, Bytes: 10}
	s5 := SessionStatRow{ID: "ss-5", Bucket: 300, Type: "self", Packets: 1, Bytes: 10}
	if err := s.IngestSessionStats(ctx, a.ID, []SessionStatRow{s4, s5}); err != nil {
		t.Fatalf("IngestSessionStats(s4,s5): %v", err)
	}
	rows, _ = s.SessionStatsSince(ctx, 0)
	if c, cl, p, bw := sessionTotals(rows, a.ID, 300, "session"); c != 3 || cl != 3 || p != 6 || bw != 110 {
		t.Fatalf("session totals after accumulation = %d/%d/%d/%d, want 3/3/6/110", c, cl, p, bw)
	}
	if c, cl, p, bw := sessionTotals(rows, a.ID, 300, "self"); c != 0 || cl != 0 || p != 4 || bw != 40 {
		t.Fatalf("self totals after accumulation = %d/%d/%d/%d, want 0/0/4/40", c, cl, p, bw)
	}

	// Dedupe is per node.
	if err := s.IngestSessionStats(ctx, b.ID, []SessionStatRow{s1}); err != nil {
		t.Fatalf("IngestSessionStats other node: %v", err)
	}
	if err := s.IngestSessionStats(ctx, b.ID, []SessionStatRow{s1}); err != nil {
		t.Fatalf("replay IngestSessionStats other node: %v", err)
	}
	rows, _ = s.SessionStatsSince(ctx, 0)
	if c, cl, p, bw := sessionTotals(rows, b.ID, 300, "session"); c != 2 || cl != 1 || p != 5 || bw != 100 {
		t.Fatalf("other node session totals = %d/%d/%d/%d", c, cl, p, bw)
	}
	if c, cl, p, bw := sessionTotals(rows, a.ID, 300, "session"); c != 3 || cl != 3 || p != 6 || bw != 110 {
		t.Fatalf("original node totals changed by other node: %d/%d/%d/%d", c, cl, p, bw)
	}

	// Since filtering and bucket persistence.
	future := SessionStatRow{ID: "ss-future", Bucket: 600, Type: "session", Created: 9, Closed: 0, Packets: 1, Bytes: 1}
	if err := s.IngestSessionStats(ctx, a.ID, []SessionStatRow{future}); err != nil {
		t.Fatalf("IngestSessionStats future: %v", err)
	}
	filtered, err := s.SessionStatsSince(ctx, 301)
	if err != nil {
		t.Fatalf("SessionStatsSince(301): %v", err)
	}
	if len(filtered) != 1 || filtered[0].Bucket != 600 || filtered[0].Created != 9 || filtered[0].NodeID != a.ID {
		t.Fatalf("SessionStatsSince(301) = %+v", filtered)
	}

	// Unknown types and malformed rows are rejected, rolling back the batch.
	badBatch := []SessionStatRow{
		{ID: "ss-rollback", Bucket: 300, Type: "session", Created: 1},
		{ID: "ss-bogus", Bucket: 300, Type: "bogus", Packets: 1},
	}
	if err := s.IngestSessionStats(ctx, a.ID, badBatch); err == nil {
		t.Fatal("IngestSessionStats accepted an unknown type")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM stat_ingest WHERE node_id=? AND row_id=?`, a.ID, "ss-rollback"); n != 0 {
		t.Fatal("failed session batch left its earlier row ingested")
	}
	for _, bad := range []SessionStatRow{
		{ID: "", Bucket: 300, Type: "session"},
		{ID: "ss-zero", Bucket: 0, Type: "session"},
		{ID: "ss-notype", Bucket: 300},
		{ID: "ss-badtype", Bucket: 300, Type: "other"},
	} {
		if err := s.IngestSessionStats(ctx, a.ID, []SessionStatRow{bad}); err == nil {
			t.Fatalf("IngestSessionStats accepted invalid row %+v", bad)
		}
	}
}

func TestPruneKeepsDedupeAlignedWithStats(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	a := testRegistration("proxy-300", 300, "proxy")
	seedNode(t, s, a, "serial-a")

	tOld := TrafficRow{ID: "t-old", Bucket: 100, Direction: "in", FromNode: 1, ToNode: 300, Packets: 1, Bytes: 10}
	tNew := TrafficRow{ID: "t-new", Bucket: 200, Direction: "in", FromNode: 1, ToNode: 300, Packets: 2, Bytes: 20}
	sOld := SessionStatRow{ID: "s-old", Bucket: 100, Type: "session", Created: 1, Closed: 1, Packets: 1, Bytes: 10}
	sNew := SessionStatRow{ID: "s-new", Bucket: 200, Type: "session", Created: 2, Closed: 0, Packets: 2, Bytes: 20}
	if err := s.IngestTraffic(ctx, a.ID, []TrafficRow{tOld, tNew}); err != nil {
		t.Fatalf("IngestTraffic: %v", err)
	}
	if err := s.IngestSessionStats(ctx, a.ID, []SessionStatRow{sOld, sNew}); err != nil {
		t.Fatalf("IngestSessionStats: %v", err)
	}

	// Simulate an ingest record whose arrival time is already older than the
	// cutoff while its stat bucket is still inside the retention window. The
	// dedupe record must survive as long as that stat row does.
	if _, err := s.db.Exec(`UPDATE stat_ingest SET created_at=1 WHERE row_id IN ('t-new','s-new')`); err != nil {
		t.Fatalf("age stat_ingest rows: %v", err)
	}

	if err := s.Prune(ctx, 150); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	tr, err := s.TrafficSince(ctx, 0)
	if err != nil {
		t.Fatalf("TrafficSince: %v", err)
	}
	if len(tr) != 1 || tr[0].Bucket != 200 {
		t.Fatalf("traffic after prune = %+v, want only bucket 200", tr)
	}
	if p, b := trafficTotals(tr, a.ID, 200, "in", 1, 300); p != 2 || b != 20 {
		t.Fatalf("retained traffic = %d/%d, want 2/20", p, b)
	}
	ss, err := s.SessionStatsSince(ctx, 0)
	if err != nil {
		t.Fatalf("SessionStatsSince: %v", err)
	}
	if len(ss) != 1 || ss[0].Bucket != 200 {
		t.Fatalf("session stats after prune = %+v, want only bucket 200", ss)
	}
	if c, cl, p, b := sessionTotals(ss, a.ID, 200, "session"); c != 2 || cl != 0 || p != 2 || b != 20 {
		t.Fatalf("retained session stats = %d/%d/%d/%d, want 2/0/2/20", c, cl, p, b)
	}

	if n := countRows(t, s, `SELECT COUNT(*) FROM stat_ingest WHERE node_id=? AND row_id IN ('t-old','s-old')`, a.ID); n != 0 {
		t.Fatalf("old dedupe rows = %d, want 0", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM stat_ingest WHERE node_id=? AND row_id IN ('t-new','s-new')`, a.ID); n != 2 {
		t.Fatalf("retained dedupe rows = %d, want 2", n)
	}

	// Re-uploading retained rows must not double count after pruning.
	if err := s.IngestTraffic(ctx, a.ID, []TrafficRow{tNew}); err != nil {
		t.Fatalf("replay retained traffic: %v", err)
	}
	if err := s.IngestSessionStats(ctx, a.ID, []SessionStatRow{sNew}); err != nil {
		t.Fatalf("replay retained session stats: %v", err)
	}
	tr, _ = s.TrafficSince(ctx, 0)
	if p, b := trafficTotals(tr, a.ID, 200, "in", 1, 300); p != 2 || b != 20 {
		t.Fatalf("replayed traffic accumulated: %d/%d, want 2/20", p, b)
	}
	ss, _ = s.SessionStatsSince(ctx, 0)
	if c, cl, p, b := sessionTotals(ss, a.ID, 200, "session"); c != 2 || cl != 0 || p != 2 || b != 20 {
		t.Fatalf("replayed session stats accumulated: %d/%d/%d/%d, want 2/0/2/20", c, cl, p, b)
	}

	// Dedupe and stats share the same bucket-based retention: an old row may be
	// re-ingested after both were pruned, and the next prune removes it again.
	if err := s.IngestTraffic(ctx, a.ID, []TrafficRow{tOld}); err != nil {
		t.Fatalf("re-ingest old traffic: %v", err)
	}
	tr, _ = s.TrafficSince(ctx, 0)
	if p, _ := trafficTotals(tr, a.ID, 100, "in", 1, 300); p != 1 {
		t.Fatalf("re-ingested old traffic packets = %d, want 1", p)
	}
	if err := s.Prune(ctx, 150); err != nil {
		t.Fatalf("second Prune: %v", err)
	}
	tr, _ = s.TrafficSince(ctx, 0)
	if len(tr) != 1 || tr[0].Bucket != 200 {
		t.Fatalf("traffic after second prune = %+v, want only bucket 200", tr)
	}

	// Bucket equal to the cutoff is retained (strictly older is pruned).
	boundary := TrafficRow{ID: "t-boundary", Bucket: 150, Direction: "in", FromNode: 1, ToNode: 300, Packets: 3, Bytes: 30}
	if err := s.IngestTraffic(ctx, a.ID, []TrafficRow{boundary}); err != nil {
		t.Fatalf("IngestTraffic boundary: %v", err)
	}
	if err := s.Prune(ctx, 150); err != nil {
		t.Fatalf("boundary Prune: %v", err)
	}
	tr, _ = s.TrafficSince(ctx, 0)
	if p, _ := trafficTotals(tr, a.ID, 150, "in", 1, 300); p != 3 {
		t.Fatalf("bucket at cutoff was pruned with packets=%d, want 3", p)
	}
}

func TestPruneIsAtomic(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	a := testRegistration("proxy-300", 300, "proxy")
	seedNode(t, s, a, "serial-a")
	if err := s.IngestTraffic(ctx, a.ID, []TrafficRow{
		{ID: "t-old", Bucket: 100, Direction: "in", FromNode: 1, ToNode: 300, Packets: 1, Bytes: 10},
	}); err != nil {
		t.Fatalf("IngestTraffic: %v", err)
	}
	if err := s.IngestSessionStats(ctx, a.ID, []SessionStatRow{
		{ID: "s-old", Bucket: 100, Type: "session", Created: 1, Closed: 1, Packets: 1, Bytes: 10},
	}); err != nil {
		t.Fatalf("IngestSessionStats: %v", err)
	}

	if _, err := s.db.Exec(`CREATE TRIGGER fail_prune BEFORE DELETE ON session_stats BEGIN SELECT RAISE(ABORT, 'injected prune failure'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if err := s.Prune(ctx, 150); err == nil {
		t.Fatal("Prune succeeded despite injected delete failure")
	}
	if _, err := s.db.Exec(`DROP TRIGGER fail_prune`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}

	tr, err := s.TrafficSince(ctx, 0)
	if err != nil || len(tr) != 1 || tr[0].Bucket != 100 {
		t.Fatalf("failed Prune rolled back traffic delete? rows=%+v err=%v", tr, err)
	}
	ss, err := s.SessionStatsSince(ctx, 0)
	if err != nil || len(ss) != 1 {
		t.Fatalf("failed Prune rolled back session delete? rows=%+v err=%v", ss, err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM stat_ingest WHERE node_id=? AND row_id IN ('t-old','s-old')`, a.ID); n != 2 {
		t.Fatalf("failed Prune left %d dedupe rows, want 2", n)
	}

	if err := s.Prune(ctx, 150); err != nil {
		t.Fatalf("Prune after rollback: %v", err)
	}
	if tr, _ := s.TrafficSince(ctx, 0); len(tr) != 0 {
		t.Fatalf("traffic after successful prune = %+v", tr)
	}
	if ss, _ := s.SessionStatsSince(ctx, 0); len(ss) != 0 {
		t.Fatalf("session stats after successful prune = %+v", ss)
	}
}

func TestJoinTokensOneTime(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	expires := time.Now().Add(time.Hour).Unix()
	if err := s.SaveJoinToken(ctx, "jti-1", "embed-200", expires); err != nil {
		t.Fatalf("SaveJoinToken: %v", err)
	}
	if err := s.ConsumeJoinToken(ctx, "jti-1", "wrong-node"); err == nil {
		t.Fatal("join token consumed by a different node")
	}
	if err := s.ConsumeJoinToken(ctx, "jti-1", "embed-200"); err != nil {
		t.Fatalf("ConsumeJoinToken: %v", err)
	}
	if err := s.ConsumeJoinToken(ctx, "jti-1", "embed-200"); err == nil {
		t.Fatal("join token consumed twice")
	}
	// Re-saving an already used JTI must not reset its one-time state.
	if err := s.SaveJoinToken(ctx, "jti-1", "embed-200", expires+60); err != nil {
		t.Fatalf("SaveJoinToken used: %v", err)
	}
	if err := s.ConsumeJoinToken(ctx, "jti-1", "embed-200"); err == nil {
		t.Fatal("re-saving a used join token made it usable again")
	}

	if err := s.SaveJoinToken(ctx, "jti-expired", "embed-200", time.Now().Add(-time.Second).Unix()); err != nil {
		t.Fatalf("SaveJoinToken expired: %v", err)
	}
	if err := s.ConsumeJoinToken(ctx, "jti-expired", "embed-200"); err == nil {
		t.Fatal("expired join token was consumed")
	}
	if err := s.ConsumeJoinToken(ctx, "missing-jti", "embed-200"); err == nil {
		t.Fatal("missing join token was consumed")
	}

	// Saving the same JTI for another node does not change its owner.
	if err := s.SaveJoinToken(ctx, "jti-3", "node-a", expires); err != nil {
		t.Fatalf("SaveJoinToken jti-3: %v", err)
	}
	if err := s.SaveJoinToken(ctx, "jti-3", "node-b", expires); err != nil {
		t.Fatalf("SaveJoinToken duplicate: %v", err)
	}
	if err := s.ConsumeJoinToken(ctx, "jti-3", "node-b"); err == nil {
		t.Fatal("duplicate save changed join token ownership")
	}
	if err := s.ConsumeJoinToken(ctx, "jti-3", "node-a"); err != nil {
		t.Fatalf("ConsumeJoinToken(owner): %v", err)
	}

	if err := s.SaveJoinToken(ctx, "", "node-a", expires); err == nil {
		t.Fatal("SaveJoinToken accepted an empty JTI hash")
	}
}

func TestRenewCertSerialRejectsRevokedSerialsAndNodes(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	reg := testRegistration("proxy-350", 350, "proxy")
	seedNode(t, s, reg, "initial-serial")
	token := seedToken(t, s, reg.ID)

	if err := s.RenewCertSerial(ctx, "missing", "initial-serial", "new-serial"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RenewCertSerial(missing node) err = %v, want ErrNotFound", err)
	}
	if err := s.RenewCertSerial(ctx, "", "initial-serial", "new-serial"); err == nil {
		t.Fatal("RenewCertSerial accepted an empty node id")
	}
	if err := s.RenewCertSerial(ctx, reg.ID, "initial-serial", ""); err == nil {
		t.Fatal("RenewCertSerial accepted an empty serial")
	}
	if err := s.SetCertSerial(ctx, "missing", "new-serial"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetCertSerial(missing node) err = %v, want ErrNotFound", err)
	}

	if err := s.RevokeNode(ctx, "", "blocked-new-serial"); err != nil {
		t.Fatalf("RevokeNode(serial-only): %v", err)
	}
	if err := s.RenewCertSerial(ctx, reg.ID, "initial-serial", "blocked-new-serial"); !errors.Is(err, ErrSerialRevoked) {
		t.Fatalf("RenewCertSerial(revoked new serial) err = %v, want ErrSerialRevoked", err)
	}
	if err := s.SetCertSerial(ctx, reg.ID, "blocked-new-serial"); !errors.Is(err, ErrSerialRevoked) {
		t.Fatalf("SetCertSerial(revoked new serial) err = %v, want ErrSerialRevoked", err)
	}
	if n, err := s.Node(ctx, reg.ID); err != nil || n.CertSerial != "initial-serial" {
		t.Fatalf("rejected renewal changed serial: %+v, %v", n, err)
	}
	if _, err := s.AuthenticateToken(ctx, token); err != nil {
		t.Fatalf("rejected renewal invalidated token: %v", err)
	}

	// The node's current serial being revoked must also block renewal even if
	// the requested new serial is itself clean.
	if err := s.RevokeNode(ctx, "", "initial-serial"); err != nil {
		t.Fatalf("RevokeNode(current serial): %v", err)
	}
	if err := s.RenewCertSerial(ctx, reg.ID, "initial-serial", "fresh-serial"); !errors.Is(err, ErrSerialRevoked) {
		t.Fatalf("RenewCertSerial(old revoked serial) err = %v, want ErrSerialRevoked", err)
	}
	if n, err := s.Node(ctx, reg.ID); err != nil || n.CertSerial != "initial-serial" {
		t.Fatalf("renewal after old serial revocation changed serial: %+v, %v", n, err)
	}

	// A revoked node cannot be renewed even when the new serial is clean.
	other := testRegistration("embed-350", 360, "embed")
	seedNode(t, s, other, "other-1")
	otherToken := seedToken(t, s, other.ID)
	if err := s.RevokeNode(ctx, other.ID, ""); err != nil {
		t.Fatalf("RevokeNode(other): %v", err)
	}
	if err := s.RenewCertSerial(ctx, other.ID, "other-1", "other-2"); !errors.Is(err, ErrNodeRevoked) {
		t.Fatalf("RenewCertSerial(revoked node) err = %v, want ErrNodeRevoked", err)
	}
	if err := s.SetCertSerial(ctx, other.ID, "other-2"); !errors.Is(err, ErrNodeRevoked) {
		t.Fatalf("SetCertSerial(revoked node) err = %v, want ErrNodeRevoked", err)
	}
	n, err := s.Node(ctx, other.ID)
	if err != nil {
		t.Fatalf("Node(other): %v", err)
	}
	if n.CertSerial != "other-1" {
		t.Fatalf("revoked node serial = %q, want other-1", n.CertSerial)
	}
	if _, err := s.AuthenticateToken(ctx, otherToken); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("AuthenticateToken(revoked node) err = %v, want ErrTokenInvalid", err)
	}
}

func TestRenewThenRevokeByNewSerial(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	reg := testRegistration("proxy-351", 351, "proxy")
	seedNode(t, s, reg, "serial-old")
	token := seedToken(t, s, reg.ID)

	if err := s.RenewCertSerial(ctx, reg.ID, "serial-old", "serial-new"); err != nil {
		t.Fatalf("RenewCertSerial: %v", err)
	}
	n, err := s.Node(ctx, reg.ID)
	if err != nil {
		t.Fatalf("Node after renew: %v", err)
	}
	if n.CertSerial != "serial-new" {
		t.Fatalf("cert serial after renew = %q, want serial-new", n.CertSerial)
	}
	if _, err := s.AuthenticateToken(ctx, token); err != nil {
		t.Fatalf("renewal invalidated the control token: %v", err)
	}
	if got := countRows(t, s, `SELECT COUNT(*) FROM revocations WHERE serial=?`, "serial-old"); got != 0 {
		t.Fatalf("renewal recorded %d revocations for the old serial, want 0", got)
	}

	// Revocation compares against the current serial: revoking the old serial
	// after renewal must not find or disable the node.
	id, err := s.RevokeBySerial(ctx, "serial-old")
	if err != nil || id != "" {
		t.Fatalf("RevokeBySerial(old serial after renew) = %q, %v; want no node", id, err)
	}
	if got := countRows(t, s, `SELECT COUNT(*) FROM revocations WHERE serial=?`, "serial-old"); got != 1 {
		t.Fatalf("old-serial revocation rows = %d, want 1", got)
	}
	n, err = s.Node(ctx, reg.ID)
	if err != nil {
		t.Fatalf("Node after old-serial revoke: %v", err)
	}
	if n.RevokedAt != 0 {
		t.Fatal("revoking the old serial after renewal revoked the node")
	}
	if _, err := s.AuthenticateToken(ctx, token); err != nil {
		t.Fatalf("revoking the old serial after renewal invalidated the token: %v", err)
	}

	// Revoking the renewed serial finds the node, revokes it and its token, and
	// a later renewal is rejected.
	id, err = s.RevokeBySerial(ctx, "serial-new")
	if err != nil || id != reg.ID {
		t.Fatalf("RevokeBySerial(new serial) = %q, %v; want %q", id, err, reg.ID)
	}
	n, err = s.Node(ctx, reg.ID)
	if err != nil {
		t.Fatalf("Node after new-serial revoke: %v", err)
	}
	if n.RevokedAt == 0 {
		t.Fatal("RevokeBySerial(new serial) did not set nodes.revoked_at")
	}
	if got := queryInt64(t, s, `SELECT revoked_at FROM node_tokens WHERE node_id=?`, reg.ID); got == 0 {
		t.Fatal("RevokeBySerial(new serial) did not revoke the node token")
	}
	if _, err := s.AuthenticateToken(ctx, token); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("AuthenticateToken after new-serial revoke err = %v, want ErrTokenInvalid", err)
	}
	if err := s.RenewCertSerial(ctx, reg.ID, "serial-new", "serial-later"); !errors.Is(err, ErrNodeRevoked) {
		t.Fatalf("RenewCertSerial after revoke err = %v, want ErrNodeRevoked", err)
	}
	firstRevokedAt := n.RevokedAt
	if id, err := s.RevokeBySerial(ctx, "serial-new"); err != nil || id != reg.ID {
		t.Fatalf("repeat RevokeBySerial(new serial) = %q, %v; want %q", id, err, reg.ID)
	}
	if n, err := s.Node(ctx, reg.ID); err != nil || n.RevokedAt != firstRevokedAt {
		t.Fatalf("repeat revoke changed revoked_at: %+v, %v", n, err)
	}
}

func TestRenewCertSerialIsAtomic(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	reg := testRegistration("proxy-352", 352, "proxy")
	seedNode(t, s, reg, "serial-before")
	token := seedToken(t, s, reg.ID)

	if _, err := s.db.Exec(`CREATE TRIGGER fail_renew BEFORE UPDATE ON nodes BEGIN SELECT RAISE(ABORT, 'injected renew failure'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if err := s.RenewCertSerial(ctx, reg.ID, "serial-before", "serial-during-failure"); err == nil {
		t.Fatal("RenewCertSerial succeeded despite injected update failure")
	}
	if _, err := s.db.Exec(`DROP TRIGGER fail_renew`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	n, err := s.Node(ctx, reg.ID)
	if err != nil {
		t.Fatalf("Node after rolled back renew: %v", err)
	}
	if n.CertSerial != "serial-before" {
		t.Fatalf("failed renewal changed cert serial to %q", n.CertSerial)
	}
	if n.RevokedAt != 0 {
		t.Fatal("failed renewal revoked the node")
	}
	if _, err := s.AuthenticateToken(ctx, token); err != nil {
		t.Fatalf("failed renewal invalidated the token: %v", err)
	}

	// The same renewal succeeds once the failure is removed.
	if err := s.RenewCertSerial(ctx, reg.ID, "serial-before", "serial-after"); err != nil {
		t.Fatalf("RenewCertSerial after rollback: %v", err)
	}
	if n, err := s.Node(ctx, reg.ID); err != nil || n.CertSerial != "serial-after" {
		t.Fatalf("successful renewal node = %+v, %v", n, err)
	}
}

func TestRenewCertSerialRejectsStaleOldSerial(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	reg := testRegistration("proxy-353", 353, "proxy")
	seedNode(t, s, reg, "serial-old")
	token := seedToken(t, s, reg.ID)

	if err := s.RenewCertSerial(ctx, reg.ID, "", "serial-new"); err == nil {
		t.Fatal("RenewCertSerial accepted an empty old serial")
	}
	if err := s.RenewCertSerial(ctx, reg.ID, "wrong-old", "serial-new"); !errors.Is(err, ErrSerialMismatch) {
		t.Fatalf("RenewCertSerial(wrong old serial) err = %v, want ErrSerialMismatch", err)
	}
	if n, err := s.Node(ctx, reg.ID); err != nil || n.CertSerial != "serial-old" {
		t.Fatalf("renewal with wrong old serial changed the node: %+v, %v", n, err)
	}
	if _, err := s.AuthenticateToken(ctx, token); err != nil {
		t.Fatalf("renewal with wrong old serial invalidated the token: %v", err)
	}

	if err := s.RenewCertSerial(ctx, reg.ID, "serial-old", "serial-new"); err != nil {
		t.Fatalf("RenewCertSerial: %v", err)
	}
	if err := s.RenewCertSerial(ctx, reg.ID, "serial-old", "serial-later"); !errors.Is(err, ErrSerialMismatch) {
		t.Fatalf("RenewCertSerial(reused old serial) err = %v, want ErrSerialMismatch", err)
	}
	if n, err := s.Node(ctx, reg.ID); err != nil || n.CertSerial != "serial-new" {
		t.Fatalf("stale renewal changed the node: %+v, %v", n, err)
	}
	if _, err := s.AuthenticateToken(ctx, token); err != nil {
		t.Fatalf("stale renewal invalidated the token: %v", err)
	}
}
