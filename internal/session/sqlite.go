package session

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS sessions (
  id TEXT PRIMARY KEY,
  node_id INTEGER NOT NULL,
  src_node INTEGER NOT NULL,
  dst_node INTEGER NOT NULL,
  port INTEGER NOT NULL,
  scheme TEXT NOT NULL,
  scope TEXT NOT NULL DEFAULT '',
  start_at INTEGER NOT NULL,
  end_at INTEGER NOT NULL,
  duration_ms INTEGER NOT NULL,
  bytes_in INTEGER NOT NULL,
  bytes_out INTEGER NOT NULL,
  rtt_ms REAL NOT NULL DEFAULT 0,
  loss REAL NOT NULL DEFAULT 0,
  close_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_sessions_start ON sessions(start_at);
CREATE INDEX IF NOT EXISTS idx_sessions_node ON sessions(node_id, start_at);
CREATE TABLE IF NOT EXISTS session_buckets (
  id TEXT NOT NULL,
  bucket_start INTEGER NOT NULL,
  direction TEXT NOT NULL,
  bytes INTEGER NOT NULL,
  packets INTEGER NOT NULL DEFAULT 0,
  loss REAL NOT NULL DEFAULT 0,
  rtt_ms REAL NOT NULL DEFAULT 0,
  jitter_ms REAL NOT NULL DEFAULT 0,
  retransmits INTEGER NOT NULL DEFAULT 0,
  seq_gap INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (id, bucket_start, direction)
);
CREATE INDEX IF NOT EXISTS idx_buckets_time ON session_buckets(bucket_start);
CREATE TABLE IF NOT EXISTS session_paths (
  node_id INTEGER NOT NULL,
  session INTEGER NOT NULL,
  addr TEXT NOT NULL,
  scope TEXT NOT NULL DEFAULT '',
  rtt_ms REAL NOT NULL DEFAULT 0,
  is_primary INTEGER NOT NULL DEFAULT 0,
  switches INTEGER NOT NULL DEFAULT 0,
  sent INTEGER NOT NULL DEFAULT 0,
  retransmits INTEGER NOT NULL DEFAULT 0,
  failures INTEGER NOT NULL DEFAULT 0,
  in_flight INTEGER NOT NULL DEFAULT 0,
  bw_kbps REAL NOT NULL DEFAULT 0,
  cwnd INTEGER NOT NULL DEFAULT 0,
  coupled_cwnd INTEGER NOT NULL DEFAULT 0,
  rto_ms REAL NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (node_id, session, addr)
);
CREATE INDEX IF NOT EXISTS idx_paths_session ON session_paths(session, updated_at);
`

// SQLiteStore persists session summaries, buckets and path stats.
type SQLiteStore struct {
	db *sql.DB
}

// OpenSQLite opens or creates a SQLite session store.
func OpenSQLite(path string) (*SQLiteStore, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000;"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	for _, q := range []string{
		`ALTER TABLE session_paths ADD COLUMN sent INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE session_paths ADD COLUMN retransmits INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE session_paths ADD COLUMN failures INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE session_paths ADD COLUMN in_flight INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE session_paths ADD COLUMN bw_kbps REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE session_paths ADD COLUMN cwnd INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE session_paths ADD COLUMN coupled_cwnd INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE session_paths ADD COLUMN rto_ms REAL NOT NULL DEFAULT 0`,
	} {
		_, _ = db.Exec(q)
	}
	return &SQLiteStore{db: db}, nil
}

// Ingest writes a telemetry batch.
func (s *SQLiteStore) Ingest(ctx context.Context, batch Batch) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, st := range batch.Stats {
		_, err = tx.ExecContext(ctx, `
INSERT INTO sessions
(id,node_id,src_node,dst_node,port,scheme,scope,start_at,end_at,duration_ms,bytes_in,bytes_out,rtt_ms,loss,close_reason)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET
 node_id=excluded.node_id, src_node=excluded.src_node, dst_node=excluded.dst_node,
 port=excluded.port, scheme=excluded.scheme, scope=excluded.scope,
 start_at=excluded.start_at, end_at=excluded.end_at, duration_ms=excluded.duration_ms,
 bytes_in=excluded.bytes_in, bytes_out=excluded.bytes_out,
 rtt_ms=excluded.rtt_ms, loss=excluded.loss, close_reason=excluded.close_reason`,
			st.ID(), st.NodeID, st.SrcNode, st.DstNode, st.Port, st.Scheme, st.Scope,
			st.Start.UnixMilli(), st.End.UnixMilli(), st.DurationMS,
			st.BytesIn, st.BytesOut, st.RTTms, st.Loss, st.CloseReason)
		if err != nil {
			return err
		}
	}
	for _, ps := range batch.Paths {
		primary := 0
		if ps.Primary {
			primary = 1
		}
		updated := ps.Updated
		if updated.IsZero() {
			updated = time.Now()
		}
		_, err = tx.ExecContext(ctx, `
INSERT INTO session_paths(node_id,session,addr,scope,rtt_ms,is_primary,switches,sent,retransmits,failures,in_flight,bw_kbps,cwnd,coupled_cwnd,rto_ms,updated_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(node_id,session,addr) DO UPDATE SET
 scope=excluded.scope, rtt_ms=excluded.rtt_ms, is_primary=excluded.is_primary,
 switches=excluded.switches, sent=excluded.sent, retransmits=excluded.retransmits,
 failures=excluded.failures, in_flight=excluded.in_flight,
 bw_kbps=excluded.bw_kbps, cwnd=excluded.cwnd, coupled_cwnd=excluded.coupled_cwnd,
 rto_ms=excluded.rto_ms, updated_at=excluded.updated_at`,
			ps.NodeID, ps.Session, ps.Addr, ps.Scope, ps.RTTms, primary, ps.Switches,
			ps.Sent, ps.Retransmits, ps.Failures, ps.InFlight, ps.BWKBps,
			ps.CWND, ps.CoupledCWND, ps.RTOms, updated.UnixMilli())
		if err != nil {
			return err
		}
	}
	for _, b := range batch.Buckets {
		_, err = tx.ExecContext(ctx, `
INSERT INTO session_buckets
(id,bucket_start,direction,bytes,packets,loss,rtt_ms,jitter_ms,retransmits,seq_gap)
VALUES (?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id,bucket_start,direction) DO UPDATE SET
 bytes=excluded.bytes, packets=excluded.packets, loss=excluded.loss,
 rtt_ms=excluded.rtt_ms, jitter_ms=excluded.jitter_ms,
 retransmits=excluded.retransmits, seq_gap=excluded.seq_gap`,
			b.ID(), b.Start.UnixMilli(), b.Direction, b.Bytes, b.Packets,
			b.Loss, b.RTTms, b.JitterMs, b.Retransmits, b.SeqGap)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// List returns session summaries matching filter.
func (s *SQLiteStore) List(ctx context.Context, filter Filter) ([]Stats, error) {
	if filter.Limit <= 0 || filter.Limit > 1000 {
		filter.Limit = 100
	}
	query := `SELECT id,node_id,src_node,dst_node,port,scheme,scope,start_at,end_at,duration_ms,bytes_in,bytes_out,rtt_ms,loss,close_reason FROM sessions WHERE start_at >= ?`
	args := []any{filter.Since.UnixMilli()}
	if filter.NodeID != 0 {
		query += ` AND node_id = ?`
		args = append(args, filter.NodeID)
	}
	query += ` ORDER BY start_at DESC LIMIT ?`
	args = append(args, filter.Limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Stats
	for rows.Next() {
		st, err := scanStats(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// Get returns one session and its buckets.
func (s *SQLiteStore) Get(ctx context.Context, id string) (Stats, []Bucket, error) {
	st, err := scanStats(s.db.QueryRowContext(ctx, `SELECT id,node_id,src_node,dst_node,port,scheme,scope,start_at,end_at,duration_ms,bytes_in,bytes_out,rtt_ms,loss,close_reason FROM sessions WHERE id = ?`, id))
	if err != nil {
		return Stats{}, nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT bucket_start,direction,bytes,packets,loss,rtt_ms,jitter_ms,retransmits,seq_gap
FROM session_buckets WHERE id = ? ORDER BY bucket_start ASC, direction ASC`, id)
	if err != nil {
		return st, nil, err
	}
	defer rows.Close()
	var buckets []Bucket
	for rows.Next() {
		var b Bucket
		var ms int64
		if err := rows.Scan(&ms, &b.Direction, &b.Bytes, &b.Packets, &b.Loss, &b.RTTms, &b.JitterMs, &b.Retransmits, &b.SeqGap); err != nil {
			return st, nil, err
		}
		b.Start = time.UnixMilli(ms)
		b.NodeID, b.Session = st.NodeID, st.Session
		buckets = append(buckets, b)
	}
	return st, buckets, rows.Err()
}

