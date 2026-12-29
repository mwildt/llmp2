// Health tracking for upstream models: stable / unstable / down with
// half-open recovery (see docs/plan-modell-status.md).
package proxy

import (
	"sync"
	"time"
)

// HealthStatus of an upstream model.
type HealthStatus string

const (
	StatusStable   HealthStatus = "stable"
	StatusUnstable HealthStatus = "unstable"
	StatusDown     HealthStatus = "down"
)

// Health defaults (overridable via HealthOptions).
const (
	healthWindow           = 20
	healthFailsDown        = 5
	healthUnstableFailRate = 0.3
	healthUnstableMinReqs  = 5
	healthSuccessesStable  = 10
	healthStableFailRate   = 0.1
	healthStableMinReqs    = 10
	healthCooldown         = 30 * time.Second
)

// HealthOptions configures the thresholds of a HealthTracker.
type HealthOptions struct {
	Window           int
	FailsDown        int
	UnstableFailRate float64
	SuccessesStable  int
	Cooldown         time.Duration
}

// HealthReport is the current evaluation of one model.
type HealthReport struct {
	ModelID         string       `json:"model_id"`
	Status          HealthStatus `json:"status"`
	FailRate        float64      `json:"fail_rate"`
	Samples         int          `json:"samples"`
	ConsecFails     int          `json:"consec_fails"`
	ConsecSuccesses int          `json:"consec_successes"`
	CooldownUntil   time.Time    `json:"cooldown_until,omitempty"`
	LastChange      time.Time    `json:"last_change"`
	Reason          string       `json:"reason"`
}

// HealthChange is emitted on every status transition.
type HealthChange struct {
	ModelID string       `json:"model_id"`
	From    HealthStatus `json:"from"`
	To      HealthStatus `json:"to"`
	Reason  string       `json:"reason"`
	At      time.Time    `json:"at"`
}

type modelHealth struct {
	status        HealthStatus
	window        []bool // true = failure
	consecFails   int
	consecOK      int
	cooldownUntil time.Time
	lastChange    time.Time
	reason        string
	probeInFlight bool
}

// HealthTracker evaluates per-request outcomes into model health states.
// It is safe for concurrent use.
type HealthTracker struct {
	mu       sync.Mutex
	opt      HealthOptions
	states   map[string]*modelHealth
	now      func() time.Time
	onChange func(HealthChange)
}

// NewHealthTracker builds a tracker with defaults for zero-valued options.
func NewHealthTracker(opt HealthOptions) *HealthTracker {
	if opt.Window <= 0 {
		opt.Window = healthWindow
	}
	if opt.FailsDown <= 0 {
		opt.FailsDown = healthFailsDown
	}
	if opt.UnstableFailRate <= 0 {
		opt.UnstableFailRate = healthUnstableFailRate
	}
	if opt.SuccessesStable <= 0 {
		opt.SuccessesStable = healthSuccessesStable
	}
	if opt.Cooldown <= 0 {
		opt.Cooldown = healthCooldown
	}
	return &HealthTracker{
		opt:    opt,
		states: map[string]*modelHealth{},
		now:    time.Now,
	}
}

// OnChange registers the transition notifier.
func (t *HealthTracker) OnChange(fn func(HealthChange)) {
	t.mu.Lock()
	t.onChange = fn
	t.mu.Unlock()
}

// SetClock overrides the time source (tests).
func (t *HealthTracker) SetClock(fn func() time.Time) {
	t.mu.Lock()
	t.now = fn
	t.mu.Unlock()
}

func (t *HealthTracker) state(modelID string) *modelHealth {
	st, ok := t.states[modelID]
	if !ok {
		st = &modelHealth{status: StatusStable, lastChange: t.now()}
		t.states[modelID] = st
	}
	return st
}

// Status returns the current status of a model (stable if unknown).
func (t *HealthTracker) Status(modelID string) HealthStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state(modelID).status
}

// Seed restores a persisted status (startup); counters start fresh.
func (t *HealthTracker) Seed(modelID string, status HealthStatus, at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if status != StatusStable && status != StatusUnstable && status != StatusDown {
		return
	}
	t.states[modelID] = &modelHealth{status: status, lastChange: at, reason: "restored"}
}

// Reset force-sets a model back to stable and clears all counters.
func (t *HealthTracker) Reset(modelID string) HealthChange {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.state(modelID)
	ch := HealthChange{ModelID: modelID, From: st.status, To: StatusStable, Reason: "manual reset", At: t.now()}
	st.window = nil
	st.consecFails, st.consecOK = 0, 0
	st.cooldownUntil = time.Time{}
	st.probeInFlight = false
	if st.status != StatusStable {
		st.status = StatusStable
		st.lastChange = ch.At
		st.reason = ch.Reason
		t.notifyLocked(ch)
	}
	return ch
}

