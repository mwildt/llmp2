package stats

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mwildt/llmp2/internal/core/events"
	"github.com/mwildt/llmp2/internal/proxy"
	_ "modernc.org/sqlite"
)

func publishUsage(t *testing.T, bus events.Bus, u proxy.UsageEvent) {
	t.Helper()
	payload, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	bus.Publish(events.Event{Name: proxy.UsageEventName, Payload: payload})
}

func TestAggregationByDimension(t *testing.T) {
	bus := events.NewMemoryBus()
	svc := NewService(bus, "")
	defer svc.Close()

	ts := time.Now().UTC()
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k1", UserID: "u1", Email: "a@x.de", Model: "openai/gpt-4o",
		ProviderID: "p1", ProviderName: "OpenAI", UpstreamModel: "gpt-4o",
		PromptTokens: 10, TotalTokens: 20, LatencyMS: 100, Status: 200, Timestamp: ts})
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k1", UserID: "u1", Email: "a@x.de", Model: "openai/gpt-4o",
		ProviderID: "p1", ProviderName: "OpenAI", UpstreamModel: "gpt-4o",
		PromptTokens: 5, TotalTokens: 10, LatencyMS: 300, Status: 500, Timestamp: ts})
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k2", UserID: "u2", Email: "b@x.de", Model: "ollama/llama3",
		ProviderID: "p2", ProviderName: "Ollama", UpstreamModel: "llama3",
		PromptTokens: 1, TotalTokens: 2, LatencyMS: 50, Status: 200, Timestamp: ts})

	waitFor := func(dim string) []Aggregate {
		deadline := time.Now().Add(5 * time.Second)
		for {
			agg := svc.Aggregates("", time.Time{}, "day", dim)
			if len(agg) > 0 || time.Now().After(deadline) {
				return agg
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	// dimension model: two groups (openai/gpt-4o, ollama/llama3)
	byModel := waitFor("model")
	if len(byModel) != 2 {
		t.Fatalf("dim=model -> %d groups, want 2: %+v", len(byModel), byModel)
	}
	var gpt Aggregate
	for _, a := range byModel {
		if a.Dim == "openai/gpt-4o" {
			gpt = a
		}
	}
	if gpt.Requests != 2 || gpt.PromptTokens != 15 || gpt.TotalTokens != 30 || gpt.Errors != 1 || gpt.AvgLatencyMS != 200 {
		t.Fatalf("gpt aggregate = %+v", gpt)
	}

	// dimension user: two groups (a@x.de, b@x.de)
	byUser := waitFor("user")
	if len(byUser) != 2 || byUser[0].Dim != "a@x.de" || byUser[1].Dim != "b@x.de" {
		t.Fatalf("dim=user -> %+v", byUser)
	}

	// dimension provider: two groups (OpenAI, Ollama)
	byProvider := waitFor("provider")
	if len(byProvider) != 2 || byProvider[0].Dim != "Ollama" || byProvider[1].Dim != "OpenAI" {
		t.Fatalf("dim=provider -> %+v", byProvider)
	}

	// user filter
	own := svc.Aggregates("u2", time.Time{}, "day", "user")
	if len(own) != 1 || own[0].Dim != "b@x.de" {
		t.Fatalf("user filter -> %+v", own)
	}
}

func TestBucketAggregation(t *testing.T) {
	bus := events.NewMemoryBus()
	svc := NewService(bus, "")
	defer svc.Close()

	base := time.Date(2026, 1, 5, 10, 30, 0, 0, time.UTC) // Monday
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k1", UserID: "u1", Model: "m1", TotalTokens: 5, LatencyMS: 100, Status: 200, Timestamp: base})
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k1", UserID: "u1", Model: "m1", TotalTokens: 5, LatencyMS: 300, Status: 200, Timestamp: base.Add(2 * time.Hour)})

	waitFor := func(bucket string) []Aggregate {
		deadline := time.Now().Add(5 * time.Second)
		for {
			agg := svc.Aggregates("", time.Time{}, bucket, "model")
			if len(agg) > 0 || time.Now().After(deadline) {
				return agg
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	if agg := waitFor("hour"); len(agg) != 2 {
		t.Fatalf("hour buckets = %d, want 2", len(agg))
	}
	if agg := waitFor("day"); len(agg) != 1 || agg[0].Requests != 2 || agg[0].TotalTokens != 10 || agg[0].AvgLatencyMS != 200 {
		t.Fatalf("day bucket = %+v", agg)
	}
	if agg := waitFor("week"); len(agg) != 1 || agg[0].Bucket.Weekday() != time.Monday {
		t.Fatalf("week bucket = %+v", agg)
	}
	// month bucket truncates to the 1st
	if agg := waitFor("month"); len(agg) != 1 || agg[0].Bucket.Day() != 1 {
		t.Fatalf("month bucket = %+v", agg)
	}
}

func TestCostTracking(t *testing.T) {
	bus := events.NewMemoryBus()
	svc := NewService(bus, "")
	defer svc.Close()
	svc.SetPrice(Price{Model: "m1", PromptPer1M: 1, CompletionPer1M: 2}) // 1 / 2 credits per 1M

	base := time.Date(2026, 1, 5, 10, 30, 0, 0, time.UTC)
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k1", UserID: "u1", Model: "m1", PromptTokens: 100000, TotalTokens: 200000, LatencyMS: 10, Status: 200, Timestamp: base})
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k1", UserID: "u1", Model: "m1", PromptTokens: 50000, TotalTokens: 100000, LatencyMS: 10, Status: 200, Timestamp: base})

	deadline := time.Now().Add(5 * time.Second)
	var agg []Aggregate
	for len(agg) == 0 && time.Now().Before(deadline) {
		agg = svc.Aggregates("", time.Time{}, "day", "model")
		time.Sleep(20 * time.Millisecond)
	}
	if len(agg) != 1 {
		t.Fatalf("aggregates = %d", len(agg))
	}
	// prompt: 150k/1M * 1 = 0.15; completion: 150k/1M * 2 = 0.3 -> 0.45
	if diff := agg[0].Cost - 0.45; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("cost = %f, want 0.45", agg[0].Cost)
	}

	// unpriced model costs 0
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k1", UserID: "u1", Model: "m2", TotalTokens: 999, Timestamp: base})
	if ps := svc.Prices(); len(ps) != 1 || ps[0].Model != "m1" {
		t.Fatalf("prices = %+v", ps)
	}
}

func TestPersistenceSQLiteAndJSONL(t *testing.T) {
	dir := t.TempDir()
	bus := events.NewMemoryBus()
	svc := NewService(bus, dir)

	ts := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	publishUsage(t, bus, proxy.UsageEvent{
		KeyID: "key_1", UserID: "usr_1", Email: "max@x.de",
		Model: "openai/gpt-4o", ProviderID: "prv_1", ProviderName: "OpenAI", UpstreamModel: "gpt-4o",
		PromptTokens: 11, CompletionTokens: 7, TotalTokens: 18,
		LatencyMS: 123, Status: 200, Stream: true, Timestamp: ts,
	})

	deadline := time.Now().Add(5 * time.Second)
	for len(svc.Records("", time.Time{})) < 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	svc.Close()

	// JSONL: eine zeile mit allen feldern
	raw, err := os.ReadFile(filepath.Join(dir, "usage.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("jsonl lines = %d", len(lines))
	}
	var rec Record
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Model != "openai/gpt-4o" || rec.ProviderName != "OpenAI" || rec.UpstreamModel != "gpt-4o" ||
		rec.Email != "max@x.de" || rec.KeyID != "key_1" || rec.UserID != "usr_1" ||
		rec.PromptTokens != 11 || rec.CompletionTokens != 7 || rec.TotalTokens != 18 ||
		rec.LatencyMS != 123 || rec.Status != 200 || !rec.Stream {
		t.Fatalf("jsonl record = %+v", rec)
	}

	// SQLite: eine row mit allen spalten
	db, err := sql.Open("sqlite", filepath.Join(dir, "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var (
		gotUserID, gotEmail, gotKeyID, gotModel, gotProviderID, gotProviderName, gotUpstream string
		gotPrompt, gotCompletion, gotTotal, gotLatency, gotStatus, gotStream                  int64
	)
	err = db.QueryRow(`SELECT user_id, email, key_id, model, provider_id, provider_name, upstream_model,
		prompt_tokens, completion_tokens, total_tokens, latency_ms, status, stream FROM records`).Scan(
		&gotUserID, &gotEmail, &gotKeyID, &gotModel, &gotProviderID, &gotProviderName, &gotUpstream,
		&gotPrompt, &gotCompletion, &gotTotal, &gotLatency, &gotStatus, &gotStream)
	if err != nil {
		t.Fatal(err)
	}
	if gotUserID != "usr_1" || gotEmail != "max@x.de" || gotKeyID != "key_1" || gotModel != "openai/gpt-4o" ||
		gotProviderID != "prv_1" || gotProviderName != "OpenAI" || gotUpstream != "gpt-4o" ||
		gotPrompt != 11 || gotCompletion != 7 || gotTotal != 18 || gotLatency != 123 || gotStatus != 200 || gotStream != 1 {
		t.Fatalf("sqlite row = %s %s %s %s %s %s %s %d %d %d %d %d %d",
			gotUserID, gotEmail, gotKeyID, gotModel, gotProviderID, gotProviderName, gotUpstream,
			gotPrompt, gotCompletion, gotTotal, gotLatency, gotStatus, gotStream)
	}
}
