package health

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHTTPHealthy(t *testing.T) {
	tr := New(time.Second)
	tr.MarkStarted()

	srv := NewServer(Callbacks{
		Checks: func() *Checker {
			return &Checker{Tracker: tr, Version: "test", Mode: "fill", Probe: nil}
		},
		Ready: func(context.Context) error { return nil },
	})

	for _, path := range []string{"/healthz", "/livez", "/readyz"} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s 应返回 200，实际 %d: %s", path, rec.Code, rec.Body.String())
		}
		var r Report
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil || !r.OK || r.Version != "test" {
			t.Fatalf("%s 响应体不符合预期: %s", path, rec.Body.String())
		}
	}
}

func TestHTTPNotStarted(t *testing.T) {
	tr := New(time.Second)
	srv := NewServer(Callbacks{Checks: func() *Checker { return &Checker{Tracker: tr} }})

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	// 启动扫描完成前就报健康，会让编排器过早把流量打进来。
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("未完成启动时应返回 503，实际 %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "启动扫描尚未完成") {
		t.Fatalf("响应应说明原因，实际 %s", rec.Body.String())
	}
}

func TestHTTPViolationAndProbe(t *testing.T) {
	tr := New(time.Second)
	tr.MarkStarted()
	tr.SetViolation(SourceFatal, "INVALID_USER_KEY", false)

	var readyErr error
	srv := NewServer(Callbacks{
		Checks: func() *Checker { return &Checker{Tracker: tr} },
		Ready:  func(context.Context) error { return readyErr },
	})

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("存在违规项时应返回 503，实际 %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), SourceFatal) {
		t.Fatalf("响应应包含违规来源，实际 %s", rec.Body.String())
	}

	// 违规是进程级问题，/livez 也一样不健康。
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("livez 也应反映违规项，实际 %d", rec.Code)
	}

	tr.Clear(SourceFatal)
	readyErr = context.DeadlineExceeded
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("探测失败时应返回 503，实际 %d", rec.Code)
	}

	// /livez 不做外部探测，数据库临时不可用不应影响存活判断。
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("livez 不应受数据库探测影响，实际 %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHTTPMethodNotAllowed(t *testing.T) {
	tr := New(time.Second)
	tr.MarkStarted()
	srv := NewServer(Callbacks{Checks: func() *Checker { return &Checker{Tracker: tr} }})

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/healthz", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("非 GET 应返回 405，实际 %d", rec.Code)
	}
}
