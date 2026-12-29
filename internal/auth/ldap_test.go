package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-ldap/ldap/v3"
)

const (
	testUserDN  = "uid=jdoe,ou=users,dc=example,dc=com"
	testDevDN   = "cn=devs,ou=groups,dc=example,dc=com"
	testAdminDN = "cn=admins,ou=groups,dc=example,dc=com"
)

type fakeBind struct{ dn, pw string }

type fakeLDAPConn struct {
	bindFunc   func(dn, pw string) error
	searchFunc func(r *ldap.SearchRequest) (*ldap.SearchResult, error)
	binds      []fakeBind
	closed     bool
}

func (f *fakeLDAPConn) Bind(dn, pw string) error {
	f.binds = append(f.binds, fakeBind{dn, pw})
	return f.bindFunc(dn, pw)
}

func (f *fakeLDAPConn) Search(r *ldap.SearchRequest) (*ldap.SearchResult, error) {
	return f.searchFunc(r)
}

func (f *fakeLDAPConn) Close() error { f.closed = true; return nil }

func newTestLDAPProvider(store Store, cfg LDAPConfig, conn ldapConn) *LDAPProvider {
	if cfg.UserFilter == "" {
		cfg.UserFilter = "(uid={0})"
	}
	if cfg.GroupMode == "" {
		cfg.GroupMode = "memberOf"
	}
	if cfg.GroupBaseDN == "" {
		cfg.GroupBaseDN = cfg.BaseDN
	}
	return &LDAPProvider{
		cfg:   cfg,
		store: store,
		dial:  func() (ldapConn, error) { return conn, nil },
	}
}

// userSearchFake answers the user search with one entry and fails any
// other search. Groups come from the entry's memberOf attribute.
func userSearchFake(t *testing.T, entry *ldap.Entry) func(r *ldap.SearchRequest) (*ldap.SearchResult, error) {
	t.Helper()
	return func(r *ldap.SearchRequest) (*ldap.SearchResult, error) {
		if strings.Contains(r.Filter, "member=") {
			t.Fatalf("unexpected group search in memberOf mode: %s", r.Filter)
		}
		return &ldap.SearchResult{Entries: []*ldap.Entry{entry}}, nil
	}
}

func okBind(dn, pw string) error {
	if dn == testUserDN && pw != "secret" {
		return ldap.NewError(ldap.LDAPResultInvalidCredentials, errors.New("invalid credentials"))
	}
	return nil
}

