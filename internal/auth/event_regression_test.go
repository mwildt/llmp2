package auth

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRoleAndUserEventsUseSpecificTypes(t *testing.T) {
	store, err := OpenSqliteStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	role := Role{ID: "r1", Name: "role", CreatedAt: time.Now()}
	if err := store.SaveRole(role); err != nil {
		t.Fatal(err)
	}
	role.Name = "renamed"
	if err := store.SaveRole(role); err != nil {
		t.Fatal(err)
	}
	user := User{ID: "u1", Email: "user@x", Provider: ProviderLocal, CreatedAt: time.Now()}
	if err := store.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	user.RoleIDs = []string{role.ID}
	if err := store.UpdateUser(user); err != nil {
		t.Fatal(err)
	}
	events, err := store.Events().All()
	if err != nil {
		t.Fatal(err)
	}
	var roleCreated, roleChanged, rolesChanged bool
	for _, event := range events {
		switch event.Type {
		case EvRoleCreated:
			roleCreated = true
		case EvRoleChanged:
			roleChanged = true
		case EvUserRolesChanged:
			rolesChanged = true
			var payload UserRolesChangedPayload
			if err := json.Unmarshal(event.Payload, &payload); err != nil {
				t.Fatal(err)
			}
			if len(payload.RoleIDs) != 1 || payload.RoleIDs[0] != role.ID {
				t.Fatalf("role payload = %+v", payload)
			}
		}
	}
	if !roleCreated || !roleChanged || !rolesChanged {
		t.Fatalf("event types: created %v changed %v roles %v", roleCreated, roleChanged, rolesChanged)
	}
}

func TestAnonymizeUserChangedPreservesFields(t *testing.T) {
	payload := marshal(UserChangedPayload{Email: "user@x", Provider: ProviderLDAP, ExternalID: "dn"})
	redacted := anonymizeUserPayload(payload)
	if strings.Contains(string(redacted), "user@x") || !strings.Contains(string(redacted), RedactedEmail) {
		t.Fatalf("redacted payload = %s", redacted)
	}
	var fields UserChangedPayload
	if err := json.Unmarshal(redacted, &fields); err != nil {
		t.Fatal(err)
	}
	if fields.Provider != ProviderLDAP || fields.ExternalID != "dn" {
		t.Fatalf("fields were lost: %+v", fields)
	}
}
