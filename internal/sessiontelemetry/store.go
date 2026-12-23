package sessiontelemetry

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Traffic direction values. Each direction is recorded by its target node.
const (
	DirectionIn  = "in"
	DirectionOut = "out"
)

// TrafficSample is the incremental traffic in one 5-second sampling interval.
type TrafficSample struct {
	At      int64  `json:"at"`
	Packets uint64 `json:"packets"`
	Bytes   uint64 `json:"bytes"`
}

// Record is the durable detail record for one direction of a session. The
// writer is the target node of that direction.
type Record struct {
	SessionID     uint64          `json:"session_id"`
	NodeID        uint32          `json:"node_id"`
	Direction     string          `json:"direction"`
	GatewayNodeID uint32          `json:"gateway_node_id"`
	TargetNodeID  uint32          `json:"target_node_id"`
	Protocol      string          `json:"protocol"`
	CapabilityID  string          `json:"capability_id"`
	Port          uint16          `json:"port"`
	Remote        string          `json:"remote"`
	Start         int64           `json:"start"`
	End           int64           `json:"end"`
	Nodes         []uint32        `json:"nodes"`
	Packets       uint64          `json:"packets"`
	Bytes         uint64          `json:"bytes"`
	Latency       Histogram       `json:"latency"`
	Samples       []TrafficSample `json:"samples,omitempty"`
	Revision      uint64          `json:"revision"`
}

// Report is the target-side path/latency report sent to the gateway.
type Report struct {
	SessionID       uint64    `json:"session_id"`
	Nodes           []uint32  `json:"nodes"`
	ExternalLatency Histogram `json:"external_latency"`
}

// DurationMs returns the completed session duration in milliseconds.
func (r Record) DurationMs() int64 {
	if r.Start == 0 || r.End <= r.Start {
		return 0
	}
	return (r.End - r.Start) * 1000
}

func ValidDirection(direction string) bool {
	return direction == DirectionIn || direction == DirectionOut
}

func validateRecord(rec Record) error {
	if rec.SessionID == 0 {
		return errors.New("zero session id")
	}
	if rec.NodeID == 0 {
		return errors.New("zero node id")
	}
	if !ValidDirection(rec.Direction) {
		return fmt.Errorf("invalid session direction %q", rec.Direction)
	}
	return nil
}

// Store persists session direction records in SQLite.
type Store struct {
	db *sql.DB
}

func OpenStore(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("empty session telemetry database path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create session telemetry dir: %w", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open session telemetry db: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS session_directions (
		node_id INTEGER NOT NULL,
		session_id INTEGER NOT NULL,
		direction TEXT NOT NULL,
		record TEXT NOT NULL,
		revision INTEGER NOT NULL DEFAULT 0,
		published_revision INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (node_id, session_id, direction)
	)`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create session direction table: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) Put(ctx context.Context, rec Record) error {
	if s == nil || s.db == nil {
		return errors.New("nil session telemetry store")
	}
	if err := validateRecord(rec); err != nil {
		return err
	}
	if rec.Revision == 0 {
		rec.Revision = 1
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	// Manager ingest treats the received revision as already published.
	_, err = s.db.ExecContext(ctx, `INSERT INTO session_directions
		(node_id, session_id, direction, record, revision, published_revision, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(node_id, session_id, direction) DO UPDATE SET
		record=excluded.record, revision=excluded.revision,
		published_revision=excluded.published_revision, updated_at=excluded.updated_at`,
		rec.NodeID, rec.SessionID, rec.Direction, string(data), rec.Revision, rec.Revision, time.Now().Unix())
	return err
}

// PutLocal writes a node-local record while preserving the confirmed publish
// revision stored in the row.
func (s *Store) PutLocal(ctx context.Context, rec Record) error {
	if s == nil || s.db == nil {
		return errors.New("nil session telemetry store")
	}
	if err := validateRecord(rec); err != nil {
		return err
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO session_directions
		(node_id, session_id, direction, record, revision, published_revision, updated_at)
		VALUES(?, ?, ?, ?, ?, 0, ?)
		ON CONFLICT(node_id, session_id, direction) DO UPDATE SET
		record=excluded.record, revision=excluded.revision, updated_at=excluded.updated_at`,
		rec.NodeID, rec.SessionID, rec.Direction, string(data), rec.Revision, time.Now().Unix())
	return err
}

func (s *Store) MarkPublished(ctx context.Context, rec Record) error {
	if s == nil || s.db == nil {
		return errors.New("nil session telemetry store")
	}
	_, err := s.db.ExecContext(ctx, `UPDATE session_directions
		SET published_revision = CASE WHEN revision <= ? THEN revision ELSE ? END
		WHERE node_id=? AND session_id=? AND direction=?`,
		rec.Revision, rec.Revision, rec.NodeID, rec.SessionID, rec.Direction)
	return err
}

// Pending returns ended local records that still have unpublished revisions.
func (s *Store) Pending(ctx context.Context, limit int) ([]Record, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("nil session telemetry store")
	}
	if limit <= 0 || limit > 64 {
		limit = 32
	}
	rows, err := s.db.QueryContext(ctx, `SELECT record FROM session_directions
		WHERE published_revision < revision
		ORDER BY json_extract(record, '$.start') ASC, session_id ASC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Record, 0, limit)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var rec Record
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			continue
		}
		if rec.End == 0 || !ValidDirection(rec.Direction) {
			continue
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *Store) Get(ctx context.Context, nodeID uint32, sessionID uint64, direction string) (Record, bool, error) {
	if s == nil || s.db == nil {
		return Record{}, false, errors.New("nil session telemetry store")
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT record FROM session_directions
		WHERE node_id=? AND session_id=? AND direction=?`, nodeID, sessionID, direction).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	var rec Record
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return Record{}, false, err
	}
	return rec, true, nil
}

