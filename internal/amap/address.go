package amap

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/staryjie/teslamate-amap-geocoder/internal/model"
)

const (
	displayNameMax = 512
	osmTypeUnknown = "unknown"
)

// ToAddress 把高德结果转换成 TeslaMate addresses 表的一行。
// 用 osm_type='unknown' 让 TeslaMate 的“更新地址语言”自动跳过，
// 避免它拿合成 ID 去 Nominatim lookup 报错。
func (r *Result) ToAddress() model.Address {
	display := strings.TrimSpace(r.FormattedAddress)
	if display == "" {
		display = strings.TrimSpace(strings.Join([]string{
			r.Province, r.City, r.District, r.Township, r.Street, r.Number,
		}, ""))
	}
	display = truncateRunes(display, displayNameMax)

	city := firstNonEmpty(r.City, r.Province)
	key := r.DedupeKey()
	// TeslaMate 的结构化字段是 varchar(255)，高德个别 POI 名称可能更长。
	clip := func(s string) string { return truncateRunes(strings.TrimSpace(s), 255) }

	return model.Address{
		DisplayName:   display,
		Name:          clip(r.displayName()),
		HouseNumber:   clip(r.Number),
		Road:          clip(r.Street),
		Neighbourhood: clip(r.Neighborhood),
		City:          clip(city),
		County:        clip(r.District),
		State:         clip(r.Province),
		StateDistrict: clip(r.City),
		Country:       clip(r.Country),
		Latitude:      r.QueryLat,
		Longitude:     r.QueryLng,
		OSMID:         NegativeHash(key),
		OSMType:       osmTypeUnknown,
		Raw:           r.buildRaw(key),
	}
}

// DedupeKey 是同一地点的去重键。优先用格式化地址，缺失时退回行政区+道路门牌。
func (r *Result) DedupeKey() string {
	base := normalizeAddress(r.FormattedAddress)
	if base == "" {
		var parts []string
		for _, p := range []string{r.Adcode, r.Township, r.Street, r.Number} {
			if strings.TrimSpace(p) != "" {
				parts = append(parts, p)
			}
		}
		base = normalizeAddress(strings.Join(parts, "|"))
	}
	if base == "" {
		base = fmt.Sprintf("%.5f,%.5f", r.GCJLat, r.GCJLng)
	}
	return base
}

// NegativeHash 生成负数 osm_id。TeslaMate 的真实 OSM id 为正数，
// 负数不会与它们冲突；0 被 Unknown 占位行占用，也要避开。
func NegativeHash(key string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	v := int64(h.Sum64())
	if v == 0 {
		return -1
	}
	if v > 0 {
		return -v
	}
	return v
}

func (r *Result) displayName() string {
	if len(r.POIs) > 0 {
		if name := strings.TrimSpace(string(r.POIs[0].Name)); name != "" {
			return name
		}
	}
	if r.Neighborhood != "" {
		return r.Neighborhood
	}
	if r.Building != "" {
		return r.Building
	}
	if r.Street != "" {
		return strings.TrimSpace(r.Street + r.Number)
	}
	return ""
}

func (r *Result) buildRaw(key string) []byte {
	ac := r.AddressComponent
	if len(ac) == 0 || string(ac) == "null" {
		ac = json.RawMessage(`{}`)
	}
	payload := map[string]any{
		"_source":           "amap",
		"_fetched_at":       time.Now().UTC().Format(time.RFC3339),
		"_query_lat":        r.QueryLat,
		"_query_lng":        r.QueryLng,
		"_gcj_lat":          r.GCJLat,
		"_gcj_lng":          r.GCJLng,
		"_dedupe_key":       key,
		"formatted_address": r.FormattedAddress,
		"addressComponent":  ac,
		"pois":              r.POIs,
		"roads":             r.Roads,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		fallback, _ := json.Marshal(map[string]any{
			"_source":        "amap",
			"_fetched_at":    time.Now().UTC().Format(time.RFC3339),
			"_dedupe_key":    key,
			"_marshal_error": err.Error(),
		})
		return fallback
	}
	return b
}

func normalizeAddress(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Join(strings.Fields(s), " ")
	return strings.ToLower(s)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
