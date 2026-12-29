package config

import "testing"

func TestRootCAFromEnv(t *testing.T) {
	t.Setenv("LLMP2_ROOT_CA_FILE", "/certs/root-ca.pem")
	if got := FromEnv().RootCAFile; got != "/certs/root-ca.pem" {
		t.Fatalf("root CA file = %q", got)
	}
}
