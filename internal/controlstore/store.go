// Package controlstore is the single-instance manager's durable control plane
// store. SQLite is authoritative; it never contains node-local caches.
package controlstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

var (
	ErrNodeClaimed    = errors.New("node id is claimed by a different index or type")
	ErrNotFound       = errors.New("not found")
	ErrTokenInvalid   = errors.New("invalid control token")
	ErrNodeRevoked    = errors.New("node is revoked")
	ErrSerialRevoked  = errors.New("certificate serial is revoked")
	ErrSerialMismatch = errors.New("certificate serial does not match the node's current serial")
	ErrJoinToken      = errors.New("join token already used or expired")
)

// Store is a SQLite control-plane store. All mutating operations are
// serialized so command sequence allocation and revoke jobs are deterministic.
type Store struct {
	db *sql.DB
	mu sync.Mutex
}

type Node struct {
	Registration model.NodeRegistration
	CertSerial   string
	CreatedAt    int64
	UpdatedAt    int64
	RevokedAt    int64
}

type Command struct {
	ID        string          `json:"id"`
	NodeID    string          `json:"node_id,omitempty"`
	Seq       int64           `json:"seq"`
	Kind      string          `json:"kind"`
	Params    json.RawMessage `json:"params"`
	CreatedAt int64           `json:"created_at"`
	AckedAt   int64           `json:"acked_at,omitempty"`
	Result    string          `json:"result,omitempty"`
	OK        bool            `json:"ok,omitempty"`
	ExpiresAt int64           `json:"expires_at,omitempty"`
}

type TrafficRow struct {
	ID        string `json:"id"`
	Bucket    int64  `json:"bucket"`
	Direction string `json:"direction"`
	FromNode  uint32 `json:"from_node"`
	ToNode    uint32 `json:"to_node"`
	Packets   uint64 `json:"packets"`
	Bytes     uint64 `json:"bytes"`
}

type SessionStatRow struct {
	ID      string `json:"id"`
	Bucket  int64  `json:"bucket"`
	Type    string `json:"type"`
	Created uint64 `json:"created"`
	Closed  uint64 `json:"closed"`
	Packets uint64 `json:"packets"`
	Bytes   uint64 `json:"bytes"`
}

// TrafficDelta is a row returned by traffic queries, including owner node.
type TrafficDelta struct {
	NodeID string `json:"node_id"`
	TrafficRow
}

// SessionStatDelta is a row returned by session-stat queries.
type SessionStatDelta struct {
	NodeID string `json:"node_id"`
	SessionStatRow
}

