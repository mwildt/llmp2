// Package stats implements the usage-stats module: it consumes usage events
// in batches and aggregates them into rollups per hour/day/model/key/user.
package stats

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/mwildt/llmp2/internal/core/events"
	"github.com/mwildt/llmp2/internal/proxy"
	_ "modernc.org/sqlite"
)

// Record is a single stored usage row, persisted to SQLite and JSONL.
type Record struct {
	KeyID             string    `json:"key_id"`
	UserID            string    `json:"user_id"`
	Email             string    `json:"email"`
	Model             string    `json:"model"`
	ProviderID        string    `json:"provider_id"`
	ProviderName      string    `json:"provider_name"`
	UpstreamModel     string    `json:"upstream_model"`
	PromptTokens      int64     `json:"prompt_tokens"`
	CompletionTokens  int64     `json:"completion_tokens"`
	TotalTokens       int64     `json:"total_tokens"`
	LatencyMS         int64     `json:"latency_ms"`
	Status            int       `json:"status"`
	Stream            bool      `json:"stream"`
	Timestamp         time.Time `json:"timestamp"`
}

const recordSchema = `
CREATE TABLE IF NOT EXISTS records (
	id                INTEGER PRIMARY KEY AUTOINCREMENT,
	timestamp         TIMESTAMP NOT NULL,
	user_id           TEXT NOT NULL,
	email             TEXT NOT NULL,
	key_id            TEXT NOT NULL,
	model             TEXT NOT NULL,
	provider_id       TEXT NOT NULL,
	provider_name     TEXT NOT NULL,
	upstream_model    TEXT NOT NULL,
	prompt_tokens     INTEGER NOT NULL,
	completion_tokens INTEGER NOT NULL,
	total_tokens      INTEGER NOT NULL,
	latency_ms        INTEGER NOT NULL,
	status            INTEGER NOT NULL,
	stream            INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_records_ts ON records (timestamp);
CREATE INDEX IF NOT EXISTS idx_records_user ON records (user_id);
`

// AuditEntry is a security-relevant event (login, key operations, admin changes).
type AuditEntry struct {
	At       time.Time `json:"at"`
	Actor    string    `json:"actor"`
	Action   string    `json:"action"`
	Target   string    `json:"target"`
}

// Price is the per-model token price in credits per 1M tokens.
type Price struct {
	Model             string  `json:"model"`
	PromptPer1M       float64 `json:"prompt_per_1m"`
	CompletionPer1M   float64 `json:"completion_per_1m"`
}

// Aggregate is a precomputed rollup for one bucket.
type Aggregate struct {
	Dim               string    `json:"dim"` // dimension value (email, model or provider name)
	Model             string    `json:"model"`
	ProviderID        string    `json:"provider_id"`
	ProviderName      string    `json:"provider_name"`
	KeyID             string    `json:"key_id"`
	UserID            string    `json:"user_id"`
	Email             string    `json:"email"`
	Requests          int64     `json:"requests"`
	PromptTokens      int64     `json:"prompt_tokens"`
	CompletionTokens  int64     `json:"completion_tokens"`
	TotalTokens       int64     `json:"total_tokens"`
	AvgLatencyMS      int64     `json:"avg_latency_ms"`
	Errors            int64     `json:"errors"`
	Cost              float64   `json:"cost"`
	Bucket            time.Time `json:"bucket"`
}

// Service consumes usage events and keeps aggregates in memory.
// Writes are buffered: events land in a channel and are flushed in batches.
type Service struct {
	mu        sync.RWMutex
	records   []Record
	in        chan Record
	done      chan struct{}
	db        *sql.DB
	jsonl     *os.File

	priceMu sync.RWMutex
	prices  map[string]Price

	auditMu sync.RWMutex
	audit   []AuditEntry
}

// AuditEventName is the bus event that carries audit entries.
const AuditEventName = "audit.logged"

