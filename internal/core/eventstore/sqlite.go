package eventstore

import (
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

// ErrConcurrency is returned when an append would break the expected
// aggregate version.
var ErrConcurrency = errors.New("eventstore: concurrency conflict")

// Sqlite is a Store implementation on a single SQLite file. One file per
// module keeps module stores separate (store boundary = module boundary).
type Sqlite struct {
	db             *sql.DB
	retentionNanos atomic.Int64
}

const schema = `
CREATE TABLE IF NOT EXISTS events (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	aggregate_type TEXT NOT NULL,
	aggregate_id   TEXT NOT NULL,
	event_type     TEXT NOT NULL,
	version        INTEGER NOT NULL,
	payload        BLOB NOT NULL,
	occurred_at    TIMESTAMP NOT NULL,
	UNIQUE (aggregate_id, version)
);
CREATE INDEX IF NOT EXISTS idx_events_aggregate ON events (aggregate_type, aggregate_id);
`

// OpenSqlite opens (and migrates) the SQLite event store at path.
func OpenSqlite(path string) (*Sqlite, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("eventstore: migrate: %w", err)
	}
	return &Sqlite{db: db}, nil
}

// Close closes the underlying database.
func (s *Sqlite) Close() error { return s.db.Close() }

func (s *Sqlite) Append(events ...Event) error {
	if len(events) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	version := int64(0)
	for _, ev := range events {
		if ev.AggregateID != events[0].AggregateID {
			return fmt.Errorf("eventstore: Append expects events of a single aggregate")
		}
	}
	var max int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM events WHERE aggregate_id = ?`, events[0].AggregateID).Scan(&max); err != nil {
		return err
	}
	version = max

	now := time.Now().UTC()
	for i := range events {
		ev := events[i]
		if ev.Version != 0 && ev.Version != version+1 {
			return ErrConcurrency
		}
		version++
		ev.Version = version
		if ev.OccurredAt.IsZero() {
			ev.OccurredAt = now
		}
		res, err := tx.Exec(`INSERT INTO events (aggregate_type, aggregate_id, event_type, version, payload, occurred_at)
			VALUES (?, ?, ?, ?, ?, ?)`,
			ev.AggregateType, ev.AggregateID, ev.Type, ev.Version, ev.Payload, ev.OccurredAt)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		events[i].ID, events[i].Version, events[i].OccurredAt = id, ev.Version, ev.OccurredAt
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.applyRetention()
	return nil
}

func (s *Sqlite) SetRetention(retention time.Duration) {
	s.retentionNanos.Store(int64(retention))
	s.applyRetention()
}

func (s *Sqlite) applyRetention() {
	retention := time.Duration(s.retentionNanos.Load())
	if retention <= 0 {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM events WHERE occurred_at < ?`, time.Now().UTC().Add(-retention))
}

func (s *Sqlite) Load(aggregateID string) ([]Event, error) {
	rows, err := s.db.Query(`SELECT id, aggregate_type, aggregate_id, event_type, version, payload, occurred_at
		FROM events WHERE aggregate_id = ? ORDER BY version`, aggregateID)
	if err != nil {
		return nil, err
	}
	return scanAll(rows)
}

func (s *Sqlite) All() ([]Event, error) {
	rows, err := s.db.Query(`SELECT id, aggregate_type, aggregate_id, event_type, version, payload, occurred_at
		FROM events ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return scanAll(rows)
}

func (s *Sqlite) Anonymize(aggregateType, aggregateID string, transform func([]byte) []byte) error {
	rows, err := s.db.Query(`SELECT id, payload FROM events WHERE aggregate_type = ? AND aggregate_id = ? ORDER BY version`,
		aggregateType, aggregateID)
	if err != nil {
		return err
	}
	type rewrite struct {
		id      int64
		payload []byte
	}
	var batch []rewrite
	for rows.Next() {
		var r rewrite
		if err := rows.Scan(&r.id, &r.payload); err != nil {
			rows.Close()
			return err
		}
		batch = append(batch, r)
	}
	rows.Close()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range batch {
		if _, err := tx.Exec(`UPDATE events SET payload = ? WHERE id = ?`, transform(r.payload), r.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func scanAll(rows *sql.Rows) ([]Event, error) {
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var ev Event
		if err := rows.Scan(&ev.ID, &ev.AggregateType, &ev.AggregateID, &ev.Type, &ev.Version, &ev.Payload, &ev.OccurredAt); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}
