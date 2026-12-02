package amap

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"golang.org/x/time/rate"

	"github.com/staryjie/teslamate-amap-geocoder/internal/coord"
)

// Client 是高德逆地理编码客户端，内部按 QPS 限流。
type Client struct {
	key     string
	baseURL string
	http    *http.Client
	limiter *rate.Limiter
	radius  int
}

// New 创建客户端。qps<=0 时默认 3，timeout<=0 时默认 20 秒，
// radius<0 时默认 1000；radius=0 表示不限制搜索半径。
func New(key, baseURL string, qps float64, timeout time.Duration, radius int) *Client {
	if qps <= 0 {
		qps = 3
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	if radius < 0 {
		radius = 1000
	}
	return &Client{
		key:     key,
		baseURL: baseURL,
		http:    &http.Client{Timeout: timeout},
		limiter: rate.NewLimiter(rate.Limit(qps), 1),
		radius:  radius,
	}
}

// Result 是高德逆地理编码的归一化结果。
type Result struct {
	FormattedAddress string
	Country          string
	Province         string
	City             string
	Citycode         string
	District         string
	Adcode           string
	Township         string
	Towncode         string
	Neighborhood     string
	Building         string
	Street           string
	Number           string

	POIs             []POI
	Roads            []Road
	AddressComponent json.RawMessage

	QueryLat float64
	QueryLng float64
	GCJLat   float64
	GCJLng   float64
}

// Reverse 用 WGS-84 坐标查询高德，内部会转成 GCJ-02。
func (c *Client) Reverse(ctx context.Context, lat, lng float64) (*Result, error) {
	if coord.OutOfChina(lat, lng) {
		return nil, fmt.Errorf("%w: 坐标(%.2f,%.2f)", ErrOutOfCoverage, lat, lng)
	}

	gcjLat, gcjLng := coord.WGS84ToGCJ02(lat, lng)
	if err := c.limiter.Wait(ctx); err != nil {
		return nil, fmt.Errorf("等待高德限流: %w", err)
	}

	q := url.Values{}
	q.Set("key", c.key)
	q.Set("location", fmt.Sprintf("%.6f,%.6f", gcjLng, gcjLat))
	q.Set("extensions", "all")
	q.Set("radius", strconv.Itoa(c.radius))
	q.Set("output", "JSON")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v3/geocode/regeo?"+q.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("构造高德请求失败: %w", err)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求高德失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("读取高德响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("高德 HTTP %d: %s", resp.StatusCode, truncateRunes(string(body), 200))
	}

	var gr geoResponse
	if err := json.Unmarshal(body, &gr); err != nil {
		return nil, fmt.Errorf("解析高德响应失败: %w", err)
	}
	if gr.Status != "1" {
		return nil, newAPIError(gr.Infocode, gr.Info)
	}

	ac := parseAddressComponent(gr.Regeocode.AddressComponent)
	return &Result{
		FormattedAddress: gr.Regeocode.FormattedAddress,
		Country:          ac.Country,
		Province:         ac.Province,
		City:             ac.City,
		Citycode:         ac.Citycode,
		District:         ac.District,
		Adcode:           ac.Adcode,
		Township:         ac.Township,
		Towncode:         ac.Towncode,
		Neighborhood:     ac.Neighborhood,
		Building:         ac.Building,
		Street:           ac.Street,
		Number:           ac.Number,
		POIs:             gr.Regeocode.Pois,
		Roads:            gr.Regeocode.Roads,
		AddressComponent: gr.Regeocode.AddressComponent,
		QueryLat:         lat,
		QueryLng:         lng,
		GCJLat:           gcjLat,
		GCJLng:           gcjLng,
	}, nil
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
