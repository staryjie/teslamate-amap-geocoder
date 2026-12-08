package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/staryjie/teslamate-amap-geocoder/internal/amap"
	"github.com/staryjie/teslamate-amap-geocoder/internal/config"
	"github.com/staryjie/teslamate-amap-geocoder/internal/health"
	"github.com/staryjie/teslamate-amap-geocoder/internal/logging"
	"github.com/staryjie/teslamate-amap-geocoder/internal/service"
	"github.com/staryjie/teslamate-amap-geocoder/internal/store"
	"github.com/staryjie/teslamate-amap-geocoder/internal/watcher"
)

// markHealthWork 在有一次实际业务处理时刷新“最近工作时间”。
func markHealthWork(tr *health.Tracker, s service.Stats) {
	if tr == nil {
		return
	}
	if s.Resolved+s.Cached+s.Skipped+s.Drives+s.Charging > 0 {
		tr.MarkWork()
	}
	noteFatal(tr, s)
}

// noteFatal 把不可恢复的高德错误登记为违规；配额耗尽属于可预期状态，
// 不计入。没有 fatal 时清除之前的记录，让故障恢复后能自动转回健康。
func noteFatal(tr *health.Tracker, s service.Stats) {
	if tr == nil {
		return
	}
	if s.Fatal != nil && !amap.IsQuotaExceeded(s.Fatal) {
		tr.SetViolation(health.SourceFatal, logging.SafeError(s.Fatal), false)
		return
	}
	tr.Clear(health.SourceFatal)
}

// watchMQTT 低频探测 MQTT 连通性：连上就清除违规（恢复健康），
// 断开超过宽限期就登记违规。比“只在启动时判断一次”更符合实际——
// Mosquitto 可能在运行期重启，也可能启动后才起来。
func watchMQTT(
	ctx context.Context,
	w *watcher.Watcher,
	tr *health.Tracker,
	grace time.Duration,
	log *slog.Logger,
) {
	if w == nil || tr == nil {
		return
	}
	if grace <= 0 {
		grace = time.Minute
	}
	tick := grace / 4
	if tick > 30*time.Second {
		tick = 30 * time.Second
	}
	if tick < time.Second {
		tick = time.Second
	}

	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	var downSince time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if w.Connected() {
			downSince = time.Time{}
			if tr.Unhealthy() {
				log.Info("MQTT 已恢复")
			}
			tr.Clear(health.SourceMQTT)
			continue
		}
		if downSince.IsZero() {
			downSince = time.Now()
			log.Warn("MQTT 连接中断，等待自动重连", "grace", grace.String())
			continue
		}
		if time.Since(downSince) >= grace {
			tr.SetViolation(health.SourceMQTT,
				fmt.Sprintf("MQTT 已断开 %s，超过宽限期 %s；仍会按定期对账补齐",
					time.Since(downSince).Round(time.Second), grace), false)
		}
	}
}

// startHealthServer 启动健康检查 HTTP 服务；关闭或监听失败时返回 nil。
func startHealthServer(
	ctx context.Context,
	cfg *config.Config,
	st *store.Store,
	log *slog.Logger,
	tr *health.Tracker,
	started time.Time,
	ver string,
) *health.Server {
	if cfg.HealthDisabled() {
		log.Debug("健康检查服务已关闭")
		return nil
	}

	srv := health.NewServer(health.Callbacks{
		Checks: func() *health.Checker {
			return &health.Checker{
				Tracker: tr,
				Version: ver,
				Mode:    string(cfg.Mode),
				Uptime:  time.Since(started),
				Probe:   probeDatabase(st),
			}
		},
	})

	go func() {
		log.Info("健康检查服务已启动", "addr", cfg.HealthAddr)
		if err := srv.ListenAndServe(cfg.HealthAddr); err != nil && !health.IsClientGone(err) {
			// 端口被占用等问题不影响主流程，但要留下明确日志。
			log.Error("健康检查服务启动失败", "addr", cfg.HealthAddr, "error", logging.SafeError(err))
		}
	}()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	return srv
}

// probeDatabase 只做一次轻量查询，验证连接池还能拿到可用连接。
func probeDatabase(st *store.Store) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		var one int
		return st.Pool().QueryRow(pingCtx, `select 1`).Scan(&one)
	}
}

// cmdHealthcheckHTTP 通过 watch 暴露的健康检查接口做自检，
// 用于容器侧的 HEALTHCHECK（不依赖 curl/wget）。
func cmdHealthcheckHTTP(ctx context.Context) error {
	cfg, err := config.Load(false, false)
	if err != nil {
		return err
	}
	if cfg.HealthDisabled() {
		return fmt.Errorf("健康检查服务已关闭（HEALTH_ADDR=%q）", cfg.HealthAddr)
	}
	addr := cfg.HealthAddr
	// 监听在 0.0.0.0 时，客户端应连回环地址。
	if host, port, splitErr := net.SplitHostPort(addr); splitErr == nil && (host == "0.0.0.0" || host == "::") {
		addr = "127.0.0.1:" + port
	}

	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+addr+"/readyz", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("访问健康检查接口失败：%w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var report health.Report
	if jsonErr := json.Unmarshal(body, &report); jsonErr != nil {
		return fmt.Errorf("健康检查响应不是合法 JSON（status=%d）：%s", resp.StatusCode, string(body))
	}
	if resp.StatusCode != http.StatusOK || !report.OK {
		detail := string(body)
		if len(detail) > 512 {
			detail = detail[:512]
		}
		return fmt.Errorf("健康检查失败（status=%d）：%s", resp.StatusCode, detail)
	}
	fmt.Printf("ok: version=%s mode=%s started=%v uptime=%s violations=0\n",
		report.Version, report.Mode, report.Started, report.Uptime)
	return nil
}
