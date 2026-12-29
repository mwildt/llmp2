package proxy

import (
	"testing"
	"time"
)

func newTestTracker(t *testing.T) (*HealthTracker, *time.Time, chan HealthChange) {
	t.Helper()
	tr := NewHealthTracker(HealthOptions{})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tr.SetClock(func() time.Time { return now })
	changes := make(chan HealthChange, 16)
	tr.OnChange(func(c HealthChange) { changes <- c })
	return tr, &now, changes
}

func expectChange(t *testing.T, ch chan HealthChange, from, to HealthStatus, reason string) {
	t.Helper()
	select {
	case c := <-ch:
		if c.From != from || c.To != to {
			t.Fatalf("change = %+v, want %s -> %s", c, from, to)
		}
		if reason != "" && c.Reason != reason {
			t.Fatalf("change reason = %q, want %q", c.Reason, reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("no change event, want %s -> %s", from, to)
	}
}

func expectSilence(t *testing.T, ch chan HealthChange) {
	t.Helper()
	select {
	case c := <-ch:
		t.Fatalf("unexpected change event: %+v", c)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestHealthStableToUnstableToDown(t *testing.T) {
	tr, _, changes := newTestTracker(t)
	tr.Record("m1", true)
	if got := tr.Status("m1"); got != StatusStable {
		t.Fatalf("1 failure = %s, want stable", got)
	}
	expectSilence(t, changes)
	tr.Record("m1", true)
	if got := tr.Status("m1"); got != StatusUnstable {
		t.Fatalf("2 consecutive failures = %s, want unstable", got)
	}
	expectChange(t, changes, StatusStable, StatusUnstable, "repeated failures")
	for i := 0; i < 3; i++ {
		tr.Record("m1", true)
	}
	if got := tr.Status("m1"); got != StatusDown {
		t.Fatalf("5 consecutive failures = %s, want down", got)
	}
	expectChange(t, changes, StatusUnstable, StatusDown, "consecutive failures")
	if tr.AllowRoute("m1") {
		t.Fatal("down within cooldown: routing must be refused")
	}
	expectSilence(t, changes)
}

func TestHealthWindowRateTurnsUnstable(t *testing.T) {
	tr, _, _ := newTestTracker(t)
	// 5 requests, 2 failures -> rate 0.4 >= 0.3, never 2 consecutive
	for _, fail := range []bool{false, true, false, true, false} {
		tr.Record("m1", fail)
	}
	if got := tr.Status("m1"); got != StatusUnstable {
		t.Fatalf("rate 0.4 in window = %s, want unstable", got)
	}
}

func TestHealthUnstableRecoversToStable(t *testing.T) {
	tr, _, changes := newTestTracker(t)
	tr.Record("m1", true)
	tr.Record("m1", true)
	if tr.Status("m1") != StatusUnstable {
		t.Fatal("want unstable")
	}
	expectChange(t, changes, StatusStable, StatusUnstable, "")
	for i := 0; i < 10; i++ {
		tr.Record("m1", false)
	}
	if got := tr.Status("m1"); got != StatusStable {
		t.Fatalf("after 10 successes = %s, want stable", got)
	}
	expectChange(t, changes, StatusUnstable, StatusStable, "recovered")
}

func TestHealthDownHalfOpenRecovery(t *testing.T) {
	tr, now, changes := newTestTracker(t)
	for i := 0; i < 5; i++ {
		tr.Record("m1", true)
	}
	if tr.Status("m1") != StatusDown {
		t.Fatal("want down")
	}
	expectChange(t, changes, StatusStable, StatusUnstable, "")
	expectChange(t, changes, StatusUnstable, StatusDown, "")
	if tr.AllowRoute("m1") {
		t.Fatal("within cooldown: routing must be refused")
	}
	*now = now.Add(31 * time.Second)
	if !tr.AllowRoute("m1") {
		t.Fatal("after cooldown: probe must be allowed")
	}
	// probe fails -> stays down, cooldown restarts
	if _, changed := tr.Record("m1", true); changed {
		t.Fatal("failed probe must not emit a transition")
	}
	expectSilence(t, changes)
	if tr.Status("m1") != StatusDown {
		t.Fatal("want still down")
	}
	if tr.AllowRoute("m1") {
		t.Fatal("cooldown must have restarted")
	}
	// next probe succeeds -> unstable, never directly stable
	*now = now.Add(31 * time.Second)
	tr.Record("m1", false)
	if got := tr.Status("m1"); got != StatusUnstable {
		t.Fatalf("after successful probe = %s, want unstable", got)
	}
	expectChange(t, changes, StatusDown, StatusUnstable, "probe succeeded")
}

func TestHealthReset(t *testing.T) {
	tr, _, changes := newTestTracker(t)
	for i := 0; i < 5; i++ {
		tr.Record("m1", true)
	}
	if tr.Status("m1") != StatusDown {
		t.Fatal("want down")
	}
	expectChange(t, changes, StatusStable, StatusUnstable, "")
	expectChange(t, changes, StatusUnstable, StatusDown, "")
	tr.Reset("m1")
	if got := tr.Status("m1"); got != StatusStable {
		t.Fatalf("after reset = %s, want stable", got)
	}
	if !tr.AllowRoute("m1") {
		t.Fatal("stable model must be routable")
	}
	expectChange(t, changes, StatusDown, StatusStable, "manual reset")
}

func TestHealthReportAndSeed(t *testing.T) {
	tr, _, _ := newTestTracker(t)
	tr.Record("m1", true)
	tr.Record("m1", true)
	rep := tr.Report("m1")
	if rep.Status != StatusUnstable || rep.ConsecFails != 2 {
		t.Fatalf("report = %+v", rep)
	}
	tr2 := NewHealthTracker(HealthOptions{})
	tr2.Seed("m1", StatusDown, time.Now())
	if got := tr2.Status("m1"); got != StatusDown {
		t.Fatalf("seeded status = %s, want down", got)
	}
}