func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("control db path is required")
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON;`); err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS nodes (
			id TEXT PRIMARY KEY,
			idx INTEGER NOT NULL UNIQUE,
			type TEXT NOT NULL,
			registration TEXT NOT NULL,
			cert_serial TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			revoked_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS node_tokens (
			node_id TEXT PRIMARY KEY,
			token_hash TEXT NOT NULL UNIQUE,
			issued_at INTEGER NOT NULL,
			last_used_at INTEGER NOT NULL DEFAULT 0,
			revoked_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS config (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS commands (
			id TEXT PRIMARY KEY,
			node_id TEXT NOT NULL,
			seq INTEGER NOT NULL,
			kind TEXT NOT NULL,
			params TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			acked_at INTEGER NOT NULL DEFAULT 0,
			result TEXT NOT NULL DEFAULT '',
			ok INTEGER NOT NULL DEFAULT 0,
			expires_at INTEGER NOT NULL DEFAULT 0,
			UNIQUE(node_id, seq)
		)`,
		`CREATE TABLE IF NOT EXISTS traffic (
			node_id TEXT NOT NULL,
			bucket INTEGER NOT NULL,
			direction TEXT NOT NULL,
			from_node INTEGER NOT NULL,
			to_node INTEGER NOT NULL,
			packets INTEGER NOT NULL,
			bytes INTEGER NOT NULL,
			PRIMARY KEY(node_id, bucket, direction, from_node, to_node)
		)`,
		`CREATE TABLE IF NOT EXISTS session_stats (
			node_id TEXT NOT NULL,
			bucket INTEGER NOT NULL,
			type TEXT NOT NULL,
			created INTEGER NOT NULL,
			closed INTEGER NOT NULL,
			packets INTEGER NOT NULL,
			bytes INTEGER NOT NULL,
			PRIMARY KEY(node_id, bucket, type)
		)`,
		`CREATE TABLE IF NOT EXISTS stat_ingest (
			node_id TEXT NOT NULL,
			row_id TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			bucket INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY(node_id, row_id)
		)`,
		`CREATE TABLE IF NOT EXISTS join_tokens (
			jti_hash TEXT PRIMARY KEY,
			node_id TEXT NOT NULL,
			expires_at INTEGER NOT NULL,
			used_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS revocations (
			serial TEXT PRIMARY KEY,
			revoked_at INTEGER NOT NULL
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	// stat_ingest.bucket aligns dedupe retention with the stat bucket
	// retention. Databases created before this column existed get it added in
	// place; their old rows keep bucket=0 and fall back to created_at in Prune.
	hasBucket, err := s.hasColumn("stat_ingest", "bucket")
	if err != nil {
		return fmt.Errorf("migrate stat_ingest: %w", err)
	}
	if !hasBucket {
		if _, err := s.db.Exec(`ALTER TABLE stat_ingest ADD COLUMN bucket INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("migrate stat_ingest.bucket: %w", err)
		}
	}
	return nil
}

func (s *Store) hasColumn(table, column string) (bool, error) {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) UpsertNode(ctx context.Context, reg model.NodeRegistration, certSerial string) error {
	if reg.ID == "" || reg.Index == 0 || reg.Type == "" {
		return errors.New("node id, index and type are required")
	}
	if err := reg.NormalizeCatalog(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := upsertNodeTx(ctx, tx, reg, certSerial); err != nil {
		return err
	}
	return tx.Commit()
}

func upsertNodeTx(ctx context.Context, tx *sql.Tx, reg model.NodeRegistration, certSerial string) error {
	b, err := json.Marshal(reg)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	var oldIdx uint32
	var oldType, oldSerial string
	err = tx.QueryRowContext(ctx, `SELECT idx, type, cert_serial FROM nodes WHERE id=?`, reg.ID).Scan(&oldIdx, &oldType, &oldSerial)
	switch {
	case err == nil:
		if oldIdx != reg.Index || oldType != reg.Type {
			return ErrNodeClaimed
		}
		if certSerial == "" {
			certSerial = oldSerial
		}
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET registration=?, cert_serial=?, updated_at=?, revoked_at=0 WHERE id=?`, string(b), certSerial, now, reg.ID); err != nil {
			return err
		}
	case errors.Is(err, sql.ErrNoRows):
		var owner string
		err = tx.QueryRowContext(ctx, `SELECT id FROM nodes WHERE idx=?`, reg.Index).Scan(&owner)
		if err == nil {
			return ErrNodeClaimed
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO nodes(id,idx,type,registration,cert_serial,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`, reg.ID, reg.Index, reg.Type, string(b), certSerial, now, now); err != nil {
			return err
		}
	default:
		return err
	}
	return nil
}

// JoinNode registers a node atomically. For a new embed node with Index == 0,
// it allocates the smallest free embed index in 1..299. Re-joining an existing
// name/type reuses its bound index; a conflicting explicit index is rejected.
func (s *Store) JoinNode(ctx context.Context, reg model.NodeRegistration, certSerial string) (model.NodeRegistration, error) {
	return s.joinNode(ctx, "", reg, certSerial)
}

