package config

import (
	"testing"
	"time"
)

func TestHealthDefaultsAndEnv(t *testing.T) {
	cfg := FromEnv()
	if cfg.HealthWindow != 20 || cfg.HealthFailsDown != 5 || cfg.HealthFailRate != 0.3 || cfg.HealthSuccessesStable != 10 || cfg.HealthCooldown != 30*time.Second {
		t.Fatalf("health defaults = %+v", cfg)
	}
	t.Setenv("LLMP2_HEALTH_WINDOW", "50")
	t.Setenv("LLMP2_HEALTH_FAILS_DOWN", "7")
	t.Setenv("LLMP2_HEALTH_FAIL_RATE", "0.45")
	t.Setenv("LLMP2_HEALTH_SUCCESSES_STABLE", "12")
	t.Setenv("LLMP2_HEALTH_COOLDOWN", "45s")
	cfg = FromEnv()
	if cfg.HealthWindow != 50 || cfg.HealthFailsDown != 7 || cfg.HealthFailRate != 0.45 || cfg.HealthSuccessesStable != 12 || cfg.HealthCooldown != 45*time.Second {
		t.Fatalf("health env = %+v", cfg)
	}
	t.Setenv("LLMP2_HEALTH_WINDOW", "-1")
	t.Setenv("LLMP2_HEALTH_FAIL_RATE", "-1")
	t.Setenv("LLMP2_HEALTH_COOLDOWN", "invalid")
	cfg = FromEnv()
	if cfg.HealthWindow != 20 || cfg.HealthFailRate != 0.3 || cfg.HealthCooldown != 30*time.Second {
		t.Fatalf("invalid health env = %+v", cfg)
	}
	t.Setenv("LLMP2_HEALTH_FAIL_RATE", "1.5")
	if cfg := FromEnv(); cfg.HealthFailRate != 0.3 {
		t.Fatalf("out-of-range fail rate = %v", cfg.HealthFailRate)
	}
}
