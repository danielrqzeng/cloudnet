package controlstore

import (
	"context"
	"errors"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/controlproto"
)

// Node-side durable stat outbox. Rows are inserted when a node flushes its
// 5-minute traffic/session aggregates and removed only after the manager has
// acknowledged that batch. The outbox lives in the same SQLite file as the
// node's local read cache.

func (s *Store) ensureOutbox(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS stat_outbox(
		id TEXT PRIMARY KEY,
		kind TEXT NOT NULL,
		bucket INTEGER NOT NULL,
		direction TEXT NOT NULL DEFAULT '',
		from_node INTEGER NOT NULL DEFAULT 0,
		to_node INTEGER NOT NULL DEFAULT 0,
		type TEXT NOT NULL DEFAULT '',
		created INTEGER NOT NULL DEFAULT 0,
		closed INTEGER NOT NULL DEFAULT 0,
		packets INTEGER NOT NULL DEFAULT 0,
		bytes INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL
	)`)
	return err
}

// EnqueueStat stores one outbox row. Re-enqueueing the same ID is a no-op so
// a node crash between insert and acknowledge cannot duplicate the batch.
func (s *Store) EnqueueStat(ctx context.Context, row controlproto.StatRow) error {
	if row.ID == "" || row.Bucket <= 0 {
		return errors.New("invalid stat outbox row")
	}
	if err := s.ensureOutbox(ctx); err != nil {
		return err
	}
	switch row.Kind {
	case "traffic":
		if row.Direction != "in" && row.Direction != "out" {
			return errors.New("invalid traffic outbox row")
		}
	case "session":
		if row.Type != "session" && row.Type != "self" && row.Type != "external" {
			return errors.New("invalid session outbox row")
		}
	default:
		return errors.New("unknown stat outbox kind")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO stat_outbox(
		id,kind,bucket,direction,from_node,to_node,type,created,closed,packets,bytes,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`,
		row.ID, row.Kind, row.Bucket, row.Direction, row.FromNode, row.ToNode,
		row.Type, row.Created, row.Closed, row.Packets, row.Bytes, time.Now().Unix())
	return err
}

// PendingStats returns the oldest outbox rows in insertion order.
func (s *Store) PendingStats(ctx context.Context, limit int) ([]controlproto.StatRow, error) {
	if limit <= 0 {
		limit = 500
	}
	if err := s.ensureOutbox(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT id,kind,bucket,direction,from_node,to_node,type,created,closed,packets,bytes
		FROM stat_outbox ORDER BY created_at,id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]controlproto.StatRow, 0, limit)
	for rows.Next() {
		var r controlproto.StatRow
		if err := rows.Scan(&r.ID, &r.Kind, &r.Bucket, &r.Direction, &r.FromNode, &r.ToNode,
			&r.Type, &r.Created, &r.Closed, &r.Packets, &r.Bytes); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AckStats removes rows after the manager has durably accepted the batch.
func (s *Store) AckStats(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if err := s.ensureOutbox(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM stat_outbox WHERE id=?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
