package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/staryjie/teslamate-amap-geocoder/internal/model"
)

// ErrLocked 表示另一个实例已经持有运行锁。
var ErrLocked = errors.New("已有另一个 geocode 实例在运行")

// Store 封装 PostgreSQL 访问。
type Store struct {
	pool     *pgxpool.Pool
	schema   string
	quoted   string
	lockConn *pgxpool.Conn
}

// Open 创建连接池。
func Open(ctx context.Context, dsn string, maxConns int, schema string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("解析数据库 DSN 失败: %w", err)
	}
	if maxConns > 0 {
		cfg.MaxConns = int32(maxConns)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("创建数据库连接池失败: %w", err)
	}
	return &Store{
		pool:   pool,
		schema: schema,
		quoted: pgx.Identifier{schema}.Sanitize(),
	}, nil
}

// Pool 暴露连接池，供 healthcheck 等简单查询使用。
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

func (s *Store) Close() {
	if s.lockConn != nil {
		s.lockConn.Release()
		s.lockConn = nil
	}
	if s.pool != nil {
		s.pool.Close()
	}
}

// WaitReady 等 TeslaMate 的迁移完成。database healthy 不代表表已经建好。
func (s *Store) WaitReady(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		var ok bool
		lastErr = s.pool.QueryRow(checkCtx, `
			select to_regclass('public.drives') is not null
			   and to_regclass('public.positions') is not null
			   and to_regclass('public.addresses') is not null
			   and to_regclass('public.charging_processes') is not null`).Scan(&ok)
		cancel()
		if lastErr == nil && ok {
			return nil
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return fmt.Errorf("等待 TeslaMate 表结构超时: %w", lastErr)
			}
			return errors.New("等待 TeslaMate 表结构超时")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// EnsureState 创建本工具自己的状态 schema 和两张表，不动 TeslaMate 的表。
func (s *Store) EnsureState(ctx context.Context) error {
	stmts := []string{
		fmt.Sprintf(`create schema if not exists %s`, s.quoted),
		fmt.Sprintf(`create table if not exists %s.scan_state (
			id smallint primary key default 1 check (id = 1),
			last_drive_id bigint not null default 0,
			last_charge_id bigint not null default 0,
			last_full_scan_at timestamptz,
			updated_at timestamptz not null default now()
		)`, s.quoted),
		fmt.Sprintf(`create table if not exists %s.failures (
			ref_kind text not null,
			ref_id bigint not null,
			attempts int not null default 0,
			last_error text,
			next_retry_at timestamptz not null default now(),
			primary key (ref_kind, ref_id)
		)`, s.quoted),
		fmt.Sprintf(`insert into %s.scan_state (id) values (1) on conflict (id) do nothing`, s.quoted),
	}
	for _, stmt := range stmts {
		if _, err := s.pool.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("初始化状态表失败: %w", err)
		}
	}
	return nil
}

// TryLock 拿 PostgreSQL 会话级 advisory lock，防止两个实例同时跑。
func (s *Store) TryLock(ctx context.Context) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("获取数据库连接失败: %w", err)
	}
	var ok bool
	if err := conn.QueryRow(ctx, `select pg_try_advisory_lock(hashtext('teslamate-amap-geocoder'))`).Scan(&ok); err != nil {
		conn.Release()
		return fmt.Errorf("申请运行锁失败: %w", err)
	}
	if !ok {
		conn.Release()
		return ErrLocked
	}
	s.lockConn = conn
	return nil
}

// Unlock 释放 advisory lock。
func (s *Store) Unlock(ctx context.Context) {
	if s.lockConn == nil {
		return
	}
	_, _ = s.lockConn.Exec(ctx, `select pg_advisory_unlock(hashtext('teslamate-amap-geocoder'))`)
	s.lockConn.Release()
	s.lockConn = nil
}

// ScanState 是增量扫描的水位。
type ScanState struct {
	LastDriveID    int64
	LastChargeID   int64
	LastFullScanAt *time.Time
}

func (s *Store) GetScanState(ctx context.Context) (ScanState, error) {
	var st ScanState
	err := s.pool.QueryRow(ctx, fmt.Sprintf(`
		select last_drive_id, last_charge_id, last_full_scan_at
		from %s.scan_state where id = 1`, s.quoted)).Scan(
		&st.LastDriveID, &st.LastChargeID, &st.LastFullScanAt)
	if err != nil {
		return st, fmt.Errorf("读取扫描水位失败: %w", err)
	}
	return st, nil
}