// List returns newest direction records; it is kept for local snapshot users.
func (s *Store) List(ctx context.Context, limit int) ([]Record, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("nil session telemetry store")
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT record FROM session_directions
		ORDER BY json_extract(record, '$.start') DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRecords(rows, limit)
}

func (s *Store) ListAll(ctx context.Context) ([]Record, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("nil session telemetry store")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT record FROM session_directions
		ORDER BY json_extract(record, '$.start') DESC, node_id, session_id, direction`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRecords(rows, 1<<30)
}

func scanRecords(rows *sql.Rows, limit int) ([]Record, error) {
	defer rows.Close()
	out := make([]Record, 0, 16)
	for rows.Next() && len(out) < limit {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var rec Record
		if err := json.Unmarshal([]byte(raw), &rec); err != nil || !ValidDirection(rec.Direction) {
			continue
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// Find returns all completed direction records for a session.
func (s *Store) Find(ctx context.Context, sessionID uint64) ([]Record, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("nil session telemetry store")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT record FROM session_directions
		WHERE session_id=?
		ORDER BY CASE direction WHEN 'in' THEN 0 ELSE 1 END, node_id`, sessionID)
	if err != nil {
		return nil, err
	}
	records, err := scanRecords(rows, 1<<20)
	if err != nil {
		return nil, err
	}
	out := records[:0]
	for _, rec := range records {
		if rec.End > 0 {
			out = append(out, rec)
		}
	}
	return out, nil
}

