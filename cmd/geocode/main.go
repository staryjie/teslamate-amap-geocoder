package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/staryjie/teslamate-amap-geocoder/internal/amap"
	"github.com/staryjie/teslamate-amap-geocoder/internal/config"
	"github.com/staryjie/teslamate-amap-geocoder/internal/health"
	"github.com/staryjie/teslamate-amap-geocoder/internal/logging"
	"github.com/staryjie/teslamate-amap-geocoder/internal/service"
	"github.com/staryjie/teslamate-amap-geocoder/internal/store"
	"github.com/staryjie/teslamate-amap-geocoder/internal/watcher"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	var err error
	switch os.Args[1] {
	case "plan":
		err = cmdPlan(ctx)
	case "run":
		err = cmdRun(ctx, os.Args[2:])
	case "watch":
		err = cmdWatch(ctx, os.Args[2:])
	case "verify":
		err = cmdVerify(ctx, os.Args[2:])
	case "calibrate":
		err = cmdCalibrate(ctx, os.Args[2:])
	case "healthcheck":
		err = cmdHealthcheck(ctx)
	case "healthcheck-http":
		err = cmdHealthcheckHTTP(ctx)
	case "version":
		fmt.Println(version)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "未知命令: %s\n", os.Args[1])
		usage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %s\n", logging.SafeError(err))
		os.Exit(1)
	}
}

func usage() {
	fmt.Print(`teslamate-amap-geocoder - 用高德逆地理编码补 TeslaMate 地址

用法:
  geocode plan                 只读统计，不调用高德
  geocode run [--dry-run] [--limit N]
                               一次性补齐所有未解析地址
  geocode watch                常驻：订阅 MQTT + 定期对账
  geocode verify [--strict]    检查是否还有未解析记录
  geocode calibrate [--sample N]
                               用高德坐标转换接口校准本地算法
  geocode healthcheck          只检查数据库连通性
  geocode healthcheck-http     通过 watch 的健康检查接口自检
  geocode version              打印版本

环境变量见 README.md。
`)
}

func setup(ctx context.Context, needAMap, needMQTT bool) (*config.Config, *store.Store, *slog.Logger, error) {
	cfg, err := config.Load(needAMap, needMQTT)
	if err != nil {
		return nil, nil, nil, err
	}
	log := logging.New(cfg.LogLevel, cfg.LogFormat)

	st, err := store.Open(ctx, cfg.DatabaseDSN, int(cfg.DatabaseMaxConns), cfg.Schema)
	if err != nil {
		return nil, nil, nil, err
	}
	waitCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := st.WaitReady(waitCtx, 2*time.Minute); err != nil {
		st.Close()
		return nil, nil, nil, err
	}
	return cfg, st, log, nil
}

func cmdPlan(ctx context.Context) error {
	cfg, st, log, err := setup(ctx, false, false)
	if err != nil {
		return err
	}
	defer st.Close()

	counts, err := st.Counts(ctx)
	if err != nil {
		return err
	}
	printCounts(cfg, counts)
	log.Info("plan 完成（只读，未调用高德）")
	return nil
}

func cmdRun(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	dry := fs.Bool("dry-run", false, "只统计，不写数据库")
	limit := fs.Int("limit", 0, "最多处理多少条记录，0 为不限")
	_ = fs.Parse(args)

	cfg, st, log, err := setup(ctx, true, false)
	if err != nil {
		return err
	}
	defer st.Close()

	if *dry {
		cfg.DryRun = true
	}
	if !cfg.DryRun {
		if err := st.EnsureState(ctx); err != nil {
			return err
		}
		if err := st.TryLock(ctx); err != nil {
			return err
		}
		defer st.Unlock(ctx)
	}

	svc := newService(cfg, st, log)
	stats, err := svc.RunAll(ctx, *limit)
	printStats(cfg, stats)
	if err != nil {
		return err
	}
	if stats.Fatal != nil {
		return stats.Fatal
	}
	return nil
}

