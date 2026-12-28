package proxy

import (
	"sync"
	"time"
)

// throttle keeps sliding-window counters for rate limiting (RPM/TPM). Limits
// of 0 mean unlimited. Counters are in-memory; window is one minute.
type throttle struct {
	mu      sync.Mutex
	hits    map[string][]time.Time
	tokens  map[string][]tokenHit
}

type tokenHit struct {
	at     time.Time
	tokens int64
}

func newThrottle() *throttle {
	return &throttle{hits: map[string][]time.Time{}, tokens: map[string][]tokenHit{}}
}

const throttleWindow = time.Minute

// allowRequest records a request for id and reports whether it is within maxRPM.
func (t *throttle) allowRequest(id string, maxRPM int) bool {
	if maxRPM <= 0 {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	t.hits[id] = pruneHits(t.hits[id], now)
	if len(t.hits[id]) >= maxRPM {
		return false
	}
	t.hits[id] = append(t.hits[id], now)
	return true
}

// recordTokens adds consumed tokens to the TPM budget of id.
func (t *throttle) recordTokens(id string, tokens int64) {
	if tokens <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	t.tokens[id] = pruneTokens(t.tokens[id], now)
	t.tokens[id] = append(t.tokens[id], tokenHit{at: now, tokens: tokens})
}

// tokensUsed returns the tokens consumed by id in the current window.
func (t *throttle) tokensUsed(id string) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	t.tokens[id] = pruneTokens(t.tokens[id], now)
	var sum int64
	for _, h := range t.tokens[id] {
		sum += h.tokens
	}
	return sum
}

// retryAfter returns a coarse Retry-After hint for 429 responses.
func (t *throttle) retryAfter() int {
	return 1
}

func pruneHits(hits []time.Time, now time.Time) []time.Time {
	cutoff := now.Add(-throttleWindow)
	out := hits[:0]
	for _, h := range hits {
		if h.After(cutoff) {
			out = append(out, h)
		}
	}
	return out
}

func pruneTokens(hits []tokenHit, now time.Time) []tokenHit {
	cutoff := now.Add(-throttleWindow)
	out := hits[:0]
	for _, h := range hits {
		if h.at.After(cutoff) {
			out = append(out, h)
		}
	}
	return out
}
