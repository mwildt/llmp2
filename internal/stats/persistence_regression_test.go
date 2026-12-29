package stats

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mwildt/llmp2/internal/auth"
	"github.com/mwildt/llmp2/internal/core/events"
	"github.com/mwildt/llmp2/internal/proxy"
)

func waitForRecords(t *testing.T, svc *Service, count int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(svc.Records("", time.Time{})) < count && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(svc.Records("", time.Time{})) != count {
		t.Fatalf("records = %d, want %d", len(svc.Records("", time.Time{})), count)
	}
}

func waitForAudit(t *testing.T, svc *Service, count int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(svc.Audit(0)) < count && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(svc.Audit(0)) != count {
		t.Fatalf("audit entries = %d, want %d", len(svc.Audit(0)), count)
	}
}

func TestRestartLoadsRecordsPricesAndAudit(t *testing.T) {
	dir := t.TempDir()
	bus := events.NewMemoryBus()
	svc := NewService(bus, dir)
	if err := svc.SetPrice(Price{Model: "m1", PromptPer1M: 2, CompletionPer1M: 3}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k1", UserID: "u1", Model: "m1", PromptTokens: 100, TotalTokens: 200, Timestamp: now})
	bus.Publish(events.Event{Name: AuditEventName, Payload: mustJSON(t, AuditEntry{At: now, Actor: "admin@x", Action: "test", Target: "t1"})})
	waitForRecords(t, svc, 1)
	waitForAudit(t, svc, 1)
	svc.Close()

	restarted := NewService(events.NewMemoryBus(), dir)
	defer restarted.Close()
	if len(restarted.Records("", time.Time{})) != 1 {
		t.Fatal("records were not reloaded")
	}
	if len(restarted.Prices()) != 1 || restarted.Prices()[0].PromptPer1M != 2 {
		t.Fatalf("prices were not reloaded: %+v", restarted.Prices())
	}
	if len(restarted.Audit(0)) != 1 || restarted.Audit(0)[0].Action != "test" {
		t.Fatalf("audit was not reloaded: %+v", restarted.Audit(0))
	}
	aggregates := restarted.Aggregates("", time.Time{}, "day", "model")
	if len(aggregates) != 1 || aggregates[0].Cost != 0.0005 {
		t.Fatalf("cost after restart = %+v", aggregates)
	}
}

func TestDeleteUserErasesSQLiteAndJSONLAndBlocksLateEvents(t *testing.T) {
	dir := t.TempDir()
	bus := events.NewMemoryBus()
	svc := NewService(bus, dir)
	now := time.Now().UTC()
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k1", UserID: "u1", Model: "m1", Timestamp: now})
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "k2", UserID: "u2", Model: "m2", Timestamp: now})
	waitForRecords(t, svc, 2)
	bus.Publish(events.Event{Name: AuditEventName, Payload: mustJSON(t, AuditEntry{At: now, Actor: "user@x", Action: "login", Target: "u1"})})
	waitForAudit(t, svc, 1)
	if err := svc.DeleteUser("u1", "user@x"); err != nil {
		t.Fatal(err)
	}
	publishUsage(t, bus, proxy.UsageEvent{KeyID: "late", UserID: "u1", Model: "late", Timestamp: now})
	time.Sleep(50 * time.Millisecond)
	if records := svc.Records("", time.Time{}); len(records) != 1 || records[0].UserID != "u2" {
		t.Fatalf("records after erasure = %+v", records)
	}
	if audit := svc.Audit(0); len(audit) != 1 || audit[0].Actor != auth.RedactedEmail {
		t.Fatalf("audit after erasure = %+v", audit)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "usage.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "u1") || strings.Contains(string(raw), "email") {
		t.Fatalf("export contains erased data: %s", raw)
	}
	svc.Close()

	db, err := sql.Open("sqlite", filepath.Join(dir, "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM records WHERE user_id = 'u1'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("SQLite still contains %d erased records", count)
	}
	var actor string
	if err := db.QueryRow(`SELECT actor FROM audit`).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	if actor != auth.RedactedEmail {
		t.Fatalf("SQLite audit actor = %q", actor)
	}

	restartedBus := events.NewMemoryBus()
	restarted := NewService(restartedBus, dir)
	defer restarted.Close()
	publishUsage(t, restartedBus, proxy.UsageEvent{KeyID: "late-restart", UserID: "u1", Model: "late", Timestamp: now})
	time.Sleep(50 * time.Millisecond)
	if records := restarted.Records("", time.Time{}); len(records) != 1 || records[0].UserID != "u2" {
		t.Fatalf("records after restart = %+v", records)
	}
}