// Paths returns per-path samples for a session.
func (s *SQLiteStore) Paths(ctx context.Context, sessionID uint64) ([]PathStat, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT node_id,session,addr,scope,rtt_ms,is_primary,switches,sent,retransmits,failures,in_flight,bw_kbps,cwnd,coupled_cwnd,rto_ms,updated_at
FROM session_paths WHERE session = ? ORDER BY updated_at DESC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PathStat
	for rows.Next() {
		var ps PathStat
		var primary int
		var ms int64
		if err := rows.Scan(&ps.NodeID, &ps.Session, &ps.Addr, &ps.Scope, &ps.RTTms, &primary,
			&ps.Switches, &ps.Sent, &ps.Retransmits, &ps.Failures,
			&ps.InFlight, &ps.BWKBps, &ps.CWND, &ps.CoupledCWND, &ps.RTOms, &ms); err != nil {
			return nil, err
		}
		ps.Primary = primary != 0
		ps.Updated = time.UnixMilli(ms)
		out = append(out, ps)
	}
	return out, rows.Err()
}

// Cleanup deletes session data older than before.
func (s *SQLiteStore) Cleanup(ctx context.Context, before time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM session_buckets WHERE bucket_start < ?`, before.UnixMilli()); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM session_paths WHERE updated_at < ?`, before.UnixMilli()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE end_at < ?`, before.UnixMilli())
	return err
}

// Close closes the database.
func (s *SQLiteStore) Close() error { return s.db.Close() }

type rowScanner interface {
	Scan(dest ...any) error
}

func scanStats(row rowScanner) (Stats, error) {
	var (
		id         string
		start, end int64
		st         Stats
	)
	err := row.Scan(&id, &st.NodeID, &st.SrcNode, &st.DstNode, &st.Port, &st.Scheme, &st.Scope,
		&start, &end, &st.DurationMS, &st.BytesIn, &st.BytesOut, &st.RTTms, &st.Loss, &st.CloseReason)
	if err != nil {
		return Stats{}, err
	}
	st.Start = time.UnixMilli(start)
	st.End = time.UnixMilli(end)
	if _, err := fmt.Sscanf(id, "%d-%d", &st.NodeID, &st.Session); err != nil {
		return Stats{}, err
	}
	return st, nil
}