func TestLDAPLoginSuccessJIT(t *testing.T) {
	store := NewMemoryStore()
	role := Role{ID: "role_dev", Name: "Entwickler", CreatedAt: time.Now().UTC()}
	if err := store.SaveRole(role); err != nil {
		t.Fatal(err)
	}
	conn := &fakeLDAPConn{
		bindFunc: okBind,
		searchFunc: userSearchFake(t, ldap.NewEntry(testUserDN, map[string][]string{
			"mail":     {"jdoe@example.com"},
			"memberOf": {testDevDN},
		})),
	}
	p := newTestLDAPProvider(store, LDAPConfig{
		URL: "ldaps://ldap.example.com", BindDN: "cn=service,dc=example,dc=com",
		BaseDN: "dc=example,dc=com", RoleMappings: map[string]string{testDevDN: "Entwickler"},
	}, conn)

	u, err := p.Authenticate(context.Background(), "jdoe", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if u.Provider != ProviderLDAP || u.ExternalID != testUserDN || u.Email != "jdoe@example.com" {
		t.Fatalf("unexpected provisioned user: %+v", u)
	}
	if len(u.RoleIDs) != 1 || u.RoleIDs[0] != role.ID {
		t.Fatalf("expected mapped role, got %v", u.RoleIDs)
	}
	if len(u.PasswordHash) != 0 {
		t.Fatal("LDAP user must not have a local password hash")
	}
	// service bind first, then user bind with the supplied password
	if len(conn.binds) != 2 || conn.binds[0].dn != "cn=service,dc=example,dc=com" ||
		conn.binds[1].dn != testUserDN || conn.binds[1].pw != "secret" {
		t.Fatalf("unexpected binds: %+v", conn.binds)
	}
	if !conn.closed {
		t.Fatal("connection not closed")
	}

	// second login matches via external id, not a duplicate
	if _, err := p.Authenticate(context.Background(), "jdoe", "secret"); err != nil {
		t.Fatal(err)
	}
	if store.CountUsers() != 1 {
		t.Fatalf("expected exactly one provisioned user, got %d", store.CountUsers())
	}
}

func TestLDAPWrongPassword(t *testing.T) {
	store := NewMemoryStore()
	conn := &fakeLDAPConn{
		bindFunc: okBind,
		searchFunc: userSearchFake(t, ldap.NewEntry(testUserDN, map[string][]string{
			"mail": {"jdoe@example.com"},
		})),
	}
	p := newTestLDAPProvider(store, LDAPConfig{URL: "x", BindDN: "cn=s", BaseDN: "dc=x"}, conn)
	if _, err := p.Authenticate(context.Background(), "jdoe", "wrong"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
	if store.CountUsers() != 0 {
		t.Fatal("no user may be provisioned on failed login")
	}
}

func TestLDAPEmptyPasswordRejected(t *testing.T) {
	store := NewMemoryStore()
	conn := &fakeLDAPConn{
		bindFunc:   func(dn, pw string) error { return nil },
		searchFunc: userSearchFake(t, ldap.NewEntry(testUserDN, nil)),
	}
	p := newTestLDAPProvider(store, LDAPConfig{URL: "x", BindDN: "cn=s", BaseDN: "dc=x"}, conn)
	if _, err := p.Authenticate(context.Background(), "jdoe", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
	// empty passwords are rejected before any bind (unauthenticated bind)
	if len(conn.binds) != 0 {
		t.Fatalf("expected no binds at all, got %+v", conn.binds)
	}
}

func TestLDAPUnknownUser(t *testing.T) {
	conn := &fakeLDAPConn{
		bindFunc: func(dn, pw string) error { return nil },
		searchFunc: func(r *ldap.SearchRequest) (*ldap.SearchResult, error) {
			return &ldap.SearchResult{}, nil
		},
	}
	p := newTestLDAPProvider(NewMemoryStore(), LDAPConfig{URL: "x", BindDN: "cn=s", BaseDN: "dc=x"}, conn)
	if _, err := p.Authenticate(context.Background(), "ghost", "pw"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
}

func TestLDAPRequireGroupGate(t *testing.T) {
	store := NewMemoryStore()
	conn := &fakeLDAPConn{
		bindFunc: okBind,
		searchFunc: userSearchFake(t, ldap.NewEntry(testUserDN, map[string][]string{
			"memberOf": {"cn=other,ou=groups,dc=example,dc=com"},
		})),
	}
	p := newTestLDAPProvider(store, LDAPConfig{
		URL: "x", BindDN: "cn=s", BaseDN: "dc=x",
		RequireGroups: []string{testDevDN},
	}, conn)
	if _, err := p.Authenticate(context.Background(), "jdoe", "secret"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
	// gate runs before the user bind
	if len(conn.binds) != 1 {
		t.Fatalf("user bind must not happen behind the gate, got %+v", conn.binds)
	}

	// member of the required group (case-insensitive DN) passes the gate
	conn2 := &fakeLDAPConn{
		bindFunc: okBind,
		searchFunc: userSearchFake(t, ldap.NewEntry(testUserDN, map[string][]string{
			"memberOf": {"CN=DEVS,OU=Groups,DC=example,DC=com"},
		})),
	}
	p2 := newTestLDAPProvider(store, LDAPConfig{
		URL: "x", BindDN: "cn=s", BaseDN: "dc=x",
		RequireGroups: []string{testDevDN},
	}, conn2)
	if _, err := p2.Authenticate(context.Background(), "jdoe", "secret"); err != nil {
		t.Fatalf("expected gate to pass, got %v", err)
	}
}

func TestLDAPSelectiveSync(t *testing.T) {
	store := NewMemoryStore()
	local := Role{ID: "role_local", Name: "Projekt_x", CreatedAt: time.Now().UTC()}
	mapped := Role{ID: "role_dev", Name: "Entwickler", CreatedAt: time.Now().UTC()}
	store.SaveRole(local)
	store.SaveRole(mapped)
	store.CreateUser(User{
		ID: "usr_1", Email: "jdoe@example.com", Provider: ProviderLDAP,
		ExternalID: testUserDN, RoleIDs: []string{local.ID, mapped.ID},
		Authorities: []string{"stats:own", "admin:*"}, CreatedAt: time.Now().UTC(),
	})

	login := func(groups []string) User {
		conn := &fakeLDAPConn{
			bindFunc: okBind,
			searchFunc: userSearchFake(t, ldap.NewEntry(testUserDN, map[string][]string{
				"mail":     {"jdoe@example.com"},
				"memberOf": groups,
			})),
		}
		p := newTestLDAPProvider(store, LDAPConfig{
			URL: "x", BindDN: "cn=s", BaseDN: "dc=x",
			RoleMappings:      map[string]string{testDevDN: "Entwickler"},
			AuthorityMappings: map[string]string{testAdminDN: "admin:*"},
		}, conn)
		u, err := p.Authenticate(context.Background(), "jdoe", "secret")
		if err != nil {
			t.Fatal(err)
		}
		return u
	}

	// member of devs, not of admins: mapped role kept, mapped authority removed,
	// local role and local authority untouched
	u := login([]string{testDevDN})
	if !contains(u.RoleIDs, local.ID) || !contains(u.RoleIDs, mapped.ID) || len(u.RoleIDs) != 2 {
		t.Fatalf("unexpected roles: %v", u.RoleIDs)
	}
	if contains(u.Authorities, "admin:*") || !contains(u.Authorities, "stats:own") {
		t.Fatalf("unexpected authorities: %v", u.Authorities)
	}

	// group exit: mapped role and authority are removed, local ones stay
	u = login(nil)
	if contains(u.RoleIDs, mapped.ID) || !contains(u.RoleIDs, local.ID) || len(u.RoleIDs) != 1 {
		t.Fatalf("expected only local role after group exit, got %v", u.RoleIDs)
	}
	if contains(u.Authorities, "admin:*") || !contains(u.Authorities, "stats:own") {
		t.Fatalf("unexpected authorities after group exit: %v", u.Authorities)
	}

	// rejoin: mapped role is granted again
	u = login([]string{testDevDN, testAdminDN})
	if !contains(u.RoleIDs, mapped.ID) || !contains(u.Authorities, "admin:*") {
		t.Fatalf("expected mapped role/authority after rejoin, got %v / %v", u.RoleIDs, u.Authorities)
	}
}

func TestLDAPUnknownRoleNameSkipped(t *testing.T) {
	store := NewMemoryStore()
	conn := &fakeLDAPConn{
		bindFunc: okBind,
		searchFunc: userSearchFake(t, ldap.NewEntry(testUserDN, map[string][]string{
			"memberOf": {testDevDN},
		})),
	}
	p := newTestLDAPProvider(store, LDAPConfig{
		URL: "x", BindDN: "cn=s", BaseDN: "dc=x",
		RoleMappings: map[string]string{testDevDN: "GibtEsNicht"},
	}, conn)
	u, err := p.Authenticate(context.Background(), "jdoe", "secret")
	if err != nil {
		t.Fatalf("unknown role names must not fail the login: %v", err)
	}
	if len(u.RoleIDs) != 0 {
		t.Fatalf("expected no roles, got %v", u.RoleIDs)
	}
}

func TestLDAPGroupModeMember(t *testing.T) {
	store := NewMemoryStore()
	role := Role{ID: "role_dev", Name: "Entwickler", CreatedAt: time.Now().UTC()}
	store.SaveRole(role)
	var groupFilter string
	conn := &fakeLDAPConn{
		bindFunc: okBind,
		searchFunc: func(r *ldap.SearchRequest) (*ldap.SearchResult, error) {
			if strings.Contains(r.Filter, "member=") {
				groupFilter = r.Filter
				if r.BaseDN != "ou=groups,dc=example,dc=com" {
					t.Fatalf("group search base = %q", r.BaseDN)
				}
				return &ldap.SearchResult{Entries: []*ldap.Entry{
					ldap.NewEntry(testDevDN, nil),
				}}, nil
			}
			return &ldap.SearchResult{Entries: []*ldap.Entry{
				ldap.NewEntry(testUserDN, map[string][]string{"mail": {"jdoe@example.com"}}),
			}}, nil
		},
	}
	p := newTestLDAPProvider(store, LDAPConfig{
		URL: "x", BindDN: "cn=s", BaseDN: "dc=example,dc=com",
		GroupBaseDN: "ou=groups,dc=example,dc=com", GroupMode: "member",
		RoleMappings: map[string]string{testDevDN: "Entwickler"},
	}, conn)
	u, err := p.Authenticate(context.Background(), "jdoe", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(groupFilter, "member="+ldap.EscapeFilter(testUserDN)) {
		t.Fatalf("unexpected group filter: %q", groupFilter)
	}
	if len(u.RoleIDs) != 1 || u.RoleIDs[0] != role.ID {
		t.Fatalf("expected mapped role via member search, got %v", u.RoleIDs)
	}
}

func TestLDAPFilterEscaping(t *testing.T) {
	conn := &fakeLDAPConn{
		bindFunc: func(dn, pw string) error { return nil },
		searchFunc: func(r *ldap.SearchRequest) (*ldap.SearchResult, error) {
			if strings.Contains(r.Filter, "jdoe*") || strings.Contains(r.Filter, "(uid=jdoe)") {
				t.Fatalf("unescaped login in filter: %q", r.Filter)
			}
			if !strings.Contains(r.Filter, ldap.EscapeFilter("jdoe*)(uid=*))")) {
				t.Fatalf("escaped login missing in filter: %q", r.Filter)
			}
			return &ldap.SearchResult{}, nil
		},
	}
	p := newTestLDAPProvider(NewMemoryStore(), LDAPConfig{URL: "x", BindDN: "cn=s", BaseDN: "dc=x"}, conn)
	// injection attempt; ends as unknown user either way
	if _, err := p.Authenticate(context.Background(), "jdoe*)(uid=*))", "pw"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
}

func TestLDAPLocalAccountCollision(t *testing.T) {
	store := NewMemoryStore()
	if err := store.CreateUser(User{
		ID: "usr_local", Email: "jdoe@example.com", Provider: ProviderLocal,
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	conn := &fakeLDAPConn{
		bindFunc: okBind,
		searchFunc: userSearchFake(t, ldap.NewEntry(testUserDN, map[string][]string{
			"mail": {"jdoe@example.com"},
		})),
	}
	p := newTestLDAPProvider(store, LDAPConfig{URL: "x", BindDN: "cn=s", BaseDN: "dc=x"}, conn)
	if _, err := p.Authenticate(context.Background(), "jdoe", "secret"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials on collision, got %v", err)
	}
	u, _ := store.GetUser("usr_local")
	if u.Provider != ProviderLocal || u.ExternalID != "" {
		t.Fatalf("local account must not be modified: %+v", u)
	}
}

func TestLDAPProvisionFallbackEmail(t *testing.T) {
	store := NewMemoryStore()
	store.CreateUser(User{
		ID: "usr_1", Email: "jdoe@example.com", Provider: ProviderLDAP,
		ExternalID: "uid=old,ou=users,dc=example,dc=com", CreatedAt: time.Now().UTC(),
	})
	conn := &fakeLDAPConn{
		bindFunc: okBind,
		searchFunc: userSearchFake(t, ldap.NewEntry(testUserDN, map[string][]string{
			"mail": {"jdoe@example.com"},
		})),
	}
	p := newTestLDAPProvider(store, LDAPConfig{URL: "x", BindDN: "cn=s", BaseDN: "dc=x"}, conn)
	u, err := p.Authenticate(context.Background(), "jdoe", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != "usr_1" || u.ExternalID != testUserDN {
		t.Fatalf("expected existing user with updated DN, got %+v", u)
	}
	if store.CountUsers() != 1 {
		t.Fatal("fallback matching must not duplicate users")
	}
}

func TestNewLDAPProviderValidation(t *testing.T) {
	store := NewMemoryStore()
	valid := LDAPConfig{URL: "ldaps://x", BindDN: "cn=s", BindPassword: "secret", BaseDN: "dc=x", UserFilter: "(uid={0})"}
	if _, err := NewLDAPProvider(valid, store); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	for name, cfg := range map[string]LDAPConfig{
		"missing URL":           {BindDN: "cn=s", BaseDN: "dc=x", UserFilter: "(uid={0})"},
		"missing bind dn":       {URL: "ldaps://x", BaseDN: "dc=x", UserFilter: "(uid={0})"},
		"missing bind password": {URL: "ldaps://x", BindDN: "cn=s", BaseDN: "dc=x", UserFilter: "(uid={0})"},
		"missing base dn":       {URL: "ldaps://x", BindDN: "cn=s", BindPassword: "secret", UserFilter: "(uid={0})"},
		"filter without {0}":    {URL: "ldaps://x", BindDN: "cn=s", BindPassword: "secret", BaseDN: "dc=x", UserFilter: "(uid=jdoe)"},
		"bad group mode":        {URL: "ldaps://x", BindDN: "cn=s", BindPassword: "secret", BaseDN: "dc=x", UserFilter: "(uid={0})", GroupMode: "bogus"},
	} {
		if _, err := NewLDAPProvider(cfg, store); err == nil {
			t.Fatalf("%s: expected validation error", name)
		}
	}

	// defaults
	p, err := NewLDAPProvider(LDAPConfig{URL: "ldaps://x", BindDN: "cn=s", BindPassword: "secret", BaseDN: "dc=x"}, store)
	if err != nil {
		t.Fatal(err)
	}
	if p.cfg.UserFilter != "(uid={0})" || p.cfg.GroupMode != "memberOf" || p.cfg.GroupBaseDN != "dc=x" {
		t.Fatalf("defaults not applied: %+v", p.cfg)
	}
}
