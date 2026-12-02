package service

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/staryjie/teslamate-amap-geocoder/internal/amap"
	"github.com/staryjie/teslamate-amap-geocoder/internal/config"
	"github.com/staryjie/teslamate-amap-geocoder/internal/logging"
	"github.com/staryjie/teslamate-amap-geocoder/internal/model"
	"github.com/staryjie/teslamate-amap-geocoder/internal/store"
)

// Stats 是一次运行的计数。
type Stats struct {
	Drives       int
	Charging     int
	Endpoints    int
	Resolved     int
	Cached       int
	Skipped      int
	Failed       int
	WouldResolve int
	Fatal        error
}

// Service 负责“读坐标 -> 调高德 -> 写地址 -> 改外键”。
type Service struct {
	cfg    *config.Config
	store  *store.Store
	client *amap.Client
	log    *slog.Logger

	mu         sync.Mutex
	cache      map[string]int64
	coordCache map[string]int64
	stats      Stats
}

// New 创建服务并加载已有高德地址缓存。
func New(cfg *config.Config, st *store.Store, client *amap.Client, log *slog.Logger) *Service {
	s := &Service{
		cfg:        cfg,
		store:      st,
		client:     client,
		log:        log,
		cache:      make(map[string]int64),
		coordCache: make(map[string]int64),
	}
	loadCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cache, err := st.LoadAMapCache(loadCtx)
	if err != nil {
		log.Warn("加载高德地址缓存失败，将从空缓存开始", "error", logging.SafeError(err))
	} else {
		s.cache = cache
		log.Info("已加载高德地址缓存", "count", len(cache))
	}
	return s
}

// Stats 返回当前累计计数。
func (s *Service) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// ProcessDrive 处理一条行程的起点和终点。
func (s *Service) ProcessDrive(ctx context.Context, id int64) error {
	d, err := s.store.GetDrive(ctx, id)
	if err != nil {
		if store.IsNotFound(err) {
			return nil
		}
		return err
	}

	s.mu.Lock()
	s.stats.Drives++
	s.mu.Unlock()

	// TeslaMate 先写 end_date，再异步写地址。太新的记录先不抢，
	// 等 Nominatim 走完（fill 2 分钟 / takeover 5 秒）再由对账处理。
	if s.tooRecent(d.EndDate) {
		s.mu.Lock()
		s.stats.Skipped++
		s.mu.Unlock()
		return nil
	}

	if err := s.processEndpoint(ctx, d.ID, true, d.StartAddressID, d.StartOSMType, d.StartLat, d.StartLng); err != nil {
		return err
	}
	return s.processEndpoint(ctx, d.ID, false, d.EndAddressID, d.EndOSMType, d.EndLat, d.EndLng)
}

// ProcessCharging 处理一条充电记录。
func (s *Service) ProcessCharging(ctx context.Context, id int64) error {
	c, err := s.store.GetCharging(ctx, id)
	if err != nil {
		if store.IsNotFound(err) {
			return nil
		}
		return err
	}

	s.mu.Lock()
	s.stats.Charging++
	s.mu.Unlock()

	if s.tooRecent(c.EndDate) {
		s.mu.Lock()
		s.stats.Skipped++
		s.mu.Unlock()
		return nil
	}

	return s.processChargingEndpoint(ctx, c)
}

func (s *Service) tooRecent(end *time.Time) bool {
	return end != nil && time.Since(*end) < s.cfg.WaitDuration()
}

// needsResolve 判断这个引用是否该由本工具处理。
// fill：只处理外键为 NULL 的记录；
// takeover：额外处理 osm_type='unknown' 的占位地址；
// 真实 OSM 地址永远不碰。
func (s *Service) needsResolve(addrID *int64, osmType *string) bool {
	if addrID == nil {
		return true
	}
	if !s.cfg.IsTakeover() {
		return false
	}
	return osmType != nil && *osmType == "unknown"
}

