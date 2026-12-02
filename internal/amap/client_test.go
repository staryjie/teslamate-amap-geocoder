package amap

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staryjie/teslamate-amap-geocoder/internal/coord"
)

func TestReverseAndToAddress(t *testing.T) {
	var gotLocation string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotLocation = r.URL.Query().Get("location")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{
			"status":"1","info":"OK","infocode":"10000",
			"regeocode":{
				"formatted_address":"福建省厦门市思明区中华街道中山路1号",
				"addressComponent":{
					"country":"中国","province":"福建省","city":"厦门市","citycode":"0592",
					"district":"思明区","adcode":"350203","township":"中华街道",
					"towncode":"350203001000",
					"neighborhood":{"name":"中山路","type":"商务住宅"},
					"building":{"name":"","type":""},
					"streetNumber":{"street":"中山路","number":"1号","location":"118.08,24.45","direction":"东","distance":"10"}
				},
				"pois":[{"id":"B123","name":"厦门某某店","type":"餐饮","address":"中山路1号","location":"118.08,24.45","distance":"5","direction":"东","tel":[],"businessarea":[]}],
				"roads":[{"id":"R1","name":"中山路","distance":"10","direction":"东"}]
			}
		}`)
	}))
	defer srv.Close()

	c := New("test-key", srv.URL, 100, 3*time.Second, 1000)
	res, err := c.Reverse(context.Background(), 24.45, 118.08)
	if err != nil {
		t.Fatalf("Reverse() error = %v", err)
	}
	if res.FormattedAddress == "" || res.Province != "福建省" || res.City != "厦门市" || res.District != "思明区" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Street != "中山路" || res.Number != "1号" {
		t.Fatalf("street = %q, number = %q", res.Street, res.Number)
	}
	if len(res.POIs) != 1 || string(res.POIs[0].Name) != "厦门某某店" {
		t.Fatalf("pois = %+v", res.POIs)
	}

	// 请求必须是 GCJ-02 且经度在前。
	parts := strings.Split(gotLocation, ",")
	if len(parts) != 2 {
		t.Fatalf("location = %q", gotLocation)
	}
	reqLng, _ := strconv.ParseFloat(parts[0], 64)
	reqLat, _ := strconv.ParseFloat(parts[1], 64)
	wantLat, wantLng := coord.WGS84ToGCJ02(24.45, 118.08)
	if abs(reqLat-wantLat) > 1e-6 || abs(reqLng-wantLng) > 1e-6 {
		t.Fatalf("location = %v, want %v,%v", gotLocation, wantLat, wantLng)
	}

	addr := res.ToAddress()
	if addr.DisplayName != res.FormattedAddress {
		t.Fatalf("display = %q", addr.DisplayName)
	}
	if addr.State != "福建省" || addr.City != "厦门市" || addr.County != "思明区" || addr.StateDistrict != "厦门市" {
		t.Fatalf("address fields = %+v", addr)
	}
	if addr.OSMID >= 0 || addr.OSMType != "unknown" {
		t.Fatalf("osm id/type = %d/%s", addr.OSMID, addr.OSMType)
	}
	var raw map[string]any
	if err := json.Unmarshal(addr.Raw, &raw); err != nil {
		t.Fatalf("raw json: %v", err)
	}
	if raw["_source"] != "amap" {
		t.Fatalf("raw source = %v", raw["_source"])
	}
	if raw["_dedupe_key"] == "" {
		t.Fatal("missing _dedupe_key")
	}
}

func TestToAddressCityFallback(t *testing.T) {
	res := &Result{
		FormattedAddress: "北京市朝阳区某路1号",
		Province:         "北京市",
		City:             "", // 高德对直辖市返回空
		District:         "朝阳区",
		Street:           "某路",
		Number:           "1号",
		GCJLat:           39.9,
		GCJLng:           116.4,
	}
	addr := res.ToAddress()
	if addr.City != "北京市" {
		t.Fatalf("city fallback = %q", addr.City)
	}
	if addr.OSMID >= 0 {
		t.Fatalf("osm id = %d, want negative", addr.OSMID)
	}
}

func TestDedupeKeyStable(t *testing.T) {
	r1 := &Result{FormattedAddress: "福建省 厦门市 思明区 中山路1号"}
	r2 := &Result{FormattedAddress: "  福建省   厦门市 思明区 中山路1号 "}
	if r1.DedupeKey() != r2.DedupeKey() {
		t.Fatalf("dedupe keys differ: %q vs %q", r1.DedupeKey(), r2.DedupeKey())
	}
}

func TestQuotaError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":"0","info":"DAILY_QUERY_OVER_LIMIT","infocode":"10003"}`)
	}))
	defer srv.Close()

	c := New("test-key", srv.URL, 100, 3*time.Second, 1000)
	_, err := c.Reverse(context.Background(), 24.45, 118.08)
	if err == nil || !IsQuotaExceeded(err) {
		t.Fatalf("err = %v, want quota", err)
	}
}

func TestOutOfCoverage(t *testing.T) {
	c := New("test-key", "http://127.0.0.1:1", 100, time.Second, 1000)
	_, err := c.Reverse(context.Background(), 35.6762, 139.6503)
	if err == nil || !IsOutOfCoverage(err) {
		t.Fatalf("err = %v, want out of coverage", err)
	}
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
