package service

import (
	"testing"
	"time"

	"github.com/staryjie/teslamate-amap-geocoder/internal/config"
)

func TestNeedsResolve(t *testing.T) {
	id := int64(1)
	unknown := "unknown"
	way := "way"

	fill := &Service{cfg: &config.Config{Mode: config.ModeFill}}
	takeover := &Service{cfg: &config.Config{Mode: config.ModeTakeover}}

	cases := []struct {
		name     string
		svc      *Service
		addrID   *int64
		osmType  *string
		expected bool
	}{
		{"fill 空引用", fill, nil, nil, true},
		{"fill 真实 OSM", fill, &id, &way, false},
		{"fill unknown 占位行", fill, &id, &unknown, false},
		{"takeover 空引用", takeover, nil, nil, true},
		{"takeover 真实 OSM", takeover, &id, &way, false},
		{"takeover unknown 占位行", takeover, &id, &unknown, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.svc.needsResolve(tc.addrID, tc.osmType); got != tc.expected {
				t.Fatalf("needsResolve = %v, want %v", got, tc.expected)
			}
		})
	}
}

func TestTooRecent(t *testing.T) {
	s := &Service{cfg: &config.Config{Mode: config.ModeFill, WaitFill: time.Minute}}
	now := time.Now()
	if !s.tooRecent(&now) {
		t.Fatal("刚结束的记录应被判为 tooRecent")
	}
	old := now.Add(-2 * time.Minute)
	if s.tooRecent(&old) {
		t.Fatal("两分钟前的记录不应被判为 tooRecent")
	}
	if s.tooRecent(nil) {
		t.Fatal("nil 不应被判为 tooRecent")
	}
}
