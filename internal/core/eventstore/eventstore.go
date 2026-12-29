// Package eventstore provides the event sourcing foundation: append-only
// domain events per module with optimistic concurrency, replay and an
// anonymization hook for GDPR erasure.
package eventstore

import "time"

// Event is a persisted domain event.
type Event struct {
	ID            int64     // database id (set by the store on append)
	AggregateType string    // e.g. "user", "api_key", "session"
	AggregateID   string    // e.g. "usr_<hex>"
	Type          string    // e.g. "UserCreated"
	Version       int64     // per-aggregate sequence, starting at 1
	Payload       []byte    // JSON payload; never contains secrets
	OccurredAt    time.Time `json:"-"`
}

// Store is the event store contract implemented on SQLite.
type Store interface {
	// Append persists events in order. Version must either be 0 (auto-assign
	// max+1 per aggregate) or exactly follow the current aggregate version;
	// otherwise ErrConcurrency is returned.
	Append(events ...Event) error

	// Load returns all events of an aggregate ordered by version.
	Load(aggregateID string) ([]Event, error)

	// All returns every event ordered by id (for projection rebuilds).
	All() ([]Event, error)

	// Anonymize rewrites the payloads of all events of one aggregate with the
	// given transform and persists them. Used for user erasure: personal
	// fields are replaced, the event history itself stays intact.
	Anonymize(aggregateType, aggregateID string, transform func(payload []byte) []byte) error

	// Close releases the store's resources.
	Close() error

	SetRetention(retention time.Duration)
}
