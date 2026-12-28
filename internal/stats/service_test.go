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

func TestAggregation(t *testing.T) {
	bus := events.NewMemoryBus()
	svc := NewService(bus, "")
	defer svc.Close()

	ts := time.Now().UTC()
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k1", UserID: "u1", Model: "m1", PromptTokens: 10, TotalTokens: 20, LatencyMS: 100, Status: 200, Timestamp: ts})
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k1", UserID: "u1", Model: "m1", PromptTokens: 5, TotalTokens: 10, LatencyMS: 300, Status: 500, Timestamp: ts})
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k2", UserID: "u2", Model: "m1", PromptTokens: 1, TotalTokens: 2, LatencyMS: 50, Status: 200, Timestamp: ts})

	deadline := time.Now().Add(5 * time.Second)
	for len(svc.Aggregates("", time.Time{}, "day")) < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}

	all := svc.Aggregates("", time.Time{}, "day")
	if len(all) != 2 {
		t.Fatalf("aggregates = %d, want 2 (m1/k1, m1/k2)", len(all))
	}
	for _, a := range all {
		if a.KeyID == "k1" {
			if a.Requests != 2 || a.PromptTokens != 15 || a.TotalTokens != 30 || a.Errors != 1 {
				t.Fatalf("k1 aggregate = %+v", a)
			}
			if a.AvgLatencyMS != 200 {
				t.Fatalf("avg latency = %d, want 200", a.AvgLatencyMS)
			}
		}
	}

	own := svc.Aggregates("u2", time.Time{}, "day")
	if len(own) != 1 || own[0].KeyID != "k2" {
		t.Fatalf("user filter = %+v", own)
	}
}

func TestBusEvents(t *testing.T) {
	bus := events.NewMemoryBus()
	got := make(chan string, 1)
	bus.Subscribe("test.event", func(ev events.Event) {
		got <- string(ev.Payload)
	})
	bus.Publish(events.Event{Name: "test.event", Payload: []byte("hello")})
	select {
	case v := <-got:
		if v != "hello" {
			t.Fatalf("payload = %q", v)
		}
	case <-time.After(time.Second):
		t.Fatal("event not delivered")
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
			agg := svc.Aggregates("", time.Time{}, bucket)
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
		agg = svc.Aggregates("", time.Time{}, "day")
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
