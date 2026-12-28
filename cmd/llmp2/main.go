// Command llmp2 runs the proxy server.
package main

import (
	"log"
	"net/http"

	"github.com/mwildt/llmp2/internal/auth"
	"github.com/mwildt/llmp2/internal/core/config"
	"github.com/mwildt/llmp2/internal/core/events"
	"github.com/mwildt/llmp2/internal/httpapi"
	"github.com/mwildt/llmp2/internal/proxy"
	"github.com/mwildt/llmp2/internal/stats"
)

func main() {
	cfg := config.FromEnv()
	bus := events.NewMemoryBus()

	authStore, err := auth.OpenSqliteStore(cfg.DataDir)
	if err != nil {
		log.Fatalf("auth store: %v", err)
	}
	defer authStore.Close()
	authSvc := auth.NewService(authStore)
	if err := authSvc.EnsureBootstrapAdmin(cfg.AdminEmail, cfg.AdminPassword); err != nil {
		log.Fatalf("bootstrap admin: %v", err)
	}

	proxySvc := proxy.NewService(authSvc, bus, cfg.UpstreamBaseURL, cfg.UpstreamAPIKey, cfg.UpstreamModels)
	statsSvc := stats.NewService(bus)
	defer statsSvc.Close()

	srv := httpapi.New(authSvc, proxySvc, statsSvc)
	log.Printf("llmp2 listening on %s (upstream %s)", cfg.ListenAddr, cfg.UpstreamBaseURL)
	log.Fatal(http.ListenAndServe(cfg.ListenAddr, srv))
}
