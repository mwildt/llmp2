package config

import "testing"

func TestLDAPDefaults(t *testing.T) {
	cfg := FromEnv()
	if cfg.AuthProvider != "local" {
		t.Fatalf("default auth provider = %q, want local", cfg.AuthProvider)
	}
	if cfg.LDAPUserFilter != "(uid={0})" {
		t.Fatalf("default user filter = %q", cfg.LDAPUserFilter)
	}
	if cfg.LDAPGroupMode != "memberOf" {
		t.Fatalf("default group mode = %q", cfg.LDAPGroupMode)
	}
	if len(cfg.LDAPRoleMappings) != 0 || len(cfg.LDAPAuthorityMappings) != 0 {
		t.Fatal("default mappings must be empty")
	}
	if cfg.LDAPStartTLS || cfg.LDAPTLSSkipVerify {
		t.Fatal("TLS options must default to false")
	}
}

func TestLDAPFromEnv(t *testing.T) {
	t.Setenv("LLMP2_AUTH_PROVIDER", "ldap")
	t.Setenv("LLMP2_LDAP_URL", "ldaps://ldap.example.com:636")
	t.Setenv("LLMP2_LDAP_BIND_DN", "cn=service,dc=example,dc=com")
	t.Setenv("LLMP2_LDAP_BIND_PASSWORD", "secret")
	t.Setenv("LLMP2_LDAP_BASE_DN", "dc=example,dc=com")
	t.Setenv("LLMP2_LDAP_GROUP_BASE_DN", "ou=groups,dc=example,dc=com")
	t.Setenv("LLMP2_LDAP_USER_FILTER", "(sAMAccountName={0})")
	t.Setenv("LLMP2_LDAP_REQUIRE_GROUP", "cn=users,ou=groups,dc=example,dc=com;cn=admins,ou=groups,dc=example,dc=com")
	t.Setenv("LLMP2_LDAP_GROUP_MODE", "member")
	t.Setenv("LLMP2_LDAP_ROLE_MAPPINGS", "cn=devs,ou=groups,dc=example,dc=com=Entwickler;cn=admins,ou=groups,dc=example,dc=com=Admins")
	t.Setenv("LLMP2_LDAP_AUTHORITY_MAPPINGS", "cn=admins,ou=groups,dc=example,dc=com=admin:*")
	t.Setenv("LLMP2_LDAP_CA_FILE", "/etc/ssl/ldap-ca.pem")
	t.Setenv("LLMP2_LDAP_START_TLS", "true")
	t.Setenv("LLMP2_LDAP_TLS_SKIP_VERIFY", "1")

	cfg := FromEnv()
	if cfg.AuthProvider != "ldap" {
		t.Fatalf("auth provider = %q", cfg.AuthProvider)
	}
	if cfg.LDAPURL != "ldaps://ldap.example.com:636" || cfg.LDAPBindDN != "cn=service,dc=example,dc=com" || cfg.LDAPBindPassword != "secret" {
		t.Fatal("connection settings not parsed")
	}
	if cfg.LDAPBaseDN != "dc=example,dc=com" || cfg.LDAPGroupBaseDN != "ou=groups,dc=example,dc=com" {
		t.Fatal("base DNs not parsed")
	}
	if cfg.LDAPUserFilter != "(sAMAccountName={0})" {
		t.Fatalf("user filter = %q", cfg.LDAPUserFilter)
	}
	if len(cfg.LDAPRequireGroups) != 2 || cfg.LDAPRequireGroups[0] != "cn=users,ou=groups,dc=example,dc=com" {
		t.Fatalf("require groups = %v", cfg.LDAPRequireGroups)
	}
	if cfg.LDAPGroupMode != "member" {
		t.Fatalf("group mode = %q", cfg.LDAPGroupMode)
	}
	wantRoles := map[string]string{
		"cn=devs,ou=groups,dc=example,dc=com":   "Entwickler",
		"cn=admins,ou=groups,dc=example,dc=com": "Admins",
	}
	if len(cfg.LDAPRoleMappings) != 2 {
		t.Fatalf("role mappings = %v", cfg.LDAPRoleMappings)
	}
	for dn, name := range wantRoles {
		if cfg.LDAPRoleMappings[dn] != name {
			t.Fatalf("role mapping for %q = %q, want %q", dn, cfg.LDAPRoleMappings[dn], name)
		}
	}
	if cfg.LDAPAuthorityMappings["cn=admins,ou=groups,dc=example,dc=com"] != "admin:*" {
		t.Fatalf("authority mappings = %v", cfg.LDAPAuthorityMappings)
	}
	if cfg.LDAPCAFile != "/etc/ssl/ldap-ca.pem" {
		t.Fatalf("ca file = %q", cfg.LDAPCAFile)
	}
	if !cfg.LDAPStartTLS || !cfg.LDAPTLSSkipVerify {
		t.Fatal("bool env vars not parsed")
	}
}

func TestLDAPGroupBaseDNDefaultsToBaseDN(t *testing.T) {
	t.Setenv("LLMP2_LDAP_BASE_DN", "dc=example,dc=com")
	cfg := FromEnv()
	if cfg.LDAPGroupBaseDN != "dc=example,dc=com" {
		t.Fatalf("group base dn = %q, want fallback to base dn", cfg.LDAPGroupBaseDN)
	}
}

func TestParseMappingsInvalid(t *testing.T) {
	t.Setenv("LLMP2_LDAP_ROLE_MAPPINGS", "no-equals-sign;cn=x,dc=y=")
	cfg := FromEnv()
	if len(cfg.LDAPRoleMappings) != 0 {
		t.Fatalf("invalid pairs must be skipped, got %v", cfg.LDAPRoleMappings)
	}
}
