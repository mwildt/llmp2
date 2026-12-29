package proxy

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestHalfOpenAdmitsOnlyOneProbe(t *testing.T) {
	tracker := NewHealthTracker(HealthOptions{})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tracker.SetClock(func() time.Time { return now })
	for i := 0; i < 5; i++ {
		tracker.Record("m1", true)
	}
	now = now.Add(31 * time.Second)
	allowed, probe := tracker.AcquireRoute("m1")
	if !allowed || !probe {
		t.Fatalf("first probe = allowed %v probe %v", allowed, probe)
	}
	if allowed, _ := tracker.AcquireRoute("m1"); allowed {
		t.Fatal("second concurrent probe was admitted")
	}
	tracker.CancelProbe("m1")
	allowed, probe = tracker.AcquireRoute("m1")
	if !allowed || !probe {
		t.Fatal("cancelled probe did not release the slot")
	}
	tracker.Record("m1", false)
	if status := tracker.Status("m1"); status != StatusUnstable {
		t.Fatalf("status after probe = %s", status)
	}
}

func TestResetStableClearsCounters(t *testing.T) {
	tracker := NewHealthTracker(HealthOptions{})
	tracker.Record("m1", true)
	before := tracker.Report("m1")
	if before.Samples != 1 || before.ConsecFails != 1 {
		t.Fatalf("before reset = %+v", before)
	}
	tracker.Reset("m1")
	after := tracker.Report("m1")
	if after.Status != StatusStable || after.Samples != 0 || after.ConsecFails != 0 || after.ConsecSuccesses != 0 || !after.CooldownUntil.IsZero() {
		t.Fatalf("after reset = %+v", after)
	}
}

func TestHealthProjectionPersistsCompleteChange(t *testing.T) {
	cfg, err := OpenConfigStore(filepath.Join(t.TempDir(), "proxy"))
	if err != nil {
		t.Fatal(err)
	}
	defer cfg.Close()
	change := HealthChange{ModelID: "m1", From: StatusUnstable, To: StatusDown, Reason: "consecutive failures", At: time.Now().UTC()}
	cfg.SaveHealthProjection(change)
	events, err := cfg.Events().All()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("events = %+v", events)
	}
	var stored HealthChange
	if err := json.Unmarshal(events[0].Payload, &stored); err != nil {
		t.Fatal(err)
	}
	if stored != change {
		t.Fatalf("stored change = %+v, want %+v", stored, change)
	}
}
