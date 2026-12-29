package config

import (
	"testing"
	"time"
)

func TestRetentionDefaultsAndEnv(t *testing.T) {
	cfg := FromEnv()
	if cfg.UsageRetention != 30*24*time.Hour || cfg.AuditRetention != 90*24*time.Hour || cfg.EventRetention != 90*24*time.Hour {
		t.Fatalf("retention defaults = %v %v %v", cfg.UsageRetention, cfg.AuditRetention, cfg.EventRetention)
	}
	t.Setenv("LLMP2_USAGE_RETENTION", "12h")
	t.Setenv("LLMP2_AUDIT_RETENTION", "48h")
	t.Setenv("LLMP2_EVENT_RETENTION", "72h")
	cfg = FromEnv()
	if cfg.UsageRetention != 12*time.Hour || cfg.AuditRetention != 48*time.Hour || cfg.EventRetention != 72*time.Hour {
		t.Fatalf("retention env = %v %v %v", cfg.UsageRetention, cfg.AuditRetention, cfg.EventRetention)
	}
	t.Setenv("LLMP2_USAGE_RETENTION", "invalid")
	if cfg := FromEnv(); cfg.UsageRetention != 30*24*time.Hour {
		t.Fatalf("invalid retention = %v", cfg.UsageRetention)
	}
}
