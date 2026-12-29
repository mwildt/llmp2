package proxy

import (
	"context"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mwildt/llmp2/internal/auth"
	"github.com/mwildt/llmp2/internal/core/events"
)

func TestServiceWithRootCAs(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"m2"},{"id":"m1"}]}`))
	}))
	defer upstream.Close()

	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	authSvc := auth.NewService(auth.NewMemoryStore())
	svc := NewServiceWithRootCAs(authSvc, events.NewMemoryBus(), NewMemoryConfig(), roots)
	models, err := svc.ValidateProviderKey(context.Background(), upstream.URL, "")
	if err != nil {
		t.Fatalf("validate provider with custom root CA: %v", err)
	}
	if len(models) != 2 || models[0].ID != "m1" || models[1].ID != "m2" {
		t.Fatalf("models = %+v", models)
	}
}
