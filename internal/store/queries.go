package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/staryjie/teslamate-amap-geocoder/internal/model"
)

const driveSelect = `
	select d.id, d.car_id, d.start_date, d.end_date,
	       d.start_position_id, d.end_position_id,
	       d.start_address_id, d.end_address_id,
	       sp.latitude, sp.longitude, ep.latitude, ep.longitude,
	       sa.osm_type, ea.osm_type
	from drives d
	left join positions sp on sp.id = d.start_position_id
	left join positions ep on ep.id = d.end_position_id
	left join addresses sa on sa.id = d.start_address_id
	left join addresses ea on ea.id = d.end_address_id`

const unresolvedDrive = `(
	(d.start_address_id is null and d.start_position_id is not null)
	or (sa.osm_type = 'unknown' and d.start_position_id is not null)
	or (d.end_address_id is null and d.end_position_id is not null)
	or (ea.osm_type = 'unknown' and d.end_position_id is not null)
)`

// DriveQuery 控制批量查询范围。
type DriveQuery struct {
	AfterID        int64
	Since          *time.Time
	OnlyUnresolved bool
	Limit          int
}

// ListDrives 按 id 升序分页返回行程。
func (s *Store) ListDrives(ctx context.Context, q DriveQuery) ([]model.Drive, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	args := make([]any, 0, 4)
	where := []string{"d.end_date is not null"}

	if q.AfterID > 0 {
		args = append(args, q.AfterID)
		where = append(where, fmt.Sprintf("d.id > $%d", len(args)))
	}
	if q.Since != nil {
		args = append(args, *q.Since)
		where = append(where, fmt.Sprintf("d.end_date >= $%d", len(args)))
	}
	if q.OnlyUnresolved {
		where = append(where, unresolvedDrive)
	}
	args = append(args, limit)
	sql := driveSelect + " where " + strings.Join(where, " and ") +
		fmt.Sprintf(" order by d.id limit $%d", len(args))

	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("查询行程失败: %w", err)
	}
	defer rows.Close()
	return scanDrives(rows)
}

// GetDrive 读取单条行程。
func (s *Store) GetDrive(ctx context.Context, id int64) (model.Drive, error) {
	rows, err := s.pool.Query(ctx, driveSelect+" where d.id = $1", id)
	if err != nil {
		return model.Drive{}, fmt.Errorf("查询行程失败: %w", err)
	}
	defer rows.Close()
	list, err := scanDrives(rows)
	if err != nil {
		return model.Drive{}, err
	}
	if len(list) == 0 {
		return model.Drive{}, pgx.ErrNoRows
	}
	return list[0], nil
}

