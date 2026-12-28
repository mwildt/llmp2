package eventstore

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func openTest(t *testing.T) *Sqlite {
	t.Helper()
	dir, err := os.MkdirTemp("", "es")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	s, err := OpenSqlite(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestAppendLoadVersioning(t *testing.T) {
	s := openTest(t)
	err := s.Append(
		Event{AggregateType: "user", AggregateID: "usr_1", Type: "UserCreated", Payload: []byte(`{"a":1}`)},
		Event{AggregateType: "user", AggregateID: "usr_1", Type: "AuthoritiesChanged", Payload: []byte(`{"a":2}`)},
	)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := s.Load("usr_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 || evs[0].Version != 1 || evs[1].Version != 2 {
		t.Fatalf("events = %+v", evs)
	}
	if evs[0].OccurredAt.IsZero() {
		t.Fatal("OccurredAt not set")
	}

	// stale explicit version must conflict
	err = s.Append(Event{AggregateType: "user", AggregateID: "usr_1", Type: "X", Version: 2, Payload: []byte(`{}`)})
	if err != ErrConcurrency {
		t.Fatalf("expected ErrConcurrency, got %v", err)
	}

	// correct explicit version works
	err = s.Append(Event{AggregateType: "user", AggregateID: "usr_1", Type: "X", Version: 3, Payload: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}

	// other aggregate has its own version sequence
	err = s.Append(Event{AggregateType: "user", AggregateID: "usr_2", Type: "UserCreated", Payload: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	evs, _ = s.Load("usr_2")
	if len(evs) != 1 || evs[0].Version != 1 {
		t.Fatalf("usr_2 events = %+v", evs)
	}
}

func TestAllOrderedByID(t *testing.T) {
	s := openTest(t)
	_ = s.Append(Event{AggregateType: "a", AggregateID: "a_1", Type: "T1", Payload: []byte(`{}`)})
	_ = s.Append(Event{AggregateType: "a", AggregateID: "a_2", Type: "T1", Payload: []byte(`{}`)})
	all, err := s.All()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ID >= all[1].ID {
		t.Fatalf("all = %+v", all)
	}
}

func TestAnonymizeRewritesPayloads(t *testing.T) {
	s := openTest(t)
	_ = s.Append(
		Event{AggregateType: "user", AggregateID: "usr_1", Type: "UserCreated", Payload: []byte(`{"email":"max@x.de"}`)},
		Event{AggregateType: "user", AggregateID: "usr_1", Type: "AuthoritiesChanged", Payload: []byte(`{"email":"max@x.de","auth":[]}`)},
	)
	err := s.Anonymize("user", "usr_1", func(p []byte) []byte {
		return []byte(`{"email":"redacted@gdpr.local"}`)
	})
	if err != nil {
		t.Fatal(err)
	}
	evs, _ := s.Load("usr_1")
	for _, ev := range evs {
		if string(ev.Payload) != `{"email":"redacted@gdpr.local"}` {
			t.Fatalf("payload not anonymized: %s", ev.Payload)
		}
	}
	_ = time.Now()
}