// JoinNodeWithToken consumes a join-token JTI and registers the node in the
// same SQLite transaction, so a failed allocation does not burn the token.
func (s *Store) JoinNodeWithToken(ctx context.Context, jtiHash string, reg model.NodeRegistration, certSerial string) (model.NodeRegistration, error) {
	if jtiHash == "" {
		return reg, errors.New("join token jti hash is required")
	}
	return s.joinNode(ctx, jtiHash, reg, certSerial)
}

func (s *Store) joinNode(ctx context.Context, jtiHash string, reg model.NodeRegistration, certSerial string) (model.NodeRegistration, error) {
	if reg.ID == "" || reg.Type == "" {
		return reg, errors.New("node id and type are required")
	}
	if err := reg.NormalizeCatalog(); err != nil {
		return reg, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return reg, err
	}
	defer tx.Rollback()
	if jtiHash != "" {
		now := time.Now().Unix()
		res, err := tx.ExecContext(ctx, `UPDATE join_tokens SET used_at=? WHERE jti_hash=? AND node_id=? AND used_at=0 AND expires_at>?`, now, jtiHash, reg.ID, now)
		if err != nil {
			return reg, err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return reg, ErrJoinToken
		}
	}
	var existingIdx uint32
	var existingType string
	err = tx.QueryRowContext(ctx, `SELECT idx, type FROM nodes WHERE id=?`, reg.ID).Scan(&existingIdx, &existingType)
	switch {
	case err == nil:
		if existingType != reg.Type || (reg.Index != 0 && reg.Index != existingIdx) {
			return reg, ErrNodeClaimed
		}
		reg.Index = existingIdx
	case errors.Is(err, sql.ErrNoRows):
		if reg.Index == 0 {
			if reg.Type != "embed" {
				return reg, errors.New("index is required for non-embed nodes")
			}
			used := make(map[uint32]bool)
			rows, qerr := tx.QueryContext(ctx, `SELECT idx FROM nodes WHERE type='embed'`)
			if qerr != nil {
				return reg, qerr
			}
			for rows.Next() {
				var idx uint32
				if scanErr := rows.Scan(&idx); scanErr != nil {
					rows.Close()
					return reg, scanErr
				}
				used[idx] = true
			}
			if scanErr := rows.Err(); scanErr != nil {
				rows.Close()
				return reg, scanErr
			}
			rows.Close()
			var chosen uint32
			for idx := uint32(1); idx <= 299; idx++ {
				if !used[idx] {
					chosen = idx
					break
				}
			}
			if chosen == 0 {
				return reg, errors.New("embed node id range is exhausted")
			}
			reg.Index = chosen
		} else {
			var owner string
			oerr := tx.QueryRowContext(ctx, `SELECT id FROM nodes WHERE idx=?`, reg.Index).Scan(&owner)
			if oerr == nil {
				return reg, ErrNodeClaimed
			}
			if !errors.Is(oerr, sql.ErrNoRows) {
				return reg, oerr
			}
		}
	default:
		return reg, err
	}
	// SQLite keeps only the durable identity record. Live registration data
	// (addresses, tags, presence) is written to Redis on each node sync.
	stored := model.NodeRegistration{ID: reg.ID, Index: reg.Index, Type: reg.Type}
	if err := upsertNodeTx(ctx, tx, stored, certSerial); err != nil {
		return reg, err
	}
	if err := tx.Commit(); err != nil {
		return reg, err
	}
	return reg, nil
}

func scanNode(sc interface{ Scan(...any) error }) (Node, error) {
	var n Node
	var raw string
	err := sc.Scan(&n.Registration.ID, &n.Registration.Index, &n.Registration.Type, &raw, &n.CertSerial, &n.CreatedAt, &n.UpdatedAt, &n.RevokedAt)
	if err != nil {
		return Node{}, err
	}
	if err := json.Unmarshal([]byte(raw), &n.Registration); err != nil {
		return Node{}, err
	}
	return n, nil
}

