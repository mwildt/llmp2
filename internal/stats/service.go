// Package stats implements the usage-stats module: it consumes usage events
// in batches and aggregates them into rollups per hour/day/model/key/user.
package stats

import (
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/mwildt/llmp2/internal/core/events"
	"github.com/mwildt/llmp2/internal/proxy"
)

// Record is a single stored usage row (kept in memory for the MVP).
type Record struct {
	KeyID        string    `json:"key_id"`
	UserID       string    `json:"user_id"`
	Email        string    `json:"email"`
	Model        string    `json:"model"`
	PromptTokens int64     `json:"prompt_tokens"`
	TotalTokens  int64     `json:"total_tokens"`
	LatencyMS    int64     `json:"latency_ms"`
	Status       int       `json:"status"`
	Timestamp    time.Time `json:"timestamp"`
}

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
	Model        string    `json:"model"`
	KeyID        string    `json:"key_id"`
	UserID       string    `json:"user_id"`
	Requests     int64     `json:"requests"`
	PromptTokens int64     `json:"prompt_tokens"`
	TotalTokens  int64     `json:"total_tokens"`
	AvgLatencyMS int64     `json:"avg_latency_ms"`
	Errors       int64     `json:"errors"`
	Cost         float64   `json:"cost"`
	Bucket       time.Time `json:"bucket"`
}

// Service consumes usage events and keeps aggregates in memory.
// Writes are buffered: events land in a channel and are flushed in batches.
type Service struct {
	mu        sync.RWMutex
	records   []Record
	aggregates map[aggKey]Aggregate
	in        chan Record
	done      chan struct{}

	priceMu sync.RWMutex
	prices  map[string]Price

	auditMu sync.RWMutex
	audit   []AuditEntry
}

// AuditEventName is the bus event that carries audit entries.
const AuditEventName = "audit.logged"

type aggKey struct {
	hour  string
	model string
	keyID string
}

// NewService creates the service and subscribes to usage events on the bus.
func NewService(bus events.Bus) *Service {
	s := &Service{
		aggregates: map[aggKey]Aggregate{},
		in:         make(chan Record, 1024),
		done:       make(chan struct{}),
		prices:     map[string]Price{},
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
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append(s.records, batch...)
	for _, r := range batch {
		k := aggKey{hour: r.Timestamp.UTC().Format("2006-01-02T15"), model: r.Model, keyID: r.KeyID}
		a := s.aggregates[k]
		a.Model = r.Model
		a.KeyID = r.KeyID
		a.UserID = r.UserID
		a.Bucket, _ = time.Parse("2006-01-02T15", k.hour)
		a.Requests++
		a.PromptTokens += r.PromptTokens
		a.TotalTokens += r.TotalTokens
		a.AvgLatencyMS = (a.AvgLatencyMS*(a.Requests-1) + r.LatencyMS) / a.Requests
		if r.Status >= 400 {
			a.Errors++
		}
		s.aggregates[k] = a
	}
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

// Close stops the batch writer and flushes pending records.
func (s *Service) Close() {
	close(s.done)
}

// Aggregates returns rollups merged into the requested bucket
// (hour, day, week, month; default day), filtered by user id (empty = all).
func (s *Service) Aggregates(userID string, since time.Time, bucket string) []Aggregate {
	s.mu.RLock()
	hourly := make([]Aggregate, 0, len(s.aggregates))
	for _, a := range s.aggregates {
		if userID != "" && a.UserID != userID {
			continue
		}
		if a.Bucket.Before(since) {
			continue
		}
		hourly = append(hourly, a)
	}
	s.mu.RUnlock()

	type mergeKey struct {
		bucket string
		model  string
		keyID  string
	}
	merged := map[mergeKey]Aggregate{}
	for _, a := range hourly {
		b := truncateBucket(a.Bucket, bucket)
		k := mergeKey{bucket: b.Format(time.RFC3339), model: a.Model, keyID: a.KeyID}
		m := merged[k]
		m.Model = a.Model
		m.KeyID = a.KeyID
		m.UserID = a.UserID
		m.Bucket = b
		m.Requests += a.Requests
		m.PromptTokens += a.PromptTokens
		m.TotalTokens += a.TotalTokens
		if m.Requests > 0 {
			m.AvgLatencyMS = (m.AvgLatencyMS*(m.Requests-a.Requests) + a.AvgLatencyMS*a.Requests) / m.Requests
		}
		m.Errors += a.Errors
		m.Cost = s.costOf(m.Model, m.PromptTokens, m.TotalTokens)
		merged[k] = m
	}
	out := make([]Aggregate, 0, len(merged))
	for _, m := range merged {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Bucket.Equal(out[j].Bucket) {
			return out[i].Model < out[j].Model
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
