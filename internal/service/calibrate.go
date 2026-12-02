package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/staryjie/teslamate-amap-geocoder/internal/coord"
)

// CalibrationReport 是坐标校准结果。
type CalibrationReport struct {
	Samples         int
	MaxMeters       float64
	AvgMeters       float64
	ThresholdMeters float64
	OK              bool
}

type convertResponse struct {
	Status    string `json:"status"`
	Info      string `json:"info"`
	Infocode  string `json:"infocode"`
	Locations string `json:"locations"`
}

// Calibrate 用高德坐标转换接口校验本地 WGS84->GCJ02 算法。
// 高德每次最多 40 个点，这里按 40 分批。
func (s *Service) Calibrate(ctx context.Context, sample int) (CalibrationReport, error) {
	report := CalibrationReport{ThresholdMeters: 0.5}
	points, err := s.store.SampleCoordinates(ctx, sample)
	if err != nil {
		return report, err
	}
	if len(points) == 0 {
		report.OK = true
		return report, nil
	}

	httpClient := &http.Client{Timeout: 20 * time.Second}
	base := strings.TrimRight(s.cfg.AMapBaseURL, "/")
	var total float64
	var maxMeters float64
	var used int

	for start := 0; start < len(points); start += 40 {
		end := start + 40
		if end > len(points) {
			end = len(points)
		}
		chunk := points[start:end]

		parts := make([]string, 0, len(chunk))
		for _, p := range chunk {
			// 高德要求经度在前、纬度在后。
			parts = append(parts, fmt.Sprintf("%.6f,%.6f", p[1], p[0]))
		}
		q := url.Values{}
		q.Set("key", s.cfg.AMapKey)
		q.Set("coordsys", "gps")
		q.Set("locations", strings.Join(parts, "|"))
		q.Set("output", "JSON")

		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			base+"/v3/assistant/coordinate/convert?"+q.Encode(), nil)
		if err != nil {
			return report, err
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return report, fmt.Errorf("调用高德坐标转换失败: %w", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if readErr != nil {
			return report, readErr
		}

		var cr convertResponse
		if err := json.Unmarshal(body, &cr); err != nil {
			return report, fmt.Errorf("解析坐标转换响应失败: %w", err)
		}
		if cr.Status != "1" {
			return report, fmt.Errorf("坐标转换返回错误 infocode=%s info=%s", cr.Infocode, cr.Info)
		}

		converted := strings.Split(cr.Locations, ";")
		for i, p := range chunk {
			if i >= len(converted) {
				break
			}
			xy := strings.Split(strings.TrimSpace(converted[i]), ",")
			if len(xy) != 2 {
				continue
			}
			gLng, err1 := strconv.ParseFloat(xy[0], 64)
			gLat, err2 := strconv.ParseFloat(xy[1], 64)
			if err1 != nil || err2 != nil {
				continue
			}
			localLat, localLng := coord.WGS84ToGCJ02(p[0], p[1])
			d := coord.DistanceMeters(localLat, localLng, gLat, gLng)
			total += d
			used++
			if d > maxMeters {
				maxMeters = d
			}
		}
	}

	if used == 0 {
		return report, fmt.Errorf("坐标转换没有返回可比对的结果")
	}
	report.Samples = used
	report.MaxMeters = maxMeters
	report.AvgMeters = total / float64(used)
	report.OK = maxMeters <= report.ThresholdMeters
	if s.cfg.CalibrateStrict && !report.OK {
		return report, fmt.Errorf("坐标算法偏差过大: max=%.3fm avg=%.3fm", report.MaxMeters, report.AvgMeters)
	}
	return report, nil
}
