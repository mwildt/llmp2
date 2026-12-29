package auth

import (
	"crypto/x509"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLDAPTLSConfigUsesRootCAs(t *testing.T) {
	roots := x509.NewCertPool()
	provider := &LDAPProvider{cfg: LDAPConfig{RootCAs: roots}}
	if got := provider.tlsConfig(); got.RootCAs != roots {
		t.Fatal("LDAP TLS config does not use the configured root CAs")
	}
}

func TestLDAPDialUsesCAFileFallback(t *testing.T) {
	caFile := filepath.Join(t.TempDir(), "ldap-ca.pem")
	if err := os.WriteFile(caFile, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	provider := &LDAPProvider{cfg: LDAPConfig{URL: "ldaps://127.0.0.1:0", CAFile: caFile}}
	if _, err := provider.dialLDAP(); err == nil || !strings.Contains(err.Error(), "auth: ldap ca file") {
		t.Fatalf("expected CA file error, got %v", err)
	}
}
