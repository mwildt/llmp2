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

	"github.com/mwildt/llmp2/internal/auth"
	"github.com/mwildt/llmp2/internal/core/events"
	"github.com/mwildt/llmp2/internal/proxy"
	_ "modernc.org/sqlite"
)

type Record struct {
	KeyID            string    `json:"key_id"`
	UserID           string    `json:"user_id"`
	Model            string    `json:"model"`
	ProviderID       string    `json:"provider_id"`
	ProviderName     string    `json:"provider_name"`
	UpstreamModel    string    `json:"upstream_model"`
	PromptTokens     int64     `json:"prompt_tokens"`
	CompletionTokens int64     `json:"completion_tokens"`
	TotalTokens      int64     `json:"total_tokens"`
	LatencyMS        int64     `json:"latency_ms"`
	Status           int       `json:"status"`
	Stream           bool      `json:"stream"`
	Timestamp        time.Time `json:"timestamp"`
}

const recordSchema = `
CREATE TABLE IF NOT EXISTS records (
	id                INTEGER PRIMARY KEY AUTOINCREMENT,
	timestamp         TIMESTAMP NOT NULL,
	user_id           TEXT NOT NULL,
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
CREATE TABLE IF NOT EXISTS prices (
	model             TEXT PRIMARY KEY,
	prompt_per_1m     REAL NOT NULL,
	completion_per_1m REAL NOT NULL
);
CREATE TABLE IF NOT EXISTS audit (
	id     INTEGER PRIMARY KEY AUTOINCREMENT,
	at     TIMESTAMP NOT NULL,
	actor  TEXT NOT NULL,
	action TEXT NOT NULL,
	target TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_at ON audit (at);
CREATE TABLE IF NOT EXISTS erased_users (
	user_id TEXT PRIMARY KEY
);
`

type AuditEntry struct {
	At     time.Time `json:"at"`
	Actor  string    `json:"actor"`
	Action string    `json:"action"`
	Target string    `json:"target"`
}

type Price struct {
	Model           string  `json:"model"`
	PromptPer1M     float64 `json:"prompt_per_1m"`
	CompletionPer1M float64 `json:"completion_per_1m"`
}

type Aggregate struct {
	Dim              string    `json:"dim"`
	Model            string    `json:"model"`
	ProviderID       string    `json:"provider_id"`
	ProviderName     string    `json:"provider_name"`
	KeyID            string    `json:"key_id"`
	UserID           string    `json:"user_id"`
	Requests         int64     `json:"requests"`
	PromptTokens     int64     `json:"prompt_tokens"`
	CompletionTokens int64     `json:"completion_tokens"`
	TotalTokens      int64     `json:"total_tokens"`
	AvgLatencyMS     int64     `json:"avg_latency_ms"`
	Errors           int64     `json:"errors"`
	Cost             float64   `json:"cost"`
	Bucket           time.Time `json:"bucket"`
}

type Options struct {
	UsageRetention time.Duration
	AuditRetention time.Duration
}

type Service struct {
	mu         sync.RWMutex
	records    []Record
	erased     map[string]struct{}
	in         chan Record
	done       chan struct{}
	writerDone chan struct{}
	closeOnce  sync.Once
	db         *sql.DB
	jsonlPath  string
	persistMu  sync.Mutex
	options    Options

	priceMu sync.RWMutex
	prices  map[string]Price

	auditMu sync.RWMutex
	audit   []AuditEntry
}

const AuditEventName = "audit.logged"

func NewService(bus events.Bus, dir string, options ...Options) *Service {
	var opt Options
	if len(options) > 0 {
		opt = options[0]
	}
	s := &Service{
		in:         make(chan Record, 1024),
		done:       make(chan struct{}),
		writerDone: make(chan struct{}),
		erased:     map[string]struct{}{},
		prices:     map[string]Price{},
		options:    opt,
	}
	if dir != "" {
		if err := s.openPersistence(dir); err != nil {
			s.closePersistence()
			s.records = nil
			s.erased = map[string]struct{}{}
			s.prices = map[string]Price{}
			s.audit = nil
		}
	}
	bus.Subscribe(AuditEventName, func(ev events.Event) {
		var a AuditEntry
		if err := json.Unmarshal(ev.Payload, &a); err != nil {
			return
		}
		s.addAudit(a)
	})
	bus.Subscribe(proxy.UsageEventName, func(ev events.Event) {
		var r Record
		if err := json.Unmarshal(ev.Payload, &r); err != nil {
			return
		}
		s.mu.RLock()
		_, erased := s.erased[r.UserID]
		s.mu.RUnlock()
		if erased {
			return
		}
		select {
		case s.in <- r:
		default:
		}
	})
	go s.writer()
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
	if err := migrateRecords(db); err != nil {
		db.Close()
		return err
	}
	s.db = db
	s.jsonlPath = filepath.Join(dir, "usage.jsonl")
	if err := s.loadPersistence(); err != nil {
		return err
	}
	return s.ApplyRetention(time.Now().UTC())
}