// FindDirection returns all records of one session and direction.
func (s *Store) FindDirection(ctx context.Context, sessionID uint64, direction string) ([]Record, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("nil session telemetry store")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT record FROM session_directions
		WHERE session_id=? AND direction=? ORDER BY node_id`, sessionID, direction)
	if err != nil {
		return nil, err
	}
	return scanRecords(rows, 16)
}

// NodeSessionCount is the completed-session count for one node.
type NodeSessionCount struct {
	NodeID  uint32 `json:"node_id"`
	Created uint64 `json:"created"`
	Handled uint64 `json:"handled"`
}

// AggregateNodes counts each completed session once, preferring the in record.
func (s *Store) AggregateNodes(ctx context.Context, since, until int64) ([]NodeSessionCount, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("nil session telemetry store")
	}
	records, err := s.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	bySession := map[uint64]map[string]Record{}
	for _, rec := range records {
		if rec.End == 0 || rec.Start < since || rec.Start >= until || rec.GatewayNodeID == 0 || rec.TargetNodeID == 0 {
			continue
		}
		if !ValidDirection(rec.Direction) {
			continue
		}
		if len(rec.Nodes) == 0 {
			continue
		}
		validNodes := true
		for _, n := range rec.Nodes {
			if n == 0 {
				validNodes = false
				break
			}
		}
		if !validNodes {
			continue
		}
		m := bySession[rec.SessionID]
		if m == nil {
			m = map[string]Record{}
			bySession[rec.SessionID] = m
		}
		if existing, ok := m[rec.Direction]; !ok || rec.Revision >= existing.Revision {
			m[rec.Direction] = rec
		}
	}
	counts := map[uint32]*NodeSessionCount{}
	add := func(node uint32, created bool) {
		if node == 0 {
			return
		}
		c := counts[node]
		if c == nil {
			c = &NodeSessionCount{NodeID: node}
			counts[node] = c
		}
		if created {
			c.Created++
		} else {
			c.Handled++
		}
	}
	for _, m := range bySession {
		rec, ok := m[DirectionIn]
		if !ok {
			rec, ok = m[DirectionOut]
		}
		if !ok {
			continue
		}
		add(rec.GatewayNodeID, true)
		add(rec.TargetNodeID, false)
	}
	out := make([]NodeSessionCount, 0, len(counts))
	for _, c := range counts {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out, nil
}

// Prune deletes old, fully published records. Unpublished local records stay.
func (s *Store) Prune(ctx context.Context, before int64) error {
	if s == nil || s.db == nil {
		return errors.New("nil session telemetry store")
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM session_directions
		WHERE json_extract(record, '$.start') < ? AND published_revision >= revision`, before)
	return err
}

type recordKey struct {
	sessionID uint64
	direction string
}

// Recorder keeps live records, periodic traffic samples, and local durable
// state for one node.
type Recorder struct {
	store    *Store
	nodeID   uint32
	now      func() time.Time
	mu       sync.Mutex
	recs     map[recordKey]*Record
	dirty    map[recordKey]bool
	alias    map[uint64]uint64
	sampleAt map[recordKey]int64
	accPack  map[recordKey]uint64
	accByte  map[recordKey]uint64
}

func NewRecorder(store *Store, now func() time.Time) *Recorder {
	return NewRecorderForNode(store, 0, now)
}

func NewRecorderForNode(store *Store, nodeID uint32, now func() time.Time) *Recorder {
	if now == nil {
		now = time.Now
	}
	return &Recorder{
		store: store, nodeID: nodeID, now: now,
		recs: map[recordKey]*Record{}, dirty: map[recordKey]bool{}, alias: map[uint64]uint64{},
		sampleAt: map[recordKey]int64{}, accPack: map[recordKey]uint64{}, accByte: map[recordKey]uint64{},
	}
}

func (r *Recorder) resolve(id uint64) uint64 {
	for i := 0; i < 8; i++ {
		next := r.alias[id]
		if next == 0 || next == id {
			return id
		}
		id = next
	}
	return id
}

