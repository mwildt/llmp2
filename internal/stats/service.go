// Package stats implements the usage-stats module: it consumes usage events
// in batches and aggregates them into rollups per hour/day/model/key/user.
package stats

import (
	"encoding/json"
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
}

type aggKey struct {
	day   string
	model string
	keyID string
}

// NewService creates the service and subscribes to usage events on the bus.
func NewService(bus events.Bus) *Service {
	s := &Service{
		aggregates: map[aggKey]Aggregate{},
		in:         make(chan Record, 1024),
		done:       make(chan struct{}),
	}
	go s.writer()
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
		k := aggKey{day: r.Timestamp.UTC().Format("2006-01-02"), model: r.Model, keyID: r.KeyID}
		a := s.aggregates[k]
		a.Model = r.Model
		a.KeyID = r.KeyID
		a.UserID = r.UserID
		a.Bucket, _ = time.Parse("2006-01-02", k.day)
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

// Close stops the batch writer and flushes pending records.
func (s *Service) Close() {
	close(s.done)
}

// Aggregates returns rollups, filtered by user id (empty = all).
func (s *Service) Aggregates(userID string, since time.Time) []Aggregate {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Aggregate
	for _, a := range s.aggregates {
		if userID != "" && a.UserID != userID {
			continue
		}
		if a.Bucket.Before(since) {
			continue
		}
		out = append(out, a)
	}
	return out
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
