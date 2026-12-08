package health

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestTrackerViolationLifecycle(t *testing.T) {
	tr := New(time.Second)
	if tr.Started() {
		t.Fatal("新建 Tracker 不应处于已启动状态")
	}

	tr.SetViolation(SourceLock, "已有另一个实例在运行", false)
	tr.SetViolation(SourceLock, "换了一条描述", false)
	got := tr.Snapshot()
	if len(got) != 1 {
		t.Fatalf("同源违规应覆盖而不是累加，实际 %d 条", len(got))
	}
	if got[0].Message != "换了一条描述" {
		t.Fatalf("消息应更新为最新一次，实际 %q", got[0].Message)
	}

	tr.MarkStarted()
	if tr.OK() {
		t.Fatal("存在未清除的违规时不应健康")
	}
	tr.Clear(SourceLock)
	if !tr.OK() {
		t.Fatal("违规清除后应恢复健康")
	}
}

func TestCheckerRun(t *testing.T) {
	tr := New(time.Second)
	c := &Checker{Tracker: tr, Version: "v1", Mode: "takeover"}

	report, err := c.Run(context.Background())
	if !errors.Is(err, ErrNotStarted) {
		t.Fatalf("未启动扫描时应返回 ErrNotStarted，实际 %v", err)
	}
	if report.OK || report.Started {
		t.Fatalf("未启动时报告不应为健康: %+v", report)
	}

	tr.MarkStarted()
	tr.MarkWork()
	report, err = c.Run(context.Background())
	if err != nil || !report.OK {
		t.Fatalf("应通过检查: err=%v report=%+v", err, report)
	}
	if report.Version != "v1" || report.Mode != "takeover" || report.LastWorkAt == nil {
		t.Fatalf("报告字段缺失: %+v", report)
	}

	c.Probe = func(context.Context) error { return errors.New("数据库不可达") }
	report, err = c.Run(context.Background())
	if err == nil || report.OK {
		t.Fatalf("探测失败时应返回错误: err=%v report=%+v", err, report)
	}
}
