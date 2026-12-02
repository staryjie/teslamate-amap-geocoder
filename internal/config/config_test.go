package config

import (
	"strings"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("DATABASE_DSN", "postgres://u:p@db:5432/teslamate?sslmode=disable")
	t.Setenv("AMAP_KEY", "test-key")
	t.Setenv("GEOCODE_MODE", "fill")

	cfg, err := Load(true, false)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Mode != ModeFill {
		t.Fatalf("mode = %q", cfg.Mode)
	}
	if cfg.BatchSize != 50 || cfg.AMapRadius != 1000 {
		t.Fatalf("defaults = %+v", cfg)
	}
	h, m := cfg.FullScanClock()
	if h != 4 || m != 30 {
		t.Fatalf("full scan clock = %d:%d", h, m)
	}
}

func TestLoadRejectsInvalidMode(t *testing.T) {
	t.Setenv("DATABASE_DSN", "postgres://u:p@db:5432/teslamate")
	t.Setenv("AMAP_KEY", "test-key")
	t.Setenv("GEOCODE_MODE", "replace")

	_, err := Load(true, false)
	if err == nil || !strings.Contains(err.Error(), "GEOCODE_MODE") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadRequiresAMapKey(t *testing.T) {
	t.Setenv("DATABASE_DSN", "postgres://u:p@db:5432/teslamate")
	t.Setenv("AMAP_KEY", "")

	_, err := Load(true, false)
	if err == nil || !strings.Contains(err.Error(), "AMAP_KEY") {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildDSNFromParts(t *testing.T) {
	t.Setenv("DATABASE_DSN", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("DATABASE_HOST", "database")
	t.Setenv("DATABASE_PORT", "5433")
	t.Setenv("DATABASE_USER", "tesla")
	t.Setenv("DATABASE_PASS", "p@ss")
	t.Setenv("DATABASE_NAME", "teslamate")
	t.Setenv("DATABASE_SSLMODE", "disable")

	dsn := buildDSN()
	if !strings.HasPrefix(dsn, "postgres://tesla:p%40ss@database:5433/teslamate") {
		t.Fatalf("dsn = %q", dsn)
	}
	if !strings.Contains(dsn, "sslmode=disable") {
		t.Fatalf("dsn = %q", dsn)
	}
}