func (s *Service) processEndpoint(
	ctx context.Context,
	driveID int64,
	start bool,
	addrID *int64,
	osmType *string,
	lat, lng *float64,
) error {
	endpoint := "end"
	if start {
		endpoint = "start"
	}

	s.mu.Lock()
	s.stats.Endpoints++
	s.mu.Unlock()

	if !s.needsResolve(addrID, osmType) {
		s.mu.Lock()
		s.stats.Skipped++
		s.mu.Unlock()
		return nil
	}
	if lat == nil || lng == nil || *lat == 0 || *lng == 0 {
		s.mu.Lock()
		s.stats.Skipped++
		s.mu.Unlock()
		return nil
	}

	newID, cached, err := s.resolve(ctx, *lat, *lng)
	if err != nil {
		if amap.IsOutOfCoverage(err) {
			s.mu.Lock()
			s.stats.Skipped++
			s.mu.Unlock()
			s.log.Debug("坐标不在高德覆盖范围，跳过", "drive_id", driveID, "endpoint", endpoint)
			return nil
		}
		if amap.IsFatal(err) {
			s.mu.Lock()
			s.stats.Fatal = err
			s.mu.Unlock()
			return err
		}
		s.mu.Lock()
		s.stats.Failed++
		s.mu.Unlock()
		s.log.Warn("解析行程地址失败",
			"drive_id", driveID, "endpoint", endpoint,
			"error", logging.SafeError(err))
		s.store.RecordFailure(ctx, "drive:"+endpoint, driveID, err.Error(), 5*time.Minute)
		return nil
	}

	if s.cfg.DryRun {
		s.mu.Lock()
		s.stats.WouldResolve++
		s.mu.Unlock()
		return nil
	}

	ok, err := s.store.SetDriveEndpoint(ctx, driveID, start, addrID, newID)
	if err != nil {
		return err
	}
	s.store.ClearFailure(ctx, "drive:"+endpoint, driveID)
	s.mu.Lock()
	if ok {
		if cached {
			s.stats.Cached++
		} else {
			s.stats.Resolved++
		}
	} else {
		s.stats.Skipped++
	}
	s.mu.Unlock()
	if !ok {
		s.log.Debug("行程地址已被其他进程修改，跳过写入", "drive_id", driveID, "endpoint", endpoint)
	}
	return nil
}

func (s *Service) processChargingEndpoint(ctx context.Context, c model.Charging) error {
	if !s.needsResolve(c.AddressID, c.OSMType) {
		s.mu.Lock()
		s.stats.Skipped++
		s.mu.Unlock()
		return nil
	}
	if c.Lat == nil || c.Lng == nil || *c.Lat == 0 || *c.Lng == 0 {
		s.mu.Lock()
		s.stats.Skipped++
		s.mu.Unlock()
		return nil
	}

	newID, cached, err := s.resolve(ctx, *c.Lat, *c.Lng)
	if err != nil {
		if amap.IsOutOfCoverage(err) {
			s.mu.Lock()
			s.stats.Skipped++
			s.mu.Unlock()
			return nil
		}
		if amap.IsFatal(err) {
			s.mu.Lock()
			s.stats.Fatal = err
			s.mu.Unlock()
			return err
		}
		s.mu.Lock()
		s.stats.Failed++
		s.mu.Unlock()
		s.log.Warn("解析充电地址失败", "charging_id", c.ID, "error", logging.SafeError(err))
		s.store.RecordFailure(ctx, "charging", c.ID, err.Error(), 5*time.Minute)
		return nil
	}

	if s.cfg.DryRun {
		s.mu.Lock()
		s.stats.WouldResolve++
		s.mu.Unlock()
		return nil
	}

	ok, err := s.store.SetChargingAddress(ctx, c.ID, c.AddressID, newID)
	if err != nil {
		return err
	}
	s.store.ClearFailure(ctx, "charging", c.ID)
	s.mu.Lock()
	if ok {
		if cached {
			s.stats.Cached++
		} else {
			s.stats.Resolved++
		}
	} else {
		s.stats.Skipped++
	}
	s.mu.Unlock()
	return nil
}

// resolve 返回地址 id；cached 表示命中了内存里已有的高德地址。
func (s *Service) resolve(ctx context.Context, lat, lng float64) (int64, bool, error) {
	coordKey := fmt.Sprintf("%.5f,%.5f", lat, lng)

	s.mu.Lock()
	id, ok := s.coordCache[coordKey]
	s.mu.Unlock()
	if ok {
		return id, true, nil
	}

	res, err := s.client.Reverse(ctx, lat, lng)
	if err != nil {
		return 0, false, err
	}
	addr := res.ToAddress()
	if addr.DisplayName == "" {
		return 0, false, fmt.Errorf("%w: 高德返回空地址", amap.ErrOutOfCoverage)
	}
	key := res.DedupeKey()

	s.mu.Lock()
	id, ok = s.cache[key]
	s.mu.Unlock()
	if ok {
		s.rememberCoord(coordKey, id)
		return id, true, nil
	}

	if s.cfg.DryRun {
		return 0, false, nil
	}

	id, err = s.store.InsertAddress(ctx, addr)
	if err != nil {
		return 0, false, err
	}

	s.mu.Lock()
	s.cache[key] = id
	s.mu.Unlock()
	s.rememberCoord(coordKey, id)
	return id, false, nil
}

func (s *Service) rememberCoord(key string, id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.coordCache) > 20000 {
		s.coordCache = make(map[string]int64)
	}
	s.coordCache[key] = id
}

