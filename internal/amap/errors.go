package amap

import (
	"errors"
	"fmt"
)

var (
	// ErrRateLimited 表示 QPS 或分钟级限流，可退避重试。
	ErrRateLimited = errors.New("高德限流")
	// ErrQuotaExceeded 表示当日配额耗尽，重试无意义。
	ErrQuotaExceeded = errors.New("高德当日配额耗尽")
	// ErrFatal 表示 Key 无效、无权限、余额耗尽等不可恢复错误。
	ErrFatal = errors.New("高德接口不可恢复错误")
	// ErrOutOfCoverage 表示坐标不在高德覆盖范围（海外/台湾详细地址等）。
	ErrOutOfCoverage = errors.New("坐标不在高德覆盖范围")
)

// APIError 是高德 status=0 时返回的业务错误。
type APIError struct {
	Infocode string
	Info     string
	kind     error
}

func (e *APIError) Error() string {
	return fmt.Sprintf("高德返回错误 infocode=%s info=%s", e.Infocode, e.Info)
}

func (e *APIError) Unwrap() error { return e.kind }

func newAPIError(infocode, info string) *APIError {
	var kind error
	switch infocode {
	case "10003":
		kind = ErrQuotaExceeded
	case "10004", "10019", "10020", "10021":
		kind = ErrRateLimited
	case "20011", "20800":
		kind = ErrOutOfCoverage
	case "10001", "10002", "10005", "10009", "40000":
		kind = ErrFatal
	default:
		kind = ErrFatal
	}
	return &APIError{Infocode: infocode, Info: info, kind: kind}
}

// IsQuotaExceeded 判断是否为当日配额耗尽。
func IsQuotaExceeded(err error) bool { return errors.Is(err, ErrQuotaExceeded) }

// IsFatal 判断是否为不可恢复错误。
func IsFatal(err error) bool {
	return errors.Is(err, ErrFatal) || errors.Is(err, ErrQuotaExceeded)
}

// IsOutOfCoverage 判断是否为高德不覆盖的区域。
func IsOutOfCoverage(err error) bool { return errors.Is(err, ErrOutOfCoverage) }