func (r *Recorder) Rename(oldID, newID uint64) error {
	if oldID == 0 || newID == 0 {
		return errors.New("session ids must be non-zero")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	oldID = r.resolve(oldID)
	newID = r.resolve(newID)
	if oldID == newID {
		return nil
	}
	found := false
	for _, dir := range []string{DirectionIn, DirectionOut} {
		if r.recs[recordKey{oldID, dir}] != nil {
			found = true
		}
		if _, ok := r.recs[recordKey{newID, dir}]; ok {
			return errors.New("session id already in use")
		}
	}
	if !found {
		return errors.New("session telemetry record not found")
	}
	for k, v := range r.alias {
		if r.resolve(v) == oldID {
			r.alias[k] = newID
		}
	}
	r.alias[oldID] = newID
	for _, dir := range []string{DirectionIn, DirectionOut} {
		oldKey := recordKey{oldID, dir}
		newKey := recordKey{newID, dir}
		rec := r.recs[oldKey]
		if rec == nil {
			continue
		}
		delete(r.recs, oldKey)
		delete(r.dirty, oldKey)
		sampleAt := r.sampleAt[oldKey]
		accPack := r.accPack[oldKey]
		accByte := r.accByte[oldKey]
		delete(r.sampleAt, oldKey)
		delete(r.accPack, oldKey)
		delete(r.accByte, oldKey)
		rec.SessionID = newID
		rec.Revision++
		r.recs[newKey] = rec
		r.dirty[newKey] = true
		r.sampleAt[newKey] = sampleAt
		r.accPack[newKey] = accPack
		r.accByte[newKey] = accByte
	}
	return nil
}

func cloneRecord(rec *Record) Record {
	cp := *rec
	cp.Nodes = append([]uint32(nil), rec.Nodes...)
	cp.Latency.Counts = append([]uint64(nil), rec.Latency.Counts...)
	cp.Samples = append([]TrafficSample(nil), rec.Samples...)
	return cp
}

func (r *Recorder) touchLocked(key recordKey, rec *Record) {
	rec.Revision++
	r.dirty[key] = true
}

func (r *Recorder) Begin(rec Record) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rec.SessionID == 0 {
		return
	}
	if rec.Direction == "" {
		rec.Direction = DirectionIn
	}
	if !ValidDirection(rec.Direction) {
		return
	}
	if rec.NodeID == 0 {
		rec.NodeID = r.nodeID
	}
	if rec.NodeID == 0 {
		return
	}
	rec.SessionID = r.resolve(rec.SessionID)
	if rec.Start == 0 {
		rec.Start = r.now().Unix()
	}
	if rec.Protocol == "" {
		rec.Protocol = "tcp"
	}
	if rec.Latency.Counts == nil {
		rec.Latency = NewHistogram()
	}
	if rec.Revision == 0 {
		rec.Revision = 1
	}
	key := recordKey{rec.SessionID, rec.Direction}
	r.recs[key] = &rec
	r.dirty[key] = true
	r.sampleAt[key] = r.now().Unix()
	r.accPack[key] = 0
	r.accByte[key] = 0
}

func (r *Recorder) AddLatency(sessionID uint64, direction string, ms float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if direction == "" {
		direction = DirectionOut
	}
	key := recordKey{r.resolve(sessionID), direction}
	rec := r.recs[key]
	if rec == nil {
		return
	}
	if rec.Latency.Counts == nil {
		rec.Latency = NewHistogram()
	}
	rec.Latency.Add(ms)
	r.touchLocked(key, rec)
}

func (r *Recorder) AddTraffic(sessionID uint64, direction string, packets, bytes uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := recordKey{r.resolve(sessionID), direction}
	rec := r.recs[key]
	if rec == nil {
		return
	}
	rec.Packets += packets
	rec.Bytes += bytes
	r.accPack[key] += packets
	r.accByte[key] += bytes
	r.touchLocked(key, rec)
}

func (r *Recorder) MergeReport(report Report) {
	if report.SessionID == 0 || len(report.Nodes) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.resolve(report.SessionID)
	key := recordKey{id, DirectionOut}
	rec := r.recs[key]
	if rec == nil && r.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		rows, err := r.store.FindDirection(ctx, id, DirectionOut)
		cancel()
		if err == nil && len(rows) > 0 {
			cp := rows[0]
			rec = &cp
			r.recs[key] = rec
			r.sampleAt[key] = r.now().Unix()
		}
	}
	if rec == nil {
		return
	}
	rec.Nodes = reversedNodes(report.Nodes)
	rec.GatewayNodeID = report.Nodes[0]
	rec.TargetNodeID = report.Nodes[len(report.Nodes)-1]
	r.touchLocked(key, rec)
}

func reversedNodes(nodes []uint32) []uint32 {
	out := make([]uint32, len(nodes))
	for i := range nodes {
		out[len(nodes)-1-i] = nodes[i]
	}
	return out
}

func (r *Recorder) Finish(sessionID uint64, direction string, end int64, nodes []uint32, packets, bytes uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if direction == "" {
		direction = DirectionOut
	}
	key := recordKey{r.resolve(sessionID), direction}
	rec := r.recs[key]
	if rec == nil {
		return
	}
	rec.End = end
	if packets != 0 || bytes != 0 || (rec.Packets == 0 && rec.Bytes == 0) {
		rec.Packets = packets
		rec.Bytes = bytes
	}
	if len(nodes) > 0 {
		rec.Nodes = append([]uint32(nil), nodes...)
	}
	if r.accPack[key] > 0 || r.accByte[key] > 0 {
		rec.Samples = appendSample(rec.Samples, TrafficSample{At: end, Packets: r.accPack[key], Bytes: r.accByte[key]})
		r.accPack[key], r.accByte[key] = 0, 0
	}
	r.touchLocked(key, rec)
	r.dirty[key] = true
}