func (s *Store) Node(ctx context.Context, id string) (Node, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,idx,type,registration,cert_serial,created_at,updated_at,revoked_at FROM nodes WHERE id=?`, id)
	n, err := scanNode(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Node{}, ErrNotFound
	}
	return n, err
}

func (s *Store) NodeByIndex(ctx context.Context, idx uint32) (Node, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,idx,type,registration,cert_serial,created_at,updated_at,revoked_at FROM nodes WHERE idx=?`, idx)
	n, err := scanNode(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Node{}, ErrNotFound
	}
	return n, err
}

func (s *Store) Nodes(ctx context.Context) ([]Node, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,idx,type,registration,cert_serial,created_at,updated_at,revoked_at FROM nodes ORDER BY idx`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Node
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) SetCertSerial(ctx context.Context, nodeID, serial string) error {
	return s.renewCertSerial(ctx, nodeID, "", serial, false)
}

// RenewCertSerial atomically moves a live node from oldSerial to newSerial.
// The supplied oldSerial must equal the node's current certificate serial, so
// a renewal racing with another renewal or revocation cannot apply stale
// state. Renewal takes the same store lock as RevokeBySerial/RevokeNode and
// performs all checks plus the update in one transaction, so a concurrent
// revoke either rejects this renewal or observes the new serial. Neither the
// node's current serial nor newSerial may be in the revocation table, and a
// revoked node can never be renewed.
func (s *Store) RenewCertSerial(ctx context.Context, nodeID, oldSerial, newSerial string) error {
	if oldSerial == "" {
		return errors.New("current certificate serial is required")
	}
	return s.renewCertSerial(ctx, nodeID, oldSerial, newSerial, true)
}

func (s *Store) renewCertSerial(ctx context.Context, nodeID, expectedSerial, newSerial string, requireExpected bool) error {
	if nodeID == "" || newSerial == "" {
		return errors.New("node id and certificate serial are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var currentSerial string
	var revokedAt int64
	err = tx.QueryRowContext(ctx, `SELECT cert_serial,revoked_at FROM nodes WHERE id=?`, nodeID).Scan(&currentSerial, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if revokedAt != 0 {
		return ErrNodeRevoked
	}
	if requireExpected && expectedSerial != currentSerial {
		return ErrSerialMismatch
	}
	if currentSerial != "" {
		revoked, err := serialRevoked(ctx, tx, currentSerial)
		if err != nil {
			return err
		}
		if revoked {
			return ErrSerialRevoked
		}
	}
	if newSerial != currentSerial {
		revoked, err := serialRevoked(ctx, tx, newSerial)
		if err != nil {
			return err
		}
		if revoked {
			return ErrSerialRevoked
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE nodes SET cert_serial=?, updated_at=? WHERE id=? AND revoked_at=0 AND cert_serial=?`,
		newSerial, time.Now().Unix(), nodeID, currentSerial); err != nil {
		return err
	}
	return tx.Commit()
}

func serialRevoked(ctx context.Context, tx *sql.Tx, serial string) (bool, error) {
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM revocations WHERE serial=?`, serial).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// IssueToken replaces a node's token and returns the plaintext exactly once.
func (s *Store) IssueToken(ctx context.Context, nodeID string) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var revokedAt int64
	err = tx.QueryRowContext(ctx, `SELECT revoked_at FROM nodes WHERE id=?`, nodeID).Scan(&revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if revokedAt != 0 {
		return "", ErrNodeRevoked
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO node_tokens(node_id,token_hash,issued_at,revoked_at,last_used_at) VALUES(?,?,?,0,0)
		ON CONFLICT(node_id) DO UPDATE SET token_hash=excluded.token_hash, issued_at=excluded.issued_at, revoked_at=0, last_used_at=0`, nodeID, tokenHash(token), time.Now().Unix())
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return token, nil
}

