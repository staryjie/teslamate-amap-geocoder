//go:build integration

package store

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/staryjie/teslamate-amap-geocoder/internal/model"
)

// 集成测试会删除并重建 public 下的 TeslaMate 表，必须只指向一次性测试库。
// 运行方式：
//
//	TEST_DATABASE_URL=postgres://teslamate:teslamate@localhost:5432/teslamate_test?sslmode=disable \
//	go test -tags=integration ./internal/store
func newTestStore(t *testing.T) *Store {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL 未设置，跳过 PostgreSQL 集成测试")
	}

	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	defer admin.Close()

	var dbName string
	if err := admin.QueryRow(ctx, `select current_database()`).Scan(&dbName); err != nil {
		t.Fatalf("读取测试库名失败: %v", err)
	}
	// 防止误连生产库：只允许名字以 _test 或 _ci 结尾的库。
	if !strings.HasSuffix(dbName, "_test") && !strings.HasSuffix(dbName, "_ci") {
		t.Fatalf("拒绝在 %q 上运行破坏性集成测试；库名必须以 _test 或 _ci 结尾", dbName)
	}

	// 每次重建最小 TeslaMate 表结构，保证测试可重复。
	ddl := `
drop schema if exists geocode cascade;
drop table if exists charging_processes, drives, addresses, positions cascade;

create table positions (
	id bigserial primary key,
	latitude double precision,
	longitude double precision
);

create table addresses (
	id bigserial primary key,
	display_name varchar(512),
	name varchar(255),
	house_number varchar(255),
	road varchar(255),
	neighbourhood varchar(255),
	city varchar(255),
	county varchar(255),
	postcode varchar(255),
	state varchar(255),
	state_district varchar(255),
	country varchar(255),
	latitude double precision,
	longitude double precision,
	osm_id bigint not null,
	osm_type text not null,
	raw jsonb,
	inserted_at timestamp not null default now(),
	updated_at timestamp not null default now(),
	constraint addresses_osm_id_osm_type_index unique (osm_id, osm_type)
);

create table drives (
	id bigserial primary key,
	car_id bigint not null,
	start_date timestamp not null,
	end_date timestamp,
	start_position_id bigint references positions(id),
	end_position_id bigint references positions(id),
	start_address_id bigint references addresses(id),
	end_address_id bigint references addresses(id)
);

create table charging_processes (
	id bigserial primary key,
	car_id bigint not null,
	start_date timestamp not null,
	end_date timestamp,
	position_id bigint references positions(id),
	address_id bigint references addresses(id)
);`
	if _, err := admin.Exec(ctx, ddl); err != nil {
		t.Fatalf("初始化测试表失败: %v", err)
	}

	s, err := Open(ctx, dsn, 4, "geocode")
	if err != nil {
		t.Fatalf("打开 Store 失败: %v", err)
	}
	t.Cleanup(s.Close)
	if err := s.EnsureState(ctx); err != nil {
		t.Fatalf("初始化状态表失败: %v", err)
	}
	return s
}

func mustPosition(t *testing.T, s *Store, lat, lng float64) int64 {
	t.Helper()
	var id int64
	if err := s.Pool().QueryRow(context.Background(),
		`insert into positions (latitude, longitude) values ($1, $2) returning id`,
		lat, lng).Scan(&id); err != nil {
		t.Fatalf("插入 position 失败: %v", err)
	}
	return id
}

func mustAddress(t *testing.T, s *Store, osmID int64, osmType, display string) int64 {
	t.Helper()
	var id int64
	if err := s.Pool().QueryRow(context.Background(),
		`insert into addresses (display_name, latitude, longitude, osm_id, osm_type, raw)
		 values ($1, 30.0, 120.0, $2, $3, '{}'::jsonb) returning id`,
		display, osmID, osmType).Scan(&id); err != nil {
		t.Fatalf("插入 address 失败: %v", err)
	}
	return id
}

func mustDrive(t *testing.T, s *Store, carID int64, startPos, endPos, startAddr, endAddr *int64, endDate *time.Time) int64 {
	t.Helper()
	var id int64
	start := time.Now().Add(-2 * time.Hour)
	if err := s.Pool().QueryRow(context.Background(),
		`insert into drives (car_id, start_date, end_date, start_position_id, end_position_id, start_address_id, end_address_id)
		 values ($1, $2, $3, $4, $5, $6, $7) returning id`,
		carID, start, endDate, startPos, endPos, startAddr, endAddr).Scan(&id); err != nil {
		t.Fatalf("插入 drive 失败: %v", err)
	}
	return id
}

func ptrInt64(v int64) *int64 { return &v }

func ptrTime(v time.Time) *time.Time { return &v }

