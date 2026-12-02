package coord

import (
	"math"
	"testing"
)

func TestWGS84ToGCJ02KnownPoint(t *testing.T) {
	lat, lng := WGS84ToGCJ02(39.915, 116.404)
	if math.Abs(lat-39.91640428150164) > 1e-9 {
		t.Fatalf("lat = %.12f, want 39.91640428150164", lat)
	}
	if math.Abs(lng-116.41024449916938) > 1e-9 {
		t.Fatalf("lng = %.12f, want 116.41024449916938", lng)
	}
}

func TestRoundTrip(t *testing.T) {
	cases := []struct{ lat, lng float64 }{
		{39.908823, 116.397470},
		{31.230416, 121.473701},
		{22.543096, 114.057865},
		{26.019396, 119.361249},
	}
	for _, c := range cases {
		gLat, gLng := WGS84ToGCJ02(c.lat, c.lng)
		wLat, wLng := GCJ02ToWGS84(gLat, gLng)
		if math.Abs(wLat-c.lat) > 1e-6 || math.Abs(wLng-c.lng) > 1e-6 {
			t.Fatalf("round trip failed for %v: got %v,%v", c, wLat, wLng)
		}
	}
}

func TestOutOfChinaUnchanged(t *testing.T) {
	lat, lng := WGS84ToGCJ02(35.6762, 139.6503) // 东京
	if lat != 35.6762 || lng != 139.6503 {
		t.Fatalf("out of china changed: %v,%v", lat, lng)
	}
}

func TestOutOfChinaTaiwan(t *testing.T) {
	if !OutOfChina(25.0330, 121.5654) { // 台北
		t.Fatal("台湾坐标应被判为服务范围外")
	}
	if OutOfChina(24.4798, 118.0894) { // 厦门
		t.Fatal("厦门不应被判为服务范围外")
	}
}

func TestDistanceMeters(t *testing.T) {
	d := DistanceMeters(39.9, 116.4, 40.0, 116.4)
	if math.Abs(d-11119.49) > 1 {
		t.Fatalf("distance = %.2f, want ~11119.49", d)
	}
}
