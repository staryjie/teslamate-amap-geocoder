package logging

import (
	"log/slog"
	"os"
	"regexp"
	"strings"
)

var keyPattern = regexp.MustCompile(`(?i)(key=)[^&\s]+`)

// New 创建结构化日志器。
func New(level, format string) *slog.Logger {
	var lv slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lv = slog.LevelDebug
	case "warn", "warning":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}

	opts := &slog.HandlerOptions{Level: lv}
	var h slog.Handler
	if strings.EqualFold(format, "json") {
		h = slog.NewJSONHandler(os.Stdout, opts)
	} else {
		h = slog.NewTextHandler(os.Stdout, opts)
	}
	return slog.New(h)
}

// SafeError 去掉错误文本里可能出现的 Key/Token，避免写进日志。
func SafeError(err error) string {
	if err == nil {
		return ""
	}
	s := keyPattern.ReplaceAllString(err.Error(), "${1}***")
	if r := []rune(s); len(r) > 500 {
		s = string(r[:500]) + "…"
	}
	return s
}