func scanDrives(rows pgx.Rows) ([]model.Drive, error) {
	var out []model.Drive
	for rows.Next() {
		var d model.Drive
		if err := rows.Scan(
			&d.ID, &d.CarID, &d.StartDate, &d.EndDate,
			&d.StartPositionID, &d.EndPositionID,
			&d.StartAddressID, &d.EndAddressID,
			&d.StartLat, &d.StartLng, &d.EndLat, &d.EndLng,
			&d.StartOSMType, &d.EndOSMType,
		); err != nil {
			return nil, fmt.Errorf("读取行程行失败: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

const chargingSelect = `
	select c.id, c.car_id, c.start_date, c.end_date,
	       c.position_id, c.address_id, p.latitude, p.longitude, a.osm_type
	from charging_processes c
	left join positions p on p.id = c.position_id
	left join addresses a on a.id = c.address_id`

const unresolvedCharging = `(
	(c.address_id is null and c.position_id is not null)
	or (a.osm_type = 'unknown' and c.position_id is not null)
)`

// ChargingQuery 控制充电记录批量查询范围。
type ChargingQuery struct {
	AfterID        int64
	Since          *time.Time
	OnlyUnresolved bool
	Limit          int
}

func (s *Store) ListCharging(ctx context.Context, q ChargingQuery) ([]model.Charging, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	args := make([]any, 0, 4)
	where := []string{"c.end_date is not null"}

	if q.AfterID > 0 {
		args = append(args, q.AfterID)
		where = append(where, fmt.Sprintf("c.id > $%d", len(args)))
	}
	if q.Since != nil {
		args = append(args, *q.Since)
		where = append(where, fmt.Sprintf("c.end_date >= $%d", len(args)))
	}
	if q.OnlyUnresolved {
		where = append(where, unresolvedCharging)
	}
	args = append(args, limit)
	sql := chargingSelect + " where " + strings.Join(where, " and ") +
		fmt.Sprintf(" order by c.id limit $%d", len(args))

	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("查询充电记录失败: %w", err)
	}
	defer rows.Close()
	return scanCharging(rows)
}

func (s *Store) GetCharging(ctx context.Context, id int64) (model.Charging, error) {
	rows, err := s.pool.Query(ctx, chargingSelect+" where c.id = $1", id)
	if err != nil {
		return model.Charging{}, fmt.Errorf("查询充电记录失败: %w", err)
	}
	defer rows.Close()
	list, err := scanCharging(rows)
	if err != nil {
		return model.Charging{}, err
	}
	if len(list) == 0 {
		return model.Charging{}, pgx.ErrNoRows
	}
	return list[0], nil
}

func scanCharging(rows pgx.Rows) ([]model.Charging, error) {
	var out []model.Charging
	for rows.Next() {
		var c model.Charging
		if err := rows.Scan(
			&c.ID, &c.CarID, &c.StartDate, &c.EndDate,
			&c.PositionID, &c.AddressID, &c.Lat, &c.Lng, &c.OSMType,
		); err != nil {
			return nil, fmt.Errorf("读取充电行失败: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetDriveEndpoint 用 CAS 更新行程起点或终点地址。
// old 为读取时的值；只有它没被别人改过才写入。
func (s *Store) SetDriveEndpoint(ctx context.Context, driveID int64, start bool, old *int64, newID int64) (bool, error) {
	col := "end_address_id"
	if start {
		col = "start_address_id"
	}
	tag, err := s.pool.Exec(ctx, fmt.Sprintf(
		`update drives set %s = $2 where id = $1 and %s is not distinct from $3`, col, col),
		driveID, newID, old)
	if err != nil {
		return false, fmt.Errorf("更新行程地址失败: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// SetChargingAddress 用 CAS 更新充电地址。
func (s *Store) SetChargingAddress(ctx context.Context, id int64, old *int64, newID int64) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`update charging_processes set address_id = $2 where id = $1 and address_id is not distinct from $3`,
		id, newID, old)
	if err != nil {
		return false, fmt.Errorf("更新充电地址失败: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// LatestEndedDriveID 返回某辆车最近一条已结束行程。
func (s *Store) LatestEndedDriveID(ctx context.Context, carID int64) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		select id from drives
		where car_id = $1 and end_date is not null
		order by end_date desc, id desc limit 1`, carID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("查询最近行程失败: %w", err)
	}
	return id, nil
}

// LatestEndedChargingID 返回某辆车最近一条已结束充电。
func (s *Store) LatestEndedChargingID(ctx context.Context, carID int64) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		select id from charging_processes
		where car_id = $1 and end_date is not null
		order by end_date desc, id desc limit 1`, carID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("查询最近充电失败: %w", err)
	}
	return id, nil
}

// RecordFailure 记录失败并安排退避重试。
func (s *Store) RecordFailure(ctx context.Context, kind string, id int64, msg string, retryAfter time.Duration) {
	_, _ = s.pool.Exec(ctx, fmt.Sprintf(`
		insert into %s.failures (ref_kind, ref_id, attempts, last_error, next_retry_at)
		values ($1, $2, 1, $3, now() + make_interval(secs => $4))
		on conflict (ref_kind, ref_id) do update
		set attempts = %s.failures.attempts + 1,
		    last_error = excluded.last_error,
		    next_retry_at = excluded.next_retry_at`, s.quoted, s.quoted),
		kind, id, truncate(msg, 500), retryAfter.Seconds())
}

// ClearFailure 成功后清除失败记录。
func (s *Store) ClearFailure(ctx context.Context, kind string, id int64) {
	_, _ = s.pool.Exec(ctx, fmt.Sprintf(
		`delete from %s.failures where ref_kind = $1 and ref_id = $2`, s.quoted), kind, id)
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// IsNotFound 便于调用方判断记录不存在。
func IsNotFound(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
