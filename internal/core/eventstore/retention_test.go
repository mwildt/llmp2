package eventstore

import (
	"path/filepath"
	"testing"
	"time"
)

func TestRetentionDeletesOldEventsOnSetAndAppend(t *testing.T) {
	store, err := OpenSqlite(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	old := Event{AggregateType: "user", AggregateID: "old", Type: "Old", Payload: []byte(`{}`), OccurredAt: time.Now().Add(-2 * time.Hour)}
	recent := Event{AggregateType: "user", AggregateID: "recent", Type: "Recent", Payload: []byte(`{}`), OccurredAt: time.Now()}
	if err := store.Append(old, recent); err == nil {
		t.Fatal("append across aggregates should fail")
	}
	if err := store.Append(old); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(recent); err != nil {
		t.Fatal(err)
	}
	store.SetRetention(time.Hour)
	events, err := store.All()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].AggregateID != "recent" {
		t.Fatalf("events after retention = %+v", events)
	}
	anotherOld := Event{AggregateType: "user", AggregateID: "another-old", Type: "Old", Payload: []byte(`{}`), OccurredAt: time.Now().Add(-2 * time.Hour)}
	if err := store.Append(anotherOld); err != nil {
		t.Fatal(err)
	}
	events, err = store.All()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].AggregateID != "recent" {
		t.Fatalf("events after append retention = %+v", events)
	}
}