func migrateRecords(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(records)`)
	if err != nil {
		return err
	}
	hasEmail := false
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, typ string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &primaryKey); err != nil {
			return err
		}
		if name == "email" {
			hasEmail = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if hasEmail {
		_, err = db.Exec(`ALTER TABLE records DROP COLUMN email`)
	}
	return err
}

func (s *Service) loadPersistence() error {
	rows, err := s.db.Query(`SELECT timestamp, user_id, key_id, model, provider_id, provider_name, upstream_model,
		prompt_tokens, completion_tokens, total_tokens, latency_ms, status, stream FROM records ORDER BY id`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var r Record
		var stream int
		if err := rows.Scan(&r.Timestamp, &r.UserID, &r.KeyID, &r.Model, &r.ProviderID, &r.ProviderName, &r.UpstreamModel,
			&r.PromptTokens, &r.CompletionTokens, &r.TotalTokens, &r.LatencyMS, &r.Status, &stream); err != nil {
			rows.Close()
			return err
		}
		r.Stream = stream == 1
		s.records = append(s.records, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	priceRows, err := s.db.Query(`SELECT model, prompt_per_1m, completion_per_1m FROM prices`)
	if err != nil {
		return err
	}
	for priceRows.Next() {
		var p Price
		if err := priceRows.Scan(&p.Model, &p.PromptPer1M, &p.CompletionPer1M); err != nil {
			priceRows.Close()
			return err
		}
		s.prices[p.Model] = p
	}
	priceRows.Close()
	if err := priceRows.Err(); err != nil {
		return err
	}

	auditRows, err := s.db.Query(`SELECT at, actor, action, target FROM audit ORDER BY id`)
	if err != nil {
		return err
	}
	for auditRows.Next() {
		var a AuditEntry
		if err := auditRows.Scan(&a.At, &a.Actor, &a.Action, &a.Target); err != nil {
			auditRows.Close()
			return err
		}
		s.audit = append(s.audit, a)
	}
	auditRows.Close()
	if err := auditRows.Err(); err != nil {
		return err
	}

	erasedRows, err := s.db.Query(`SELECT user_id FROM erased_users`)
	if err != nil {
		return err
	}
	for erasedRows.Next() {
		var userID string
		if err := erasedRows.Scan(&userID); err != nil {
			erasedRows.Close()
			return err
		}
		s.erased[userID] = struct{}{}
	}
	erasedRows.Close()
	return erasedRows.Err()
}

func (s *Service) closePersistence() {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	if s.db != nil {
		s.db.Close()
		s.db = nil
	}
	s.jsonlPath = ""
}

func (s *Service) Close() {
	s.closeOnce.Do(func() {
		close(s.done)
		<-s.writerDone
		s.closePersistence()
	})
}

func (s *Service) writer() {
	defer close(s.writerDone)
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
	retentionTick := time.NewTicker(time.Hour)
	defer retentionTick.Stop()
	for {
		select {
		case r := <-s.in:
			batch = append(batch, r)
			if len(batch) >= 64 {
				flush()
			}
		case <-tick.C:
			flush()
		case now := <-retentionTick.C:
			flush()
			_ = s.ApplyRetention(now)
		case <-s.done:
			flush()
			return
		}
	}
}

func (s *Service) store(batch []Record) {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	filtered := batch[:0]
	for _, r := range batch {
		if _, erased := s.erased[r.UserID]; !erased {
			filtered = append(filtered, r)
		}
	}
	if len(filtered) == 0 {
		return
	}
	_ = s.persistLocked(filtered)
	s.records = append(s.records, filtered...)
}

func (s *Service) persistLocked(batch []Record) error {
	if s.db != nil {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		stmt, err := tx.Prepare(`INSERT INTO records
			(timestamp, user_id, key_id, model, provider_id, provider_name, upstream_model,
			 prompt_tokens, completion_tokens, total_tokens, latency_ms, status, stream)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		for _, r := range batch {
			stream := 0
			if r.Stream {
				stream = 1
			}
			if _, err := stmt.Exec(r.Timestamp, r.UserID, r.KeyID, r.Model, r.ProviderID, r.ProviderName, r.UpstreamModel,
				r.PromptTokens, r.CompletionTokens, r.TotalTokens, r.LatencyMS, r.Status, stream); err != nil {
				stmt.Close()
				return err
			}
		}
		if err := stmt.Close(); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	if s.jsonlPath != "" {
		file, err := os.OpenFile(s.jsonlPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		encoder := json.NewEncoder(file)
		for _, r := range batch {
			if err := encoder.Encode(r); err != nil {
				file.Close()
				return err
			}
		}
		return file.Close()
	}
	return nil
}

func (s *Service) addAudit(a AuditEntry) {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.auditMu.Lock()
	defer s.auditMu.Unlock()
	if s.db != nil {
		if _, err := s.db.Exec(`INSERT INTO audit (at, actor, action, target) VALUES (?, ?, ?, ?)`, a.At, a.Actor, a.Action, a.Target); err != nil {
			return
		}
	}
	s.audit = append(s.audit, a)
}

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

func (s *Service) SetPrice(p Price) error {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.priceMu.Lock()
	defer s.priceMu.Unlock()
	if s.db != nil {
		if _, err := s.db.Exec(`INSERT INTO prices (model, prompt_per_1m, completion_per_1m) VALUES (?, ?, ?)
			ON CONFLICT(model) DO UPDATE SET prompt_per_1m = excluded.prompt_per_1m, completion_per_1m = excluded.completion_per_1m`,
			p.Model, p.PromptPer1M, p.CompletionPer1M); err != nil {
			return err
		}
	}
	s.prices[p.Model] = p
	return nil
}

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
			dimVal = r.UserID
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
			a = &Aggregate{Dim: dimVal, Bucket: b, Model: r.Model, ProviderID: r.ProviderID,
				ProviderName: r.ProviderName, KeyID: r.KeyID, UserID: r.UserID}
			merged[k] = a
		}
		a.Requests++
		a.PromptTokens += r.PromptTokens
		a.CompletionTokens += r.CompletionTokens
		a.TotalTokens += r.TotalTokens
		a.Cost += s.costOf(r.Model, r.PromptTokens, r.TotalTokens)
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
		wd := (int(t.Weekday()) + 6) % 7
		day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
		return day.AddDate(0, 0, -wd)
	case "month":
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	default:
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	}
}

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

