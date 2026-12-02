package store

import (
	"context"
	"fmt"
)

// SampleCoordinates 随机取若干条已有地址的坐标，用于坐标校准。
func (s *Store) SampleCoordinates(ctx context.Context, limit int) ([][2]float64, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `
		select latitude, longitude from addresses
		where latitude is not null and longitude is not null
		  and latitude <> 0 and longitude <> 0
		order by random() limit $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("采样地址坐标失败: %w", err)
	}
	defer rows.Close()

	var out [][2]float64
	for rows.Next() {
		var lat, lng float64
		if err := rows.Scan(&lat, &lng); err != nil {
			return nil, err
		}
		out = append(out, [2]float64{lat, lng})
	}
	return out, rows.Err()
}
