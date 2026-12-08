// Package health 维护进程健康状态，供 Docker Compose healthcheck 使用。
//
// 设计原则：健康检查只关心“这个进程还能不能干活”，不把外部的临时故障
// 当成不健康——数据库断连会自行恢复，MQTT 断开会自动重连，若因此把容器
// 标成 unhealthy，只会引发无意义的重启。docker/restart 会自行处理进程
// 崩溃，这里只把已知的、不可恢复的状态显式暴露出来。
package health

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// 违规状态来源。
const (
	SourceLock   = "lock"   // 另一个实例持有运行锁
	SourceMQTT   = "mqtt"   // 配置了 MQTT 却始终连接不上
	SourceFatal  = "fatal"  // 高德返回不可恢复错误（Key 无效等）
	SourceConfig = "config" // 配置本身有问题（例如严格模式下校准失败）
)

// Violation 描述一次“不健康”的原因。
type Violation struct {
	Source  string    `json:"source"`
	Message string    `json:"message"`
	Since   time.Time `json:"since"`

	// ClearOnce 为 true 表示首次能成功干活后自动清除；MQTT 这类
	// “也许以后能连上”的故障需要它，否则进程再也回不到健康。
	ClearOnce bool `json:"-"`
}

// Tracker 并发安全地记录违规项。零值不可用，请用 New 构造。
type Tracker struct {
	mu         sync.Mutex
	violations map[string]Violation

	started     atomic.Bool
	lastWorkAt  atomic.Int64 // UnixNano
	reportAfter time.Duration
}

// New 创建 Tracker。reportAfter 是 MQTT 在启动后等待多久仍未连通
// 才判定为不健康，留出重连时间，避免启动瞬间抖动就报红。
func New(reportAfter time.Duration) *Tracker {
	return &Tracker{
		violations:  make(map[string]Violation),
		reportAfter: reportAfter,
	}
}

// MarkStarted 标记启动扫描已经成功执行过一次。
func (t *Tracker) MarkStarted() { t.started.Store(true) }

// Started 报告是否已经成功执行过启动扫描。
func (t *Tracker) Started() bool { return t.started.Load() }

// MarkWork 记录一次成功的业务处理（例如处理了一条行程或一次充电）。
func (t *Tracker) MarkWork() { t.lastWorkAt.Store(time.Now().UnixNano()) }

// SetViolation 记录一条违规；同源已存在时保留最早的 Since。
func (t *Tracker) SetViolation(source, message string, clearOnce bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	// 同一来源可能反复触发（比如每次都拿不到锁），保留最早的出现时间，
	// 这样排障时能看出问题持续了多久，而不是被刷新成“刚刚”。
	if old, ok := t.violations[source]; ok {
		old.Message = message
		old.ClearOnce = clearOnce
		t.violations[source] = old
		return
	}
	t.violations[source] = Violation{
		Source:    source,
		Message:   message,
		Since:     time.Now(),
		ClearOnce: clearOnce,
	}
}

// Clear 清除某一条违规。
func (t *Tracker) Clear(source string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.violations, source)
}

// Snapshot 返回当前违规项的副本，按加入顺序不保证稳定，但内容一致。
func (t *Tracker) Snapshot() []Violation {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Violation, 0, len(t.violations))
	for _, v := range t.violations {
		out = append(out, v)
	}
	return out
}

// Report 是 HTTP /healthz、/readyz 的响应体，也是 CLI healthcheck 的输出。
type Report struct {
	OK         bool        `json:"ok"`
	Version    string      `json:"version,omitempty"`
	Mode       string      `json:"mode,omitempty"`
	Uptime     string      `json:"uptime,omitempty"`
	Started    bool        `json:"started"`
	LastWorkAt *time.Time  `json:"last_work_at,omitempty"`
	Violations []Violation `json:"violations,omitempty"`
	Error      string      `json:"error,omitempty"`
	CheckedAt  time.Time   `json:"checked_at"`
}

// OK 只判断 Tracker 层面的状态，不涉及外部依赖。
func (t *Tracker) OK() bool {
	return t.started.Load() && !t.Unhealthy()
}

// Unhealthy 报告是否存在违规项。
func (t *Tracker) Unhealthy() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.violations) > 0
}

// Checker 是可被 HTTP 和命令行 healthcheck 共用的检查器。
type Checker struct {
	Tracker *Tracker
	Version string
	Mode    string
	Uptime  time.Duration
	// Probe 在访问外部依赖前执行；返回错误表示进程本身不可用。
	Probe func(ctx context.Context) error
}

// ErrNotStarted 表示进程还没完成启动扫描，其中间状态不适合对外服务。
var ErrNotStarted = errors.New("启动扫描尚未完成")

// Run 执行完整检查：先做进程探测，再汇总 Tracker 违规项。
// 返回的 Report 无论成功失败都会带上已知信息，便于排障。
func (c *Checker) Run(ctx context.Context) (Report, error) {
	now := time.Now()
	r := Report{
		Version:   c.Version,
		Mode:      c.Mode,
		Uptime:    c.Uptime.Round(time.Second).String(),
		CheckedAt: now,
	}
	if c.Tracker != nil {
		r.Started = c.Tracker.Started()
		if ns := c.Tracker.lastWorkAt.Load(); ns > 0 {
			t := time.Unix(0, ns)
			r.LastWorkAt = &t
		}
		r.Violations = c.Tracker.Snapshot()
	}

	var probeErr error
	if c.Probe != nil {
		probeErr = c.Probe(ctx)
	}
	if probeErr != nil {
		r.OK = false
		return r, probeErr
	}
	r.OK = r.Started && len(r.Violations) == 0
	if !r.Started {
		return r, ErrNotStarted
	}
	if !r.OK {
		return r, errors.New("存在未恢复的异常状态")
	}
	return r, nil
}
