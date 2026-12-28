// Package events defines the asynchronous event bus used for fire-and-forget
// communication between modules (usage events, audit events, cache invalidation).
package events

import "sync"

// Event is a named message with a JSON payload.
type Event struct {
	Name    string
	Payload []byte
}

// Handler processes a published event.
type Handler func(Event)

// Bus is the event bus contract. The in-memory implementation is safe for
// concurrent use; it can be replaced by a NATS-backed one without interface changes.
type Bus interface {
	Publish(Event)
	Subscribe(name string, handler Handler)
}

type memBus struct {
	mu       sync.RWMutex
	handlers map[string][]Handler
}

// NewMemoryBus returns an in-memory Bus. Handlers run in their own goroutine.
func NewMemoryBus() Bus {
	return &memBus{handlers: map[string][]Handler{}}
}

func (b *memBus) Subscribe(name string, handler Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[name] = append(b.handlers[name], handler)
}

func (b *memBus) Publish(ev Event) {
	b.mu.RLock()
	handlers := b.handlers[ev.Name]
	b.mu.RUnlock()
	for _, h := range handlers {
		go h(ev)
	}
}