func appendSample(samples []TrafficSample, s TrafficSample) []TrafficSample {
	samples = append(samples, s)
	if len(samples) > 720 {
		samples = samples[len(samples)-720:]
	}
	return samples
}

// Flush appends due samples and persists dirty records locally.
func (r *Recorder) Flush(ctx context.Context) error {
	r.mu.Lock()
	now := r.now().Unix()
	for key, rec := range r.recs {
		if rec.End != 0 {
			continue
		}
		last := r.sampleAt[key]
		if last == 0 {
			last = rec.Start
			r.sampleAt[key] = last
		}
		if now-last < 5 {
			continue
		}
		// Emit every due 5-second interval, including zero-traffic intervals,
		// so the stability chart reflects gaps rather than hiding them.
		first := true
		for last+5 <= now {
			last += 5
			var packets, bytes uint64
			if first {
				packets, bytes = r.accPack[key], r.accByte[key]
				r.accPack[key], r.accByte[key] = 0, 0
				first = false
			}
			rec.Samples = appendSample(rec.Samples, TrafficSample{At: last, Packets: packets, Bytes: bytes})
		}
		r.sampleAt[key] = last
		r.touchLocked(key, rec)
	}
	keys := make([]recordKey, 0, len(r.dirty))
	for key := range r.dirty {
		keys = append(keys, key)
	}
	snapshot := make([]Record, 0, len(keys))
	revs := make(map[recordKey]uint64, len(keys))
	for _, key := range keys {
		if rec := r.recs[key]; rec != nil {
			snapshot = append(snapshot, cloneRecord(rec))
			revs[key] = rec.Revision
		}
	}
	r.mu.Unlock()

	var firstErr error
	for _, rec := range snapshot {
		if r.store != nil {
			if err := r.store.PutLocal(ctx, rec); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
		}
		key := recordKey{rec.SessionID, rec.Direction}
		r.mu.Lock()
		if rec := r.recs[key]; rec != nil && rec.Revision == revs[key] {
			delete(r.dirty, key)
		}
		r.mu.Unlock()
	}
	return firstErr
}

// Pending flushes and returns up to limit completed, unpublished records.
func (r *Recorder) Pending(ctx context.Context, limit int) ([]Record, error) {
	if err := r.Flush(ctx); err != nil {
		return nil, err
	}
	if r.store == nil {
		return nil, nil
	}
	return r.store.Pending(ctx, limit)
}

// MarkPublished records that rec's revision was accepted by the manager and
// removes a completed record from memory once it has no newer revision.
func (r *Recorder) MarkPublished(ctx context.Context, rec Record) error {
	if r.store != nil {
		if err := r.store.MarkPublished(ctx, rec); err != nil {
			return err
		}
	}
	key := recordKey{rec.SessionID, rec.Direction}
	r.mu.Lock()
	if cur := r.recs[key]; cur != nil && cur.End != 0 && cur.Revision <= rec.Revision {
		delete(r.recs, key)
		delete(r.dirty, key)
		delete(r.sampleAt, key)
		delete(r.accPack, key)
		delete(r.accByte, key)
	}
	r.mu.Unlock()
	return nil
}

func (r *Recorder) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = r.Flush(fctx)
			cancel()
			return
		case <-ticker.C:
			fctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_ = r.Flush(fctx)
			cancel()
		}
	}
}

// RunPruner removes published local records older than the retention window.
// Unpublished records are preserved regardless of age.
func RunPruner(ctx context.Context, store *Store, interval time.Duration) {
	if store == nil {
		return
	}
	if interval <= 0 {
		interval = time.Hour
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_ = store.Prune(pctx, time.Now().Add(-7*24*time.Hour).Unix())
			cancel()
		}
	}
}

func (r *Recorder) Get(sessionID uint64, direction string) (Record, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if direction == "" {
		direction = DirectionOut
	}
	rec := r.recs[recordKey{r.resolve(sessionID), direction}]
	if rec == nil {
		return Record{}, false
	}
	return cloneRecord(rec), true
}

func (r *Recorder) List() []Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Record, 0, len(r.recs))
	for _, rec := range r.recs {
		out = append(out, cloneRecord(rec))
	}
	return out
}