// NewService creates the service and subscribes to usage events on the bus.
// dir != "" enables persistence: SQLite (dir/stats.db) and JSONL
// (dir/usage.jsonl); dir == "" keeps everything in memory (tests).
func NewService(bus events.Bus, dir string) *Service {
	s := &Service{
		in:         make(chan Record, 1024),
		done:       make(chan struct{}),
		prices:     map[string]Price{},
	}
	if dir != "" {
		if err := s.openPersistence(dir); err != nil {
			// degrade to in-memory instead of refusing to start
			s.closePersistence()
		}
	}
	go s.writer()
	bus.Subscribe(AuditEventName, func(ev events.Event) {
		var a AuditEntry
		if err := json.Unmarshal(ev.Payload, &a); err != nil {
			return
		}
		s.auditMu.Lock()
		s.audit = append(s.audit, a)
		if len(s.audit) > 1000 {
			s.audit = s.audit[len(s.audit)-1000:]
		}
		s.auditMu.Unlock()
	})
	bus.Subscribe(proxy.UsageEventName, func(ev events.Event) {
		var r Record
		if err := json.Unmarshal(ev.Payload, &r); err != nil {
			return
		}
		select {
		case s.in <- r:
		default:
		}
	})
	return s
}

func (s *Service) openPersistence(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "stats.db")+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(recordSchema); err != nil {
		db.Close()
		return err
	}
	s.db = db
	f, err := os.OpenFile(filepath.Join(dir, "usage.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		db.Close()
		s.db = nil
		return err
	}
	s.jsonl = f
	return nil
}

func (s *Service) closePersistence() {
	if s.jsonl != nil {
		s.jsonl.Close() //nolint:errcheck
		s.jsonl = nil
	}
	if s.db != nil {
		s.db.Close() //nolint:errcheck
		s.db = nil
	}
}

// Close stops the batch writer and flushes pending records.
func (s *Service) Close() {
	close(s.done)
	s.closePersistence()
}

// writer is the batch writer goroutine.
func (s *Service) writer() {
	batch := make([]Record, 0, 64)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		s.store(batch)
		batch = batch[:0]
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case r := <-s.in:
			batch = append(batch, r)
			if len(batch) >= 64 {
				flush()
			}
		case <-tick.C:
			flush()
		case <-s.done:
			flush()
			return
		}
	}
}

func (s *Service) store(batch []Record) {
	s.persist(batch)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append(s.records, batch...)
}

// Audit returns the most recent audit entries (newest first).
func (s *Service) Audit(limit int) []AuditEntry {
	s.auditMu.RLock()
	defer s.auditMu.RUnlock()
	if limit <= 0 || limit > len(s.audit) {
		limit = len(s.audit)
	}
	out := make([]AuditEntry, 0, limit)
	for i := len(s.audit) - 1; i >= len(s.audit)-limit; i-- {
		out = append(out, s.audit[i])
	}
	return out
}

// SetPrice stores the token price of a model.
func (s *Service) SetPrice(p Price) {
	s.priceMu.Lock()
	s.prices[p.Model] = p
	s.priceMu.Unlock()
}