// AllowRoute decides whether a model may serve a request. Down models are
// refused unless the cooldown has expired: then a single half-open probe is
// admitted (recovery down -> unstable on success, back to down on failure).
func (t *HealthTracker) AllowRoute(modelID string) bool {
	allowed, _ := t.AcquireRoute(modelID)
	return allowed
}

func (t *HealthTracker) AcquireRoute(modelID string) (bool, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.state(modelID)
	if st.status != StatusDown {
		return true, false
	}
	if st.probeInFlight || t.now().Before(st.cooldownUntil) {
		return false, false
	}
	st.probeInFlight = true
	return true, true
}

func (t *HealthTracker) CancelProbe(modelID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.state(modelID)
	st.probeInFlight = false
}

// Record feeds one request outcome (failure = transport error / 429 / 5xx)
// into the state machine and returns any transition that occurred.
func (t *HealthTracker) Record(modelID string, failure bool) (HealthChange, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.state(modelID)
	now := t.now()
	if st.status == StatusDown {
		st.probeInFlight = false
		if failure {
			st.cooldownUntil = now.Add(t.opt.Cooldown)
			return HealthChange{}, false
		}
		// successful probe: down -> unstable (never directly stable)
		ch := t.transitionLocked(st, modelID, StatusUnstable, "probe succeeded", now)
		return ch, true
	}
	st.window = append(st.window, failure)
	if len(st.window) > t.opt.Window {
		st.window = st.window[len(st.window)-t.opt.Window:]
	}
	if failure {
		st.consecFails++
		st.consecOK = 0
	} else {
		st.consecOK++
		st.consecFails = 0
	}
	rate := failRateLocked(st)
	if failure && st.consecFails >= t.opt.FailsDown {
		ch := t.transitionLocked(st, modelID, StatusDown, "consecutive failures", now)
		st.cooldownUntil = now.Add(t.opt.Cooldown)
		return ch, true
	}
	if st.status == StatusStable &&
		(failure && st.consecFails >= 2 || rate >= t.opt.UnstableFailRate && len(st.window) >= healthUnstableMinReqs) {
		return t.transitionLocked(st, modelID, StatusUnstable, "repeated failures", now), true
	}
	if !failure && st.status == StatusUnstable &&
		(st.consecOK >= t.opt.SuccessesStable || (rate < healthStableFailRate && len(st.window) >= healthStableMinReqs)) {
		return t.transitionLocked(st, modelID, StatusStable, "recovered", now), true
	}
	return HealthChange{}, false
}

func (t *HealthTracker) transitionLocked(st *modelHealth, modelID string, to HealthStatus, reason string, now time.Time) HealthChange {
	ch := HealthChange{ModelID: modelID, From: st.status, To: to, Reason: reason, At: now}
	st.status = to
	st.lastChange = now
	st.reason = reason
	if to != StatusUnstable {
		// an unstable model must keep its failure counters so it can still
		// reach the down threshold
		st.consecFails, st.consecOK = 0, 0
	}
	if to == StatusDown {
		st.window = nil
	}
	t.notifyLocked(ch)
	return ch
}

func (t *HealthTracker) notifyLocked(ch HealthChange) {
	if t.onChange != nil {
		t.onChange(ch)
	}
}

func failRateLocked(st *modelHealth) float64 {
	if len(st.window) == 0 {
		return 0
	}
	fails := 0
	for _, f := range st.window {
		if f {
			fails++
		}
	}
	return float64(fails) / float64(len(st.window))
}

// Report returns the current evaluation of one model.
func (t *HealthTracker) Report(modelID string) HealthReport {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.state(modelID)
	return HealthReport{
		ModelID:         modelID,
		Status:          st.status,
		FailRate:        failRateLocked(st),
		Samples:         len(st.window),
		ConsecFails:     st.consecFails,
		ConsecSuccesses: st.consecOK,
		CooldownUntil:   st.cooldownUntil,
		LastChange:      st.lastChange,
		Reason:          st.reason,
	}
}

// Reports returns the evaluations of all known models.
func (t *HealthTracker) Reports() []HealthReport {
	t.mu.Lock()
	ids := make([]string, 0, len(t.states))
	for id := range t.states {
		ids = append(ids, id)
	}
	t.mu.Unlock()
	out := make([]HealthReport, 0, len(ids))
	for _, id := range ids {
		out = append(out, t.Report(id))
	}
	return out
}