func (s *Store) AuthenticateToken(ctx context.Context, token string) (Node, error) {
	if token == "" {
		return Node{}, ErrTokenInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.db.QueryRowContext(ctx, `SELECT n.id,n.idx,n.type,n.registration,n.cert_serial,n.created_at,n.updated_at,n.revoked_at
		FROM node_tokens t JOIN nodes n ON n.id=t.node_id
		WHERE t.token_hash=? AND t.revoked_at=0 AND n.revoked_at=0`, tokenHash(token))
	n, err := scanNode(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Node{}, ErrTokenInvalid
	}
	if err != nil {
		return Node{}, err
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE node_tokens SET last_used_at=? WHERE node_id=?`, time.Now().Unix(), n.Registration.ID)
	return n, nil
}

// RevokeNode revokes a node's control token and optionally records a cert
// serial revocation. Revoking a node marks both the node record and its token
// revoked; the first revocation timestamp is preserved on repeat calls.
func (s *Store) RevokeNode(ctx context.Context, nodeID, serial string) error {
	if nodeID == "" && serial == "" {
		return errors.New("node id or certificate serial is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	if nodeID != "" {
		res, err := tx.ExecContext(ctx, `UPDATE nodes SET revoked_at=CASE WHEN revoked_at=0 THEN ? ELSE revoked_at END, updated_at=? WHERE id=?`, now, now, nodeID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, `UPDATE node_tokens SET revoked_at=CASE WHEN revoked_at=0 THEN ? ELSE revoked_at END WHERE node_id=?`, now, nodeID); err != nil {
			return err
		}
	}
	if serial != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO revocations(serial,revoked_at) VALUES(?,?) ON CONFLICT(serial) DO NOTHING`, serial, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RevokeBySerial revokes a certificate serial, marks every node currently
// associated with that serial revoked, and revokes their control tokens, all
// in one transaction. Missing serial/node still records the serial in the
// revocation table so the CRL remains valid.
func (s *Store) RevokeBySerial(ctx context.Context, serial string) (string, error) {
	if serial == "" {
		return "", errors.New("certificate serial is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	rows, err := tx.QueryContext(ctx, `SELECT id FROM nodes WHERE cert_serial=? ORDER BY id`, serial)
	if err != nil {
		return "", err
	}
	var nodeIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return "", err
		}
		nodeIDs = append(nodeIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", err
	}
	if err := rows.Close(); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO revocations(serial,revoked_at) VALUES(?,?) ON CONFLICT(serial) DO NOTHING`, serial, now); err != nil {
		return "", err
	}
	for _, nodeID := range nodeIDs {
		if _, err := tx.ExecContext(ctx, `UPDATE node_tokens SET revoked_at=CASE WHEN revoked_at=0 THEN ? ELSE revoked_at END WHERE node_id=?`, now, nodeID); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET revoked_at=CASE WHEN revoked_at=0 THEN ? ELSE revoked_at END, updated_at=? WHERE id=?`, now, now, nodeID); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if len(nodeIDs) > 0 {
		return nodeIDs[0], nil
	}
	return "", nil
}

// ListRevocations returns every revoked certificate serial in lexical order.
func (s *Store) ListRevocations(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT serial FROM revocations ORDER BY serial`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var serial string
		if err := rows.Scan(&serial); err != nil {
			return nil, err
		}
		out = append(out, serial)
	}
	return out, rows.Err()
}

func (s *Store) Config(ctx context.Context) (map[string]string, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT key,value FROM config`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, 0, err
		}
		out[k] = v
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	rev, err := s.configRevision(ctx)
	return out, rev, err
}

func (s *Store) configRevision(ctx context.Context) (int64, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='config_revision'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var rev int64
	_, err = fmt.Sscan(raw, &rev)
	return rev, err
}

func (s *Store) ConfigRevision(ctx context.Context) (int64, error) { return s.configRevision(ctx) }

func (s *Store) SetConfig(ctx context.Context, key, value string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `INSERT INTO config(key,value,updated_at) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, key, value, now); err != nil {
		return 0, err
	}
	rev, err := bumpRevision(ctx, tx)
	if err != nil {
		return 0, err
	}
	return rev, tx.Commit()
}

func (s *Store) DeleteConfig(ctx context.Context, key string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM config WHERE key=?`, key); err != nil {
		return 0, err
	}
	rev, err := bumpRevision(ctx, tx)
	if err != nil {
		return 0, err
	}
	return rev, tx.Commit()
}

func bumpRevision(ctx context.Context, tx *sql.Tx) (int64, error) {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='config_revision'`).Scan(&raw)
	var rev int64
	if err == nil {
		_, _ = fmt.Sscan(raw, &rev)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	rev++
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key,value) VALUES('config_revision',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, fmt.Sprint(rev)); err != nil {
		return 0, err
	}
	return rev, nil
}

func (s *Store) CreateCommand(ctx context.Context, nodeID, kind string, params any, expiresAt int64) (Command, error) {
	b, err := json.Marshal(params)
	if err != nil {
		return Command{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Command{}, err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM nodes WHERE id=?`, nodeID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Command{}, ErrNotFound
		}
		return Command{}, err
	}
	var seq int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0)+1 FROM commands WHERE node_id=?`, nodeID).Scan(&seq); err != nil {
		return Command{}, err
	}
	id := randomHex(16)
	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `INSERT INTO commands(id,node_id,seq,kind,params,created_at,expires_at) VALUES(?,?,?,?,?,?,?)`, id, nodeID, seq, kind, string(b), now, expiresAt); err != nil {
		return Command{}, err
	}
	if err := tx.Commit(); err != nil {
		return Command{}, err
	}
	return Command{ID: id, NodeID: nodeID, Seq: seq, Kind: kind, Params: b, CreatedAt: now, ExpiresAt: expiresAt}, nil
}

func (s *Store) ListCommands(ctx context.Context, nodeID string, unackedOnly bool) ([]Command, error) {
	q := `SELECT id,node_id,seq,kind,params,created_at,acked_at,result,ok,expires_at FROM commands WHERE node_id=?`
	if unackedOnly {
		q += ` AND acked_at=0`
	}
	q += ` ORDER BY seq`
	rows, err := s.db.QueryContext(ctx, q, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Command
	for rows.Next() {
		var c Command
		var params string
		var ok int
		if err := rows.Scan(&c.ID, &c.NodeID, &c.Seq, &c.Kind, &params, &c.CreatedAt, &c.AckedAt, &c.Result, &ok, &c.ExpiresAt); err != nil {
			return nil, err
		}
		c.Params = json.RawMessage(params)
		c.OK = ok != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) AckCommand(ctx context.Context, nodeID, id string, ok bool, result string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Only the owning node may ack a command. Re-acking is idempotent.
	res, err := s.db.ExecContext(ctx, `UPDATE commands SET acked_at=?, ok=?, result=? WHERE id=? AND node_id=? AND acked_at=0`, time.Now().Unix(), boolInt(ok), result, id, nodeID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM commands WHERE id=? AND node_id=?`, id, nodeID).Scan(&exists); err != nil {
			return ErrNotFound
		}
	}
	return nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// IngestTraffic inserts idempotent traffic rows for nodeID.