func cmdWatch(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	dry := fs.Bool("dry-run", false, "只统计，不写数据库")
	noHealth := fs.Bool("no-health", false, "不启动健康检查 HTTP 服务")
	_ = fs.Parse(args)

	cfg, st, log, err := setup(ctx, true, true)
	if err != nil {
		return err
	}
	defer st.Close()

	if *dry {
		cfg.DryRun = true
	}
	if *noHealth {
		cfg.HealthAddr = "off"
	}

	started := time.Now()
	// 外部服务的临时故障（数据库断连、MQTT 重连）不改变健康状态，
	// 只有不可恢复的问题才登记为违规，避免引发无意义的重启。
	healthTracker := health.New(cfg.HealthMQTTGrace)
	// 健康检查服务尽早启动：容器在等待数据库/迁移期间也能被探测到，
	// 此时 /livez 正常、/readyz 报告“启动扫描尚未完成”。
	healthSrv := startHealthServer(ctx, cfg, st, log, healthTracker, started, version)
	if healthSrv != nil {
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = healthSrv.Shutdown(shutdownCtx)
		}()
	}

	if !cfg.DryRun {
		if err := st.EnsureState(ctx); err != nil {
			return err
		}
		if err := st.TryLock(ctx); err != nil {
			if errors.Is(err, store.ErrLocked) {
				// 同一数据库只允许一个实例干活。这不是故障而是配置问题，
				// 直接标记不健康并退出，让编排器显式暴露冲突而不是假装正常。
				healthTracker.SetViolation(health.SourceLock, err.Error(), false)
			}
			return err
		}
		defer st.Unlock(ctx)
	}

	svc := newService(cfg, st, log)

	if cfg.Calibrate {
		report, err := svc.Calibrate(ctx, cfg.CalibrateSample)
		if err != nil {
			if cfg.CalibrateStrict {
				healthTracker.SetViolation(health.SourceConfig, "坐标校准失败: "+logging.SafeError(err), false)
				return err
			}
			log.Warn("坐标校准失败，继续使用本地算法", "error", logging.SafeError(err))
		} else if report.Samples > 0 {
			log.Info("坐标校准完成",
				"samples", report.Samples,
				"max_meters", report.MaxMeters,
				"avg_meters", report.AvgMeters,
				"ok", report.OK)
		}
	}

	// 先订阅，避免启动扫描期间漏掉事件。MQTT 不可用不阻塞主流程，
	// 仍可靠定期对账补齐，避免 Mosquitto 故障导致整个服务退出。
	var events <-chan watcher.Event
	w := watcher.New(cfg, log)
	if err := w.Start(ctx); err != nil {
		log.Warn("MQTT 不可用，改为仅定期对账", "error", logging.SafeError(err))
		// Start 失败后 paho 仍会按 ConnectRetry 自动重连，watchMQTT 会在
		// 连上后自动清除状态，所以这里不需要设“永不恢复”的标记。
		events = make(chan watcher.Event)
	} else {
		defer w.Close()
		events = w.Events()
	}
	go watchMQTT(ctx, w, healthTracker, cfg.HealthMQTTGrace, log)

	log.Info("开始启动扫描", "mode", cfg.Mode)
	// 启动时先做一次“所有未解析记录”的全量扫描，而不是只看水位之后
	// 的增量或最近 48 小时。否则 scan_state 已经越过旧记录、旧记录又
	// 不在近 48 小时内时，会一直等到每日 04:30 才补，表现为“启动了但
	// 没有修复”。RunAll 只查 NULL/unknown，不碰已有真实 OSM 地址。
	startStats, err := svc.RunAll(ctx, 0)
	if err != nil {
		log.Warn("启动全量扫描失败", "error", logging.SafeError(err))
	} else {
		healthTracker.MarkStarted()
		markHealthWork(healthTracker, startStats)
		log.Info("启动全量扫描完成",
			"drives", startStats.Drives,
			"charging", startStats.Charging,
			"resolved", startStats.Resolved,
			"cached", startStats.Cached,
			"skipped", startStats.Skipped,
			"failed", startStats.Failed)
	}
	if err := runIncremental(ctx, svc, st, log); err != nil {
		log.Warn("启动增量扫描失败", "error", logging.SafeError(err))
	}
	if recentStats, err := svc.RunRecent(ctx); err != nil {
		log.Warn("启动近期扫描失败", "error", logging.SafeError(err))
	} else {
		markHealthWork(healthTracker, recentStats)
		log.Info("启动近期扫描完成",
			"resolved", recentStats.Resolved,
			"cached", recentStats.Cached,
			"skipped", recentStats.Skipped,
			"failed", recentStats.Failed)
	}
	if fatal := svc.Fatal(); fatal != nil {
		if amap.IsQuotaExceeded(fatal) {
			log.Warn("高德配额已耗尽，等待次日恢复")
			if err := sleepUntilNextDay(ctx); err != nil {
				return err
			}
			svc.ResetFatal()
		} else {
			return fatal
		}
	}
	// 启动扫描期间遇到不可恢复错误（例如 Key 无效）时，watch 会继续
	// 等待配额恢复；把原因留给健康检查，方便从容器外定位。
	noteFatal(healthTracker, startStats)

	reconcile := time.NewTicker(cfg.ReconcileInterval)
	defer reconcile.Stop()

	hour, minute := cfg.FullScanClock()
	fullTimer := time.NewTimer(time.Until(nextDaily(hour, minute)))
	defer fullTimer.Stop()

	lastEvent := make(map[int64]time.Time)

	for {
		select {
		case <-ctx.Done():
			log.Info("收到退出信号，停止 watch")
			return nil

		case ev := <-events:
			if ev.State == "driving" {
				continue
			}
			if t, ok := lastEvent[ev.CarID]; ok && time.Since(t) < 2*time.Second {
				continue
			}
			lastEvent[ev.CarID] = time.Now()

			// TeslaMate 先写 end_date，再异步写地址；fill 模式要等它
			// 走完 Nominatim（最长 30 秒），takeover 模式只需等几秒。
			select {
			case <-time.After(cfg.WaitDuration()):
			case <-ctx.Done():
				return nil
			}

			driveID, err := st.LatestEndedDriveID(ctx, ev.CarID)
			if err != nil {
				log.Warn("查询最近行程失败", "car_id", ev.CarID, "error", logging.SafeError(err))
			} else if driveID > 0 {
				if err := svc.ProcessDrive(ctx, driveID); err != nil {
					log.Warn("处理行程失败", "drive_id", driveID, "error", logging.SafeError(err))
				} else {
					healthTracker.MarkWork()
				}
			}

			chargingID, err := st.LatestEndedChargingID(ctx, ev.CarID)
			if err != nil {
				log.Warn("查询最近充电失败", "car_id", ev.CarID, "error", logging.SafeError(err))
			} else if chargingID > 0 {
				if err := svc.ProcessCharging(ctx, chargingID); err != nil {
					log.Warn("处理充电失败", "charging_id", chargingID, "error", logging.SafeError(err))
				} else {
					healthTracker.MarkWork()
				}
			}

		case <-reconcile.C:
			if err := runIncremental(ctx, svc, st, log); err != nil {
				log.Warn("增量对账失败", "error", logging.SafeError(err))
			}
			if recentStats, err := svc.RunRecent(ctx); err != nil {
				log.Warn("近期对账失败", "error", logging.SafeError(err))
			} else {
				markHealthWork(healthTracker, recentStats)
			}

		case <-fullTimer.C:
			log.Info("开始每日全量未解析扫描")
			if fullStats, err := svc.RunAll(ctx, 0); err != nil {
				log.Warn("全量扫描失败", "error", logging.SafeError(err))
			} else {
				markHealthWork(healthTracker, fullStats)
			}
			fullTimer.Reset(time.Until(nextDaily(hour, minute)))
		}

		if fatal := svc.Fatal(); fatal != nil {
			log.Error("遇到不可恢复错误，停止处理", "error", logging.SafeError(fatal))
			if amap.IsQuotaExceeded(fatal) {
				// 配额耗尽是可预期的日配额用尽，次日自动恢复，不算故障。
				healthTracker.Clear(health.SourceFatal)
				if err := sleepUntilNextDay(ctx); err != nil {
					return err
				}
				svc.ResetFatal()
				continue
			}
			return fatal
		}
	}
}