func TestEnsureStateAndScanState(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	st, err := s.GetScanState(ctx)
	if err != nil {
		t.Fatalf("读取初始水位失败: %v", err)
	}
	if st.LastDriveID != 0 || st.LastChargeID != 0 || st.LastFullScanAt != nil {
		t.Fatalf("初始水位不为空: %+v", st)
	}

	now := time.Now().UTC().Truncate(time.Second)
	want := ScanState{LastDriveID: 12, LastChargeID: 7, LastFullScanAt: &now}
	if err := s.SetScanState(ctx, want); err != nil {
		t.Fatalf("保存水位失败: %v", err)
	}
	got, err := s.GetScanState(ctx)
	if err != nil {
		t.Fatalf("再次读取水位失败: %v", err)
	}
	if got.LastDriveID != 12 || got.LastChargeID != 7 || got.LastFullScanAt == nil ||
		got.LastFullScanAt.Format("2006-01-02T15:04:05") != now.Format("2006-01-02T15:04:05") {
		t.Fatalf("水位不一致: got=%+v want=%+v", got, want)
	}
}

func TestListDrivesUnresolvedAndGet(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	pos1 := mustPosition(t, s, 30.1, 120.1)
	pos2 := mustPosition(t, s, 30.2, 120.2)
	realAddr := mustAddress(t, s, 100, "way", "真实地址")
	unknownAddr := mustAddress(t, s, 0, "unknown", "Unknown")
	ended := ptrTime(time.Now().Add(-time.Hour))

	// 1: 起点 NULL；2: 起点 unknown、终点 NULL；3: 两端真实；4: 未结束。
	d1 := mustDrive(t, s, 1, ptrInt64(pos1), ptrInt64(pos2), nil, ptrInt64(realAddr), ended)
	d2 := mustDrive(t, s, 1, ptrInt64(pos1), ptrInt64(pos2), ptrInt64(unknownAddr), nil, ended)
	d3 := mustDrive(t, s, 1, ptrInt64(pos1), ptrInt64(pos2), ptrInt64(realAddr), ptrInt64(realAddr), ended)
	_ = mustDrive(t, s, 1, ptrInt64(pos1), nil, nil, nil, nil)

	list, err := s.ListDrives(ctx, DriveQuery{OnlyUnresolved: true, Limit: 10})
	if err != nil {
		t.Fatalf("查询未解析行程失败: %v", err)
	}
	if len(list) != 2 || list[0].ID != d1 || list[1].ID != d2 {
		t.Fatalf("未解析行程不符合预期: %+v", list)
	}
	if list[0].StartLat == nil || *list[0].StartLat != 30.1 {
		t.Fatalf("起点坐标未带出: %+v", list[0])
	}

	got, err := s.GetDrive(ctx, d2)
	if err != nil {
		t.Fatalf("读取单条行程失败: %v", err)
	}
	if got.StartOSMType == nil || *got.StartOSMType != "unknown" {
		t.Fatalf("起点 osm_type 不符合预期: %+v", got)
	}

	// 水位模式：只取未解析记录时，d1 之后只剩 d2。
	after, err := s.ListDrives(ctx, DriveQuery{AfterID: d1, OnlyUnresolved: true, Limit: 10})
	if err != nil {
		t.Fatalf("按水位查询失败: %v", err)
	}
	if len(after) != 1 || after[0].ID != d2 {
		t.Fatalf("水位查询结果不符合预期: %+v", after)
	}

	// 不过滤未解析时，d1 之后应返回 d2、d3（d4 未结束被排除）；
	// 这正是增量扫描要“先推进水位、再在服务层跳过真实 OSM”的原因。
	allAfter, err := s.ListDrives(ctx, DriveQuery{AfterID: d1, Limit: 10})
	if err != nil {
		t.Fatalf("按水位查询全部记录失败: %v", err)
	}
	if len(allAfter) != 2 || allAfter[0].ID != d2 || allAfter[1].ID != d3 {
		t.Fatalf("水位全量查询结果不符合预期: %+v", allAfter)
	}
}

func TestSetDriveEndpointCAS(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	pos := mustPosition(t, s, 30.3, 120.3)
	addr := mustAddress(t, s, 200, "way", "CAS 地址")
	drive := mustDrive(t, s, 1, ptrInt64(pos), nil, nil, nil, ptrTime(time.Now().Add(-time.Hour)))

	ok, err := s.SetDriveEndpoint(ctx, drive, true, nil, addr)
	if err != nil || !ok {
		t.Fatalf("首次 CAS 应成功: ok=%v err=%v", ok, err)
	}

	// 旧值仍是 nil，但数据库已经是 addr，CAS 必须失败。
	ok, err = s.SetDriveEndpoint(ctx, drive, true, nil, addr)
	if err != nil {
		t.Fatalf("CAS 失败时返回错误: %v", err)
	}
	if ok {
		t.Fatal("旧值不匹配时 CAS 不应成功")
	}

	ok, err = s.SetDriveEndpoint(ctx, drive, true, ptrInt64(addr), addr)
	if err != nil || !ok {
		t.Fatalf("旧值匹配时 CAS 应成功: ok=%v err=%v", ok, err)
	}
}

