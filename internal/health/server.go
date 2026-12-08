package health

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// Server 是常驻模式下的本地健康检查 HTTP 服务。
//
// 只绑定在容器网络内的回环/私有地址，不对外暴露业务数据；
// /livez 只证明进程还在跑，/readyz 会检查数据库连通性并汇总
// Tracker 的违规状态。
type Server struct {
	srv     *http.Server
	checker Callbacks
}

// Callbacks 由调用方提供，避免 health 包依赖 store/service。
type Callbacks struct {
	// Checks 返回 Tracker、版本、模式等信息；在每次请求时调用，
	// 这样 Uptime 等字段始终是最新的。
	Checks func() *Checker
	// Ready 在 /readyz 中执行，通常是 select 1。
	Ready func(ctx context.Context) error
}

// NewServer 创建健康检查服务。
func NewServer(cb Callbacks) *Server {
	s := &Server{checker: cb}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleLive)
	mux.HandleFunc("/livez", s.handleLive)
	mux.HandleFunc("/readyz", s.handleReady)
	s.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	return s
}

// Handler 暴露 ServeMux，便于单元测试用 httptest 直接打。
func (s *Server) Handler() http.Handler { return s.srv.Handler }

// ListenAndServe 同步启动，调用方应放在 goroutine 中并自行处理返回的
// http.ErrServerClosed（正常关闭时）。
func (s *Server) ListenAndServe(addr string) error {
	s.srv.Addr = addr
	return s.srv.ListenAndServe()
}

// Shutdown 在 ctx 超时内优雅关闭。
func (s *Server) Shutdown(ctx context.Context) error {
	return s.srv.Shutdown(ctx)
}

func (s *Server) handleLive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, Report{
			OK:        false,
			CheckedAt: time.Now(),
		})
		return
	}
	c := s.checker.Checks()
	c.Probe = nil
	writeReport(w, c, r.Context())
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, Report{
			OK:        false,
			CheckedAt: time.Now(),
		})
		return
	}
	c := s.checker.Checks()
	c.Probe = s.checker.Ready
	writeReport(w, c, r.Context())
}

func writeReport(w http.ResponseWriter, c *Checker, ctx context.Context) {
	report, err := c.Run(ctx)
	code := http.StatusOK
	if err != nil {
		code = http.StatusServiceUnavailable
		// Docker 的 healthcheck 日志只保留进程输出，不会带上响应体；
		// 把原因写进 body，配合 healthcheck-http 才能在排障时看到具体问题。
		report.Error = err.Error()
	}
	// HTTP 状态码已经表达成败，响应体里的 ok 与之一致，方便一眼判断。
	report.OK = err == nil
	writeJSON(w, code, report)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// IsClientGone 判断监听错误是否只是“服务被关闭”，调用方据此忽略日志。
func IsClientGone(err error) bool {
	return err == nil || errors.Is(err, http.ErrServerClosed) || strings.Contains(err.Error(), "closed")
}