func runIncremental(ctx context.Context, svc *service.Service, st *store.Store, log *slog.Logger) error {
	state, err := st.GetScanState(ctx)
	if err != nil {
		return err
	}
	next, stats, err := svc.RunIncremental(ctx, state)
	if err != nil {
		return err
	}
	if err := st.SetScanState(ctx, next); err != nil {
		return err
	}
	if stats.Resolved+stats.Cached > 0 {
		log.Info("增量扫描完成", "resolved", stats.Resolved, "cached", stats.Cached)
	}
	return nil
}

func cmdVerify(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	strict := fs.Bool("strict", false, "还有未解析记录时返回非 0")
	_ = fs.Parse(args)

	cfg, st, log, err := setup(ctx, false, false)
	if err != nil {
		return err
	}
	defer st.Close()

	counts, err := st.Counts(ctx)
	if err != nil {
		return err
	}
	printCounts(cfg, counts)
	remaining := counts.StartNull + counts.EndNull + counts.ChargeNull + counts.UnknownDriveRefs + counts.UnknownChargeRefs
	if remaining == 0 {
		log.Info("verify 通过：没有未解析地址")
		return nil
	}
	if *strict {
		return fmt.Errorf("仍有 %d 个未解析地址引用", remaining)
	}
	log.Warn("仍有未解析地址引用", "count", remaining)
	return nil
}

