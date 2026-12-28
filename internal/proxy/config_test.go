package proxy

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigServiceCRUDAndEvents(t *testing.T) {
	dir := t.TempDir()
	cs, err := OpenConfigStore(filepath.Join(dir, "proxy"))
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	key := "sk-secret"
	u, err := cs.Add(UpstreamInput{Name: "openai", BaseURL: "https://api.openai.com/v1", Models: []string{"gpt-4o"}, APIKey: &key})
	if err != nil {
		t.Fatal(err)
	}
	if !u.APIKeySet || cs.Secret(u.ID) != key {
		t.Fatal("secret not stored")
	}

	// masked list never exposes the key
	for _, listed := range cs.List() {
		if listed.APIKeySet != true {
			t.Fatal("APIKeySet projection wrong")
		}
	}

	if len(cs.Models()) != 1 || cs.Models()[0] != "gpt-4o" {
		t.Fatalf("models = %v", cs.Models())
	}
	if len(cs.Candidates("gpt-4o")) != 1 || len(cs.Candidates("other")) != 0 {
		t.Fatal("candidates wrong")
	}

	// events must not contain the secret
	evs, err := cs.events.All()
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if strings.Contains(string(ev.Payload), key) {
			t.Fatal("secret leaked into event payload")
		}
	}
	if len(evs) == 0 || evs[0].Type != "UpstreamAdded" {
		t.Fatalf("events = %+v", evs)
	}

	// update keeps the secret when api_key is nil
	enabled := false
	u2, err := cs.Update(u.ID, UpstreamInput{Name: "openai2", BaseURL: "https://api.openai.com/v1", Models: []string{"gpt-4o"}, Enabled: &enabled})
	if err != nil {
		t.Fatal(err)
	}
	if u2.Enabled || cs.Secret(u.ID) != key {
		t.Fatal("update lost state")
	}
	if len(cs.Candidates("gpt-4o")) != 0 {
		t.Fatal("disabled upstream still a candidate")
	}

	// delete removes secret and config
	if err := cs.Delete(u.ID); err != nil {
		t.Fatal(err)
	}
	if cs.Secret(u.ID) != "" || len(cs.List()) != 0 {
		t.Fatal("delete incomplete")
	}
	if err := cs.Delete(u.ID); err != ErrUnknownUpstream {
		t.Fatalf("second delete = %v", err)
	}
}

func TestConfigServiceSeedOnlyIfEmpty(t *testing.T) {
	cs := NewMemoryConfig()
	key := "k"
	if _, err := cs.Seed("env", "https://x/v1", key, []string{"m"}); err != nil {
		t.Fatal(err)
	}
	// second seed is a no-op that returns the existing upstream
	if u, err := cs.Seed("env2", "https://y/v1", key, []string{"m2"}); err != nil || u.Name != "env" {
		t.Fatalf("seed changed config: %+v err=%v", u, err)
	}
}
