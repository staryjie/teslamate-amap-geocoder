package config

import (
	"strings"
	"testing"
	"time"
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
	// 健康检查默认只监听回环地址，必须显式配置才会对外暴露。
	if cfg.HealthAddr != "127.0.0.1:8080" || cfg.HealthMQTTGrace != 2*time.Minute {
		t.Fatalf("health defaults = %q %s", cfg.HealthAddr, cfg.HealthMQTTGrace)
	}
}

func TestLoadHealthAddr(t *testing.T) {
	t.Setenv("DATABASE_DSN", "postgres://u:p@db:5432/teslamate")
	t.Setenv("AMAP_KEY", "test-key")

	t.Setenv("HEALTH_ADDR", "off")
	cfg, err := Load(true, false)
	if err != nil {
		t.Fatalf("off 应关闭健康检查: %v", err)
	}
	if cfg.HealthAddr != "off" {
		// 关闭语义由 main 统一处理，这里确认原值保留、不再被校验拦截。
		t.Fatalf("health addr = %q", cfg.HealthAddr)
	}

	for _, bad := range []string{":8080", "127.0.0.1", "127.0.0.1:99999"} {
		t.Setenv("HEALTH_ADDR", bad)
		if _, err := Load(true, false); err == nil || !strings.Contains(err.Error(), "HEALTH_ADDR") {
			t.Fatalf("HEALTH_ADDR=%q 应报错，实际 %v", bad, err)
		}
	}

	t.Setenv("HEALTH_ADDR", "0.0.0.0:8080")
	if _, err := Load(true, false); err != nil {
		t.Fatalf("显式监听全部网卡应允许: %v", err)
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