func (s *Service) DeleteUser(userID, email string) error {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	var result error
	if s.db != nil {
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO erased_users (user_id) VALUES (?)`, userID); err != nil {
			result = err
		}
		if _, err := s.db.Exec(`DELETE FROM records WHERE user_id = ?`, userID); err != nil {
			result = err
		}
		if email != "" {
			if _, err := s.db.Exec(`UPDATE audit SET actor = ? WHERE actor = ?`, auth.RedactedEmail, email); err != nil {
				result = err
			}
		}
	}
	s.mu.Lock()
	s.erased[userID] = struct{}{}
	kept := s.records[:0]
	for _, r := range s.records {
		if r.UserID != userID {
			kept = append(kept, r)
		}
	}
	s.records = kept
	err := s.rewriteJSONLLocked()
	s.mu.Unlock()
	if err != nil {
		result = err
	}
	if email != "" {
		s.auditMu.Lock()
		for i := range s.audit {
			if s.audit[i].Actor == email {
				s.audit[i].Actor = auth.RedactedEmail
			}
		}
		s.auditMu.Unlock()
	}
	return result
}

func (s *Service) ApplyRetention(now time.Time) error {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	var result error
	if s.db != nil && s.options.UsageRetention > 0 {
		if _, err := s.db.Exec(`DELETE FROM records WHERE timestamp < ?`, now.Add(-s.options.UsageRetention)); err != nil {
			result = err
		}
	}
	if s.db != nil && s.options.AuditRetention > 0 {
		if _, err := s.db.Exec(`DELETE FROM audit WHERE at < ?`, now.Add(-s.options.AuditRetention)); err != nil {
			result = err
		}
	}
	s.mu.Lock()
	if s.options.UsageRetention > 0 {
		cutoff := now.Add(-s.options.UsageRetention)
		kept := s.records[:0]
		for _, r := range s.records {
			if !r.Timestamp.Before(cutoff) {
				kept = append(kept, r)
			}
		}
		s.records = kept
	}
	err := s.rewriteJSONLLocked()
	s.mu.Unlock()
	if err != nil {
		result = err
	}
	if s.options.AuditRetention > 0 {
		cutoff := now.Add(-s.options.AuditRetention)
		s.auditMu.Lock()
		kept := s.audit[:0]
		for _, a := range s.audit {
			if !a.At.Before(cutoff) {
				kept = append(kept, a)
			}
		}
		s.audit = kept
		s.auditMu.Unlock()
	}
	return result
}

func (s *Service) rewriteJSONLLocked() error {
	if s.jsonlPath == "" {
		return nil
	}
	temporary := s.jsonlPath + ".tmp"
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(file)
	for _, r := range s.records {
		if err := encoder.Encode(r); err != nil {
			file.Close()
			return err
		}
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary, s.jsonlPath); err != nil {
		return err
	}
	return nil
}