func cmdCalibrate(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("calibrate", flag.ExitOnError)
	sample := fs.Int("sample", 20, "采样地址数量")
	_ = fs.Parse(args)

	cfg, st, log, err := setup(ctx, true, false)
	if err != nil {
		return err
	}
	defer st.Close()

	svc := newService(cfg, st, log)
	report, err := svc.Calibrate(ctx, *sample)
	if err != nil {
		return err
	}
	fmt.Printf("坐标校准: 样本=%d 最大偏差=%.3fm 平均偏差=%.3fm 阈值=%.1fm 结果=%v\n",
		report.Samples, report.MaxMeters, report.AvgMeters, report.ThresholdMeters, report.OK)
	return nil
}

func cmdHealthcheck(ctx context.Context) error {
	// 健康检查不能等 TeslaMate 迁移完成，否则会被 Docker 的
	// healthcheck timeout 杀掉；这里只验证数据库连通性。
	cfg, err := config.Load(false, false)
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.DatabaseDSN, 1, cfg.Schema)
	if err != nil {
		return err
	}
	defer st.Close()

	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var one int
	if err := st.Pool().QueryRow(checkCtx, `select 1`).Scan(&one); err != nil {
		return err
	}
	return nil
}

func newService(cfg *config.Config, st *store.Store, log *slog.Logger) *service.Service {
	client := amap.New(cfg.AMapKey, cfg.AMapBaseURL, cfg.AMapQPS, cfg.AMapTimeout, cfg.AMapRadius)
	return service.New(cfg, st, client, log)
}

func printCounts(cfg *config.Config, c store.Counts) {
	fmt.Printf("模式: %s (dry-run=%v)\n", cfg.Mode, cfg.DryRun)
	fmt.Printf("drives=%d start_null=%d end_null=%d\n", c.Drives, c.StartNull, c.EndNull)
	fmt.Printf("charging=%d charge_null=%d\n", c.Charging, c.ChargeNull)
	fmt.Printf("addresses=%d amap_rows=%d unknown_drive_refs=%d unknown_charge_refs=%d\n",
		c.Addresses, c.AMapRows, c.UnknownDriveRefs, c.UnknownChargeRefs)
	fmt.Printf("预计高德调用上限: %d\n", c.StartNull+c.EndNull+c.ChargeNull+c.UnknownDriveRefs+c.UnknownChargeRefs)
}

func printStats(cfg *config.Config, s service.Stats) {
	fmt.Printf("处理完成: drives=%d charging=%d endpoints=%d resolved=%d cached=%d skipped=%d failed=%d would_resolve=%d\n",
		s.Drives, s.Charging, s.Endpoints, s.Resolved, s.Cached, s.Skipped, s.Failed, s.WouldResolve)
	if cfg.DryRun {
		fmt.Println("dry-run：没有写数据库")
	}
}

func nextDaily(hour, minute int) time.Time {
	now := time.Now()
	next := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	if !next.After(now) {
		next = next.Add(24 * time.Hour)
	}
	return next
}

func sleepUntilNextDay(ctx context.Context) error {
	now := time.Now()
	var next time.Time
	switch {
	case now.Hour() == 0 && now.Minute() < 5:
		// 刚过零点但还没到 00:05，等今天的恢复缓冲点。
		next = time.Date(now.Year(), now.Month(), now.Day(), 0, 5, 0, 0, now.Location())
	case now.Hour() == 0:
		// 已经过了 00:05，配额理论上已恢复；不要一觉睡到明天，
		// 10 分钟后再试一次，避免因为一个陈旧的 10003 白等 24 小时。
		next = now.Add(10 * time.Minute)
	default:
		next = time.Date(now.Year(), now.Month(), now.Day(), 0, 5, 0, 0, now.Location()).Add(24 * time.Hour)
	}
	timer := time.NewTimer(time.Until(next))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