func (s *Store) IngestTraffic(ctx context.Context, nodeID string, rows []TrafficRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for _, r := range rows {
		if r.ID == "" || r.Bucket <= 0 || (r.Direction != "in" && r.Direction != "out") {
			return errors.New("invalid traffic row")
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO stat_ingest(node_id,row_id,created_at,bucket) VALUES(?,?,?,?) ON CONFLICT(node_id,row_id) DO NOTHING`, nodeID, r.ID, now, r.Bucket)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO traffic(node_id,bucket,direction,from_node,to_node,packets,bytes) VALUES(?,?,?,?,?,?,?)
			ON CONFLICT(node_id,bucket,direction,from_node,to_node) DO UPDATE SET packets=packets+excluded.packets, bytes=bytes+excluded.bytes`,
			nodeID, r.Bucket, r.Direction, r.FromNode, r.ToNode, r.Packets, r.Bytes); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// IngestSessionStats inserts idempotent session aggregate rows.
func (s *Store) IngestSessionStats(ctx context.Context, nodeID string, rows []SessionStatRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for _, r := range rows {
		if r.ID == "" || r.Bucket <= 0 || (r.Type != "session" && r.Type != "self" && r.Type != "external") {
			return errors.New("invalid session stat row")
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO stat_ingest(node_id,row_id,created_at,bucket) VALUES(?,?,?,?) ON CONFLICT(node_id,row_id) DO NOTHING`, nodeID, r.ID, now, r.Bucket)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_stats(node_id,bucket,type,created,closed,packets,bytes) VALUES(?,?,?,?,?,?,?)
			ON CONFLICT(node_id,bucket,type) DO UPDATE SET created=created+excluded.created, closed=closed+excluded.closed, packets=packets+excluded.packets, bytes=bytes+excluded.bytes`,
			nodeID, r.Bucket, r.Type, r.Created, r.Closed, r.Packets, r.Bytes); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TrafficSince returns all traffic rows with bucket >= since.
func (s *Store) TrafficSince(ctx context.Context, since int64) ([]TrafficDelta, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT node_id,bucket,direction,from_node,to_node,packets,bytes FROM traffic WHERE bucket>=? ORDER BY bucket,node_id,direction,from_node,to_node`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrafficDelta
	for rows.Next() {
		var r TrafficDelta
		if err := rows.Scan(&r.NodeID, &r.Bucket, &r.Direction, &r.FromNode, &r.ToNode, &r.Packets, &r.Bytes); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SessionStatsSince(ctx context.Context, since int64) ([]SessionStatDelta, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT node_id,bucket,type,created,closed,packets,bytes FROM session_stats WHERE bucket>=? ORDER BY bucket,node_id,type`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionStatDelta
	for rows.Next() {
		var r SessionStatDelta
		if err := rows.Scan(&r.NodeID, &r.Bucket, &r.Type, &r.Created, &r.Closed, &r.Packets, &r.Bytes); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Prune deletes stats, ingest dedupe entries and session telemetry older than cutoff.
func (s *Store) Prune(ctx context.Context, cutoff int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM traffic WHERE bucket < ?`, cutoff); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_stats WHERE bucket < ?`, cutoff); err != nil {
		return err
	}
	// Dedupe entries share the bucket retention of the stats they track so a
	// replay can never be applied twice after stats survive a prune. Legacy
	// rows written before stat_ingest carried bucket=0 fall back to created_at.
	if _, err := tx.ExecContext(ctx, `DELETE FROM stat_ingest WHERE bucket < ? OR (bucket=0 AND created_at < ?)`, cutoff, cutoff); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveJoinToken records a join JTI hash; ConsumeJoinToken atomically marks it used.
func (s *Store) SaveJoinToken(ctx context.Context, jtiHash, nodeID string, expiresAt int64) error {
	if jtiHash == "" {
		return errors.New("join token jti hash is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO join_tokens(jti_hash,node_id,expires_at) VALUES(?,?,?) ON CONFLICT(jti_hash) DO NOTHING`, jtiHash, nodeID, expiresAt)
	return err
}

func (s *Store) ConsumeJoinToken(ctx context.Context, jtiHash, nodeID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx, `UPDATE join_tokens SET used_at=? WHERE jti_hash=? AND node_id=? AND used_at=0 AND expires_at>?`, now, jtiHash, nodeID, now)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errors.New("join token already used or expired")
	}
	return nil
}