func (s *Store) SetScanState(ctx context.Context, st ScanState) error {
	_, err := s.pool.Exec(ctx, fmt.Sprintf(`
		update %s.scan_state
		set last_drive_id = $1, last_charge_id = $2, last_full_scan_at = $3, updated_at = now()
		where id = 1`, s.quoted), st.LastDriveID, st.LastChargeID, st.LastFullScanAt)
	if err != nil {
		return fmt.Errorf("保存扫描水位失败: %w", err)
	}
	return nil
}

// Counts 用于 plan/verify 输出。
type Counts struct {
	Drives            int64
	StartNull         int64
	EndNull           int64
	Charging          int64
	ChargeNull        int64
	Addresses         int64
	AMapRows          int64
	UnknownDriveRefs  int64
	UnknownChargeRefs int64
}

func (s *Store) Counts(ctx context.Context) (Counts, error) {
	var c Counts
	err := s.pool.QueryRow(ctx, `
		select
			(select count(*) from drives),
			(select count(*) from drives where start_address_id is null),
			(select count(*) from drives where end_address_id is null),
			(select count(*) from charging_processes),
			(select count(*) from charging_processes where address_id is null),
			(select count(*) from addresses),
			(select count(*) from addresses where osm_type = 'unknown' and osm_id < 0),
			(select count(*) from drives d
			  join addresses a on a.id = d.start_address_id
			  where a.osm_type = 'unknown')
			+ (select count(*) from drives d
			  join addresses a on a.id = d.end_address_id
			  where a.osm_type = 'unknown'),
			(select count(*) from charging_processes c
			  join addresses a on a.id = c.address_id
			  where a.osm_type = 'unknown')`).Scan(
		&c.Drives, &c.StartNull, &c.EndNull, &c.Charging, &c.ChargeNull,
		&c.Addresses, &c.AMapRows, &c.UnknownDriveRefs, &c.UnknownChargeRefs)
	if err != nil {
		return c, fmt.Errorf("统计地址状态失败: %w", err)
	}
	return c, nil
}

// LoadAMapCache 把已有高德地址的 dedupe_key -> id 载入内存。
func (s *Store) LoadAMapCache(ctx context.Context) (map[string]int64, error) {
	rows, err := s.pool.Query(ctx, `
		select id, raw->>'_dedupe_key'
		from addresses
		where osm_type = 'unknown' and osm_id < 0 and raw->>'_dedupe_key' is not null`)
	if err != nil {
		return nil, fmt.Errorf("读取高德地址缓存失败: %w", err)
	}
	defer rows.Close()

	cache := make(map[string]int64)
	for rows.Next() {
		var id int64
		var key string
		if err := rows.Scan(&id, &key); err != nil {
			return nil, err
		}
		if key != "" {
			cache[key] = id
		}
	}
	return cache, rows.Err()
}

// InsertAddress 插入一条高德地址；若 dedupe_key 已存在则复用。
func (s *Store) InsertAddress(ctx context.Context, a model.Address) (int64, error) {
	for attempt := 0; attempt < 5; attempt++ {
		var id int64
		err := s.pool.QueryRow(ctx, `
			insert into addresses
				(display_name, name, house_number, road, neighbourhood, city, county,
				 postcode, state, state_district, country, latitude, longitude,
				 osm_id, osm_type, raw, inserted_at, updated_at)
			values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16, now(), now())
			on conflict (osm_id, osm_type) do nothing
			returning id`,
			a.DisplayName, a.Name, a.HouseNumber, a.Road, a.Neighbourhood, a.City, a.County,
			a.Postcode, a.State, a.StateDistrict, a.Country, a.Latitude, a.Longitude,
			a.OSMID, a.OSMType, string(a.Raw)).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, fmt.Errorf("插入地址失败: %w", err)
		}

		var existingDisplay string
		err = s.pool.QueryRow(ctx,
			`select id, coalesce(display_name, '') from addresses where osm_id = $1 and osm_type = $2`,
			a.OSMID, a.OSMType).Scan(&id, &existingDisplay)
		if err != nil {
			return 0, fmt.Errorf("读取冲突地址失败: %w", err)
		}
		if normalize(existingDisplay) == normalize(a.DisplayName) {
			return id, nil
		}
		// 哈希碰撞：换一个相邻的负 id 再试；避免 int64 下溢。
		if a.OSMID == -1<<63 {
			a.OSMID = -1
		} else {
			a.OSMID--
		}
	}
	return 0, errors.New("地址 osm_id 连续冲突，放弃插入")
}

func normalize(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), " "))
}