func TestRetentionAppliesToMemorySQLiteAndExport(t *testing.T) {
	dir := t.TempDir()
	svc := NewService(events.NewMemoryBus(), dir, Options{UsageRetention: time.Hour, AuditRetention: time.Hour})
	defer svc.Close()
	now := time.Now().UTC()
	svc.store([]Record{{UserID: "old", Model: "old", Timestamp: now.Add(-2 * time.Hour)}, {UserID: "new", Model: "new", Timestamp: now}})
	svc.addAudit(AuditEntry{At: now.Add(-2 * time.Hour), Action: "old"})
	svc.addAudit(AuditEntry{At: now, Action: "new"})
	if err := svc.ApplyRetention(now); err != nil {
		t.Fatal(err)
	}
	if records := svc.Records("", time.Time{}); len(records) != 1 || records[0].UserID != "new" {
		t.Fatalf("records after retention = %+v", records)
	}
	if audit := svc.Audit(0); len(audit) != 1 || audit[0].Action != "new" {
		t.Fatalf("audit after retention = %+v", audit)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "usage.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "old") {
		t.Fatalf("export after retention = %s", raw)
	}
	svc.Close()

	db, err := sql.Open("sqlite", filepath.Join(dir, "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var records, audit int
	if err := db.QueryRow(`SELECT COUNT(*) FROM records`).Scan(&records); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit`).Scan(&audit); err != nil {
		t.Fatal(err)
	}
	if records != 1 || audit != 1 {
		t.Fatalf("SQLite retention counts = records %d audit %d", records, audit)
	}
}

func TestCostUsesEachRecordsOwnModel(t *testing.T) {
	svc := NewService(events.NewMemoryBus(), "")
	defer svc.Close()
	if err := svc.SetPrice(Price{Model: "m1", PromptPer1M: 1}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetPrice(Price{Model: "m2", PromptPer1M: 10}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	svc.store([]Record{
		{UserID: "u1", Model: "m1", PromptTokens: 1_000_000, TotalTokens: 1_000_000, Timestamp: now},
		{UserID: "u1", Model: "m2", PromptTokens: 1_000_000, TotalTokens: 1_000_000, Timestamp: now},
	})
	aggregates := svc.Aggregates("", time.Time{}, "day", "user")
	if len(aggregates) != 1 || aggregates[0].Cost != 11 {
		t.Fatalf("mixed-model cost = %+v", aggregates)
	}
}

func TestLegacyEmailIsMigratedOutOfSQLiteAndExport(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE records (
		id INTEGER PRIMARY KEY AUTOINCREMENT, timestamp TIMESTAMP NOT NULL, user_id TEXT NOT NULL,
		email TEXT NOT NULL, key_id TEXT NOT NULL, model TEXT NOT NULL, provider_id TEXT NOT NULL,
		provider_name TEXT NOT NULL, upstream_model TEXT NOT NULL, prompt_tokens INTEGER NOT NULL,
		completion_tokens INTEGER NOT NULL, total_tokens INTEGER NOT NULL, latency_ms INTEGER NOT NULL,
		status INTEGER NOT NULL, stream INTEGER NOT NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO records (timestamp, user_id, email, key_id, model, provider_id, provider_name,
		upstream_model, prompt_tokens, completion_tokens, total_tokens, latency_ms, status, stream)
		VALUES (?, 'u1', 'secret@x', 'k1', 'm1', 'p1', 'p', 'm', 0, 0, 0, 0, 200, 0)`, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err := os.WriteFile(filepath.Join(dir, "usage.jsonl"), []byte(`{"user_id":"u1","email":"secret@x"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	svc := NewService(events.NewMemoryBus(), dir)
	defer svc.Close()
	raw, err := os.ReadFile(filepath.Join(dir, "usage.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret@x") || strings.Contains(string(raw), "email") {
		t.Fatalf("legacy export was not scrubbed: %s", raw)
	}
	db, err = sql.Open("sqlite", filepath.Join(dir, "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`PRAGMA table_info(records)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, typ string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &primaryKey); err != nil {
			t.Fatal(err)
		}
		if name == "email" {
			t.Fatal("email column still exists")
		}
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	payload, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}
