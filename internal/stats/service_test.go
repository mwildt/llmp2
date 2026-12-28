package stats

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mwildt/llmp2/internal/core/events"
	"github.com/mwildt/llmp2/internal/proxy"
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
	svc := NewService(bus)
	defer svc.Close()

	ts := time.Now().UTC()
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k1", UserID: "u1", Model: "m1", PromptTokens: 10, TotalTokens: 20, LatencyMS: 100, Status: 200, Timestamp: ts})
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k1", UserID: "u1", Model: "m1", PromptTokens: 5, TotalTokens: 10, LatencyMS: 300, Status: 500, Timestamp: ts})
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k2", UserID: "u2", Model: "m1", PromptTokens: 1, TotalTokens: 2, LatencyMS: 50, Status: 200, Timestamp: ts})

	deadline := time.Now().Add(5 * time.Second)
	for len(svc.Aggregates("", time.Time{})) < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}

	all := svc.Aggregates("", time.Time{})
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

	own := svc.Aggregates("u2", time.Time{})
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
