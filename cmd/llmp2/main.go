// Command llmp2 runs the proxy server.
package main

import (
	"log"
	"net/http"
	"time"

	"github.com/mwildt/llmp2/internal/auth"
	"github.com/mwildt/llmp2/internal/core/config"
	"github.com/mwildt/llmp2/internal/core/events"
	"github.com/mwildt/llmp2/internal/core/tlsconfig"
	"github.com/mwildt/llmp2/internal/httpapi"
	"github.com/mwildt/llmp2/internal/proxy"
	"github.com/mwildt/llmp2/internal/stats"
)

func main() {
	cfg := config.FromEnv()
	bus := events.NewMemoryBus()
	rootCAs, err := tlsconfig.LoadRootCAs(cfg.RootCAFile)
	if err != nil {
		log.Fatalf("root CA: %v", err)
	}

	authStore, err := auth.OpenSqliteStore(cfg.DataDir)
	if err != nil {
		log.Fatalf("auth store: %v", err)
	}
	defer authStore.Close()
	authSvc := auth.NewService(authStore)
	authStore.Events().SetRetention(cfg.EventRetention)
	if err := authStore.CleanupExpiredSessions(time.Now().UTC()); err != nil {
		log.Fatalf("session cleanup: %v", err)
	}
	switch cfg.AuthProvider {
	case "local":
	case "ldap":
		ldapRootCAs := rootCAs
		if cfg.LDAPCAFile != "" {
			ldapRootCAs, err = tlsconfig.LoadRootCAs(cfg.RootCAFile, cfg.LDAPCAFile)
			if err != nil {
				log.Fatalf("ldap root CA: %v", err)
			}
		}
		ldapProvider, err := auth.NewLDAPProvider(auth.LDAPConfig{
			URL:               cfg.LDAPURL,
			BindDN:            cfg.LDAPBindDN,
			BindPassword:      cfg.LDAPBindPassword,
			BaseDN:            cfg.LDAPBaseDN,
			GroupBaseDN:       cfg.LDAPGroupBaseDN,
			UserFilter:        cfg.LDAPUserFilter,
			RequireGroups:     cfg.LDAPRequireGroups,
			GroupMode:         cfg.LDAPGroupMode,
			RoleMappings:      cfg.LDAPRoleMappings,
			AuthorityMappings: cfg.LDAPAuthorityMappings,
			RootCAs:           ldapRootCAs,
			StartTLS:          cfg.LDAPStartTLS,
			TLSSkipVerify:     cfg.LDAPTLSSkipVerify,
		}, authStore)
		if err != nil {
			log.Fatalf("ldap provider: %v", err)
		}
		authSvc.SetIdentityProvider(ldapProvider)
	default:
		log.Fatalf("unknown auth provider %q (want local or ldap)", cfg.AuthProvider)
	}
	if err := authSvc.EnsureBootstrapAdmin(cfg.AdminEmail, cfg.AdminPassword); err != nil {
		log.Fatalf("bootstrap admin: %v", err)
	}

	proxyCfg, err := proxy.OpenConfigStore(cfg.DataDir)
	if err != nil {
		log.Fatalf("proxy config store: %v", err)
	}
	defer proxyCfg.Close()
	if cfg.UpstreamBaseURL != "" {
		if _, err := proxyCfg.Seed("env-default", cfg.UpstreamBaseURL, cfg.UpstreamAPIKey, cfg.UpstreamModels); err != nil {
			log.Fatalf("seed provider: %v", err)
		}
	}
	proxyCfg.Events().SetRetention(cfg.EventRetention)
	proxySvc := proxy.NewServiceWithRootCAs(authSvc, bus, proxyCfg, rootCAs, proxy.HealthOptions{
		Window:           cfg.HealthWindow,
		FailsDown:        cfg.HealthFailsDown,
		UnstableFailRate: cfg.HealthFailRate,
		SuccessesStable:  cfg.HealthSuccessesStable,
		Cooldown:         cfg.HealthCooldown,
	})
	statsSvc := stats.NewService(bus, cfg.DataDir, stats.Options{
		UsageRetention: cfg.UsageRetention,
		AuditRetention: cfg.AuditRetention,
	})
	defer statsSvc.Close()

	srv := httpapi.New(authSvc, proxySvc, statsSvc, bus, cfg.WebDir)
	log.Printf("llmp2 listening on %s (upstream %s)", cfg.ListenAddr, cfg.UpstreamBaseURL)
	log.Fatal(http.ListenAndServe(cfg.ListenAddr, srv))
}
