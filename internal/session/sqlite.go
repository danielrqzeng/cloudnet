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
`

type SQLiteStore struct {
	db *sql.DB
}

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
	return &SQLiteStore{db: db}, nil
}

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

func (s *SQLiteStore) Cleanup(ctx context.Context, before time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM session_buckets WHERE bucket_start < ?`, before.UnixMilli()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE end_at < ?`, before.UnixMilli())
	return err
}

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
