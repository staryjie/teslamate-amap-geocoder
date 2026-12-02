package amap

import (
	"strings"
	"testing"
)

func TestToAddressWGS84CoordsAndRaw(t *testing.T) {
	r := &Result{
		FormattedAddress: "北京市东城区景山前街4号",
		Province:         "北京市",
		City:             "", // 直辖市高德返回空
		District:         "东城区",
		Township:         "景山街道",
		Street:           "景山前街",
		Number:           "4号",
		QueryLat:         39.916,
		QueryLng:         116.397,
		GCJLat:           39.9174,
		GCJLng:           116.4034,
	}
	a := r.ToAddress()
	if a.City != "北京市" {
		t.Fatalf("city = %q, want 北京市", a.City)
	}
	if a.County != "东城区" || a.State != "北京市" {
		t.Fatalf("county/state = %q/%q", a.County, a.State)
	}
	if a.Latitude != 39.916 || a.Longitude != 116.397 {
		t.Fatalf("写回坐标必须是 WGS-84，得到 %v,%v", a.Latitude, a.Longitude)
	}
	if a.OSMType != "unknown" || a.OSMID >= 0 {
		t.Fatalf("osm_type/osm_id = %q/%d", a.OSMType, a.OSMID)
	}
	if !strings.Contains(string(a.Raw), `"_source":"amap"`) {
		t.Fatalf("raw 缺少 _source: %s", a.Raw)
	}
}

func TestDedupeKeyFallback(t *testing.T) {
	r := &Result{GCJLat: 39.9, GCJLng: 116.4}
	if got := r.DedupeKey(); got != "39.90000,116.40000" {
		t.Fatalf("dedupe key = %q", got)
	}
}

func TestNegativeHash(t *testing.T) {
	a := NegativeHash("same")
	b := NegativeHash("same")
	if a != b {
		t.Fatal("hash 必须稳定")
	}
	if a >= 0 {
		t.Fatalf("hash = %d, want negative", a)
	}
	if NegativeHash("") == 0 {
		t.Fatal("空 key 也不能返回 0")
	}
}

func TestDisplayNameTruncated(t *testing.T) {
	r := &Result{FormattedAddress: strings.Repeat("地", displayNameMax+20)}
	a := r.ToAddress()
	if got := len([]rune(a.DisplayName)); got != displayNameMax {
		t.Fatalf("display_name 长度 = %d, want %d", got, displayNameMax)
	}
}