// RunAll 全量补所有未解析记录，limit<=0 表示不限。
func (s *Service) RunAll(ctx context.Context, limit int) (Stats, error) {
	if err := s.runDrives(ctx, store.DriveQuery{OnlyUnresolved: true, Limit: s.cfg.BatchSize}, limit, nil); err != nil {
		return s.Stats(), err
	}
	if s.Stats().Fatal != nil {
		return s.Stats(), s.Stats().Fatal
	}
	if err := s.runCharging(ctx, store.ChargingQuery{OnlyUnresolved: true, Limit: s.cfg.BatchSize}, limit, nil); err != nil {
		return s.Stats(), err
	}
	return s.Stats(), s.Stats().Fatal
}

// RunRecent 只补最近两天的记录。
func (s *Service) RunRecent(ctx context.Context) (Stats, error) {
	since := time.Now().Add(-48 * time.Hour)
	if err := s.runDrives(ctx, store.DriveQuery{Since: &since, OnlyUnresolved: true, Limit: s.cfg.BatchSize}, 0, nil); err != nil {
		return s.Stats(), err
	}
	if s.Stats().Fatal != nil {
		return s.Stats(), s.Stats().Fatal
	}
	if err := s.runCharging(ctx, store.ChargingQuery{Since: &since, OnlyUnresolved: true, Limit: s.cfg.BatchSize}, 0, nil); err != nil {
		return s.Stats(), err
	}
	return s.Stats(), s.Stats().Fatal
}

// RunIncremental 从水位往后补，返回新水位。
func (s *Service) RunIncremental(ctx context.Context, st store.ScanState) (store.ScanState, Stats, error) {
	// 增量要覆盖所有新记录，让水位能往前走；已解析的真实 OSM 地址在
	// ProcessDrive 里会被跳过，不会浪费高德调用。
	if err := s.runDrives(ctx, store.DriveQuery{AfterID: st.LastDriveID, Limit: s.cfg.BatchSize}, 0, &st.LastDriveID); err != nil {
		return st, s.Stats(), err
	}
	if s.Stats().Fatal != nil {
		return st, s.Stats(), s.Stats().Fatal
	}
	if err := s.runCharging(ctx, store.ChargingQuery{AfterID: st.LastChargeID, Limit: s.cfg.BatchSize}, 0, &st.LastChargeID); err != nil {
		return st, s.Stats(), err
	}
	return st, s.Stats(), s.Stats().Fatal
}

func (s *Service) runDrives(ctx context.Context, q store.DriveQuery, limit int, watermark *int64) error {
	if q.Limit <= 0 {
		q.Limit = s.cfg.BatchSize
	}
	for {
		list, err := s.store.ListDrives(ctx, q)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return nil
		}
		for _, d := range list {
			// 水位模式下遇到“刚结束、可能还没写地址”的记录要停下来，
			// 不能把水位推过去；否则这条记录永远不会被增量扫描重试。
			// RunAll 不传 watermark，不受影响。
			if watermark != nil && s.tooRecent(d.EndDate) {
				return nil
			}
			if err := s.ProcessDrive(ctx, d.ID); err != nil {
				return err
			}
			if watermark != nil {
				*watermark = d.ID
			}
			if limit > 0 && s.Stats().Drives >= limit {
				return nil
			}
			if s.Stats().Fatal != nil {
				return nil
			}
		}
		q.AfterID = list[len(list)-1].ID
	}
}

func (s *Service) runCharging(ctx context.Context, q store.ChargingQuery, limit int, watermark *int64) error {
	if q.Limit <= 0 {
		q.Limit = s.cfg.BatchSize
	}
	for {
		list, err := s.store.ListCharging(ctx, q)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return nil
		}
		for _, c := range list {
			// 同 runDrives：太新的充电记录不能推进水位。
			if watermark != nil && s.tooRecent(c.EndDate) {
				return nil
			}
			if err := s.ProcessCharging(ctx, c.ID); err != nil {
				return err
			}
			if watermark != nil {
				*watermark = c.ID
			}
			if limit > 0 && s.Stats().Charging >= limit {
				return nil
			}
			if s.Stats().Fatal != nil {
				return nil
			}
		}
		q.AfterID = list[len(list)-1].ID
	}
}

// Fatal 返回不可恢复错误（Key 无效、配额耗尽等）。
func (s *Service) Fatal() error {
	return s.Stats().Fatal
}

// ResetFatal 在配额恢复后清掉 fatal，允许继续处理。
func (s *Service) ResetFatal() {
	s.mu.Lock()
	s.stats.Fatal = nil
	s.mu.Unlock()
}