func TestInsertAddressDedupAndCollision(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	a := model.Address{
		DisplayName: "浙江省杭州市西湖区文三路 100 号",
		OSMID:       -12345,
		OSMType:     "unknown",
		Latitude:    30.28,
		Longitude:   120.13,
		Raw:         []byte(`{"_dedupe_key":"hz-wensan-100","_source":"amap"}`),
	}
	id1, err := s.InsertAddress(ctx, a)
	if err != nil {
		t.Fatalf("首次插入失败: %v", err)
	}
	id2, err := s.InsertAddress(ctx, a)
	if err != nil {
		t.Fatalf("重复插入失败: %v", err)
	}
	if id1 != id2 {
		t.Fatalf("相同 osm_id 应复用同一行: %d != %d", id1, id2)
	}

	// 相同 osm_id 但不同地址 = 哈希碰撞，应换相邻 id 插入。
	b := a
	b.DisplayName = "另一个地址"
	id3, err := s.InsertAddress(ctx, b)
	if err != nil {
		t.Fatalf("碰撞插入失败: %v", err)
	}
	if id3 == id1 {
		t.Fatal("碰撞时不应复用旧行")
	}
	var gotOSMID int64
	if err := s.Pool().QueryRow(ctx, `select osm_id from addresses where id = $1`, id3).Scan(&gotOSMID); err != nil {
		t.Fatalf("读取碰撞行失败: %v", err)
	}
	if gotOSMID != -12346 {
		t.Fatalf("碰撞后 osm_id 应为 -12346，实际 %d", gotOSMID)
	}

	cache, err := s.LoadAMapCache(ctx)
	if err != nil {
		t.Fatalf("加载缓存失败: %v", err)
	}
	if cache["hz-wensan-100"] != id1 {
		t.Fatalf("缓存未包含首次插入行: %+v", cache)
	}
}

func TestChargingAndCounts(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	pos := mustPosition(t, s, 30.4, 120.4)
	realAddr := mustAddress(t, s, 300, "way", "充电真实地址")
	unknownAddr := mustAddress(t, s, 0, "unknown", "Unknown")
	ended := ptrTime(time.Now().Add(-time.Hour))

	// 一条起点/终点都指向 unknown 的 drive：按端点应算 2，不是 1。
	_ = mustDrive(t, s, 1, ptrInt64(pos), ptrInt64(pos), ptrInt64(unknownAddr), ptrInt64(unknownAddr), ended)
	_ = mustDrive(t, s, 1, ptrInt64(pos), ptrInt64(pos), ptrInt64(realAddr), nil, ended)

	if _, err := s.Pool().Exec(ctx,
		`insert into charging_processes (car_id, start_date, end_date, position_id, address_id)
		 values (1, now() - interval '2 hours', now() - interval '1 hour', $1, null)`, pos); err != nil {
		t.Fatalf("插入 charging 失败: %v", err)
	}
	var chargeID int64
	if err := s.Pool().QueryRow(ctx, `select max(id) from charging_processes`).Scan(&chargeID); err != nil {
		t.Fatalf("读取 charging id 失败: %v", err)
	}

	list, err := s.ListCharging(ctx, ChargingQuery{OnlyUnresolved: true, Limit: 10})
	if err != nil || len(list) != 1 {
		t.Fatalf("未解析充电不符合预期: len=%d err=%v", len(list), err)
	}
	ok, err := s.SetChargingAddress(ctx, chargeID, nil, realAddr)
	if err != nil || !ok {
		t.Fatalf("充电 CAS 应成功: ok=%v err=%v", ok, err)
	}

	c, err := s.Counts(ctx)
	if err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if c.Drives != 2 || c.Charging != 1 {
		t.Fatalf("记录数不符合预期: %+v", c)
	}
	if c.UnknownDriveRefs != 2 {
		t.Fatalf("unknown 端点应按 2 个端点计数，实际 %d", c.UnknownDriveRefs)
	}
	if c.AMapRows != 0 {
		t.Fatalf("测试数据没有负 osm_id 行，AMapRows 应为 0，实际 %d", c.AMapRows)
	}
}

func TestRecordFailureAndClear(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	s.RecordFailure(ctx, "drive:start", 42, "模拟失败", time.Minute)
	var n int
	if err := s.Pool().QueryRow(ctx, `select count(*) from geocode.failures where ref_kind = 'drive:start' and ref_id = 42`).Scan(&n); err != nil {
		t.Fatalf("读取失败记录失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("失败记录数应为 1，实际 %d", n)
	}

	s.ClearFailure(ctx, "drive:start", 42)
	if err := s.Pool().QueryRow(ctx, `select count(*) from geocode.failures where ref_kind = 'drive:start' and ref_id = 42`).Scan(&n); err != nil {
		t.Fatalf("再次读取失败记录失败: %v", err)
	}
	if n != 0 {
		t.Fatalf("成功后失败记录应清除，实际 %d", n)
	}
}