// Prices returns all configured prices.
func (s *Service) Prices() []Price {
	s.priceMu.RLock()
	defer s.priceMu.RUnlock()
	out := make([]Price, 0, len(s.prices))
	for _, p := range s.prices {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	return out
}

func (s *Service) costOf(model string, prompt, total int64) float64 {
	s.priceMu.RLock()
	p, ok := s.prices[model]
	s.priceMu.RUnlock()
	if !ok {
		return 0
	}
	completion := total - prompt
	if completion < 0 {
		completion = 0
	}
	return float64(prompt)/1e6*p.PromptPer1M + float64(completion)/1e6*p.CompletionPer1M
}


// persist writes the batch to SQLite and the JSONL log. Failures never
// affect the proxy path (stats is best-effort).
func (s *Service) persist(batch []Record) {
	if s.db == nil && s.jsonl == nil {
		return
	}
	if s.db != nil {
		tx, err := s.db.Begin()
		if err == nil {
			stmt, err := tx.Prepare(`INSERT INTO records
				(timestamp, user_id, email, key_id, model, provider_id, provider_name, upstream_model,
				 prompt_tokens, completion_tokens, total_tokens, latency_ms, status, stream)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
			if err == nil {
				for _, r := range batch {
					stream := 0
					if r.Stream {
						stream = 1
					}
					_, _ = stmt.Exec(r.Timestamp, r.UserID, r.Email, r.KeyID, r.Model,
						r.ProviderID, r.ProviderName, r.UpstreamModel,
						r.PromptTokens, r.CompletionTokens, r.TotalTokens, r.LatencyMS, r.Status, stream)
				}
				stmt.Close()
			}
			_ = tx.Commit()
		}
	}
	if s.jsonl != nil {
		buf := make([]byte, 0, 512*len(batch))
		for _, r := range batch {
			line, _ := json.Marshal(r)
			buf = append(buf, line...)
			buf = append(buf, '\n')
		}
		_, _ = s.jsonl.Write(buf)
	}
}

// Aggregates returns rollups grouped by bucket (hour, day, week, month) and
// dimension (user, model, provider), filtered by user id (empty = all) and
// start time.
func (s *Service) Aggregates(userID string, since time.Time, bucket, dim string) []Aggregate {
	s.mu.RLock()
	defer s.mu.RUnlock()
	type key struct {
		bucket string
		dim    string
	}
	merged := map[key]*Aggregate{}
	latencySum := map[key]int64{}
	for _, r := range s.records {
		if userID != "" && r.UserID != userID {
			continue
		}
		if r.Timestamp.Before(since) {
			continue
		}
		b := truncateBucket(r.Timestamp, bucket)
		dimVal := r.Model
		switch dim {
		case "user":
			if r.Email != "" {
				dimVal = r.Email
			} else {
				dimVal = r.UserID
			}
		case "provider":
			if r.ProviderName != "" {
				dimVal = r.ProviderName
			} else {
				dimVal = r.ProviderID
			}
		}
		k := key{bucket: b.Format(time.RFC3339), dim: dimVal}
		a := merged[k]
		if a == nil {
			a = &Aggregate{Dim: dimVal, Bucket: b,
				Model: r.Model, ProviderID: r.ProviderID, ProviderName: r.ProviderName,
				KeyID: r.KeyID, UserID: r.UserID, Email: r.Email}
			merged[k] = a
		}
		a.Requests++
		a.PromptTokens += r.PromptTokens
		a.CompletionTokens += r.CompletionTokens
		a.TotalTokens += r.TotalTokens
		latencySum[k] += r.LatencyMS
		if r.Status >= 400 {
			a.Errors++
		}
	}
	out := make([]Aggregate, 0, len(merged))
	for k, a := range merged {
		if a.Requests > 0 {
			a.AvgLatencyMS = latencySum[k] / a.Requests
		}
		a.Cost = s.costOf(a.Model, a.PromptTokens, a.TotalTokens)
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Bucket.Equal(out[j].Bucket) {
			return out[i].Dim < out[j].Dim
		}
		return out[i].Bucket.Before(out[j].Bucket)
	})
	return out
}

func truncateBucket(t time.Time, bucket string) time.Time {
	t = t.UTC()
	switch bucket {
	case "hour":
		return t.Truncate(time.Hour)
	case "week":
		wd := (int(t.Weekday()) + 6) % 7 // Monday = 0
		day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
		return day.AddDate(0, 0, -wd)
	case "month":
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	default: // day
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	}
}

// Records returns raw records, filtered by user id (empty = all).
func (s *Service) Records(userID string, since time.Time) []Record {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Record
	for _, r := range s.records {
		if userID != "" && r.UserID != userID {
			continue
		}
		if r.Timestamp.Before(since) {
			continue
		}
		out = append(out, r)
	}
	return out
}
