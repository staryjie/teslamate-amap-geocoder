package logging

import (
	"errors"
	"strings"
	"testing"
)

func TestSafeErrorMasksKey(t *testing.T) {
	err := errors.New(`Get "https://restapi.amap.com/v3/geocode/regeo?key=abcdef&location=1,2": timeout`)
	got := SafeError(err)
	if strings.Contains(got, "abcdef") {
		t.Fatalf("SafeError 没有脱敏 Key: %s", got)
	}
	if !strings.Contains(got, "key=***") {
		t.Fatalf("SafeError 输出不符合预期: %s", got)
	}
}

func TestSafeErrorNil(t *testing.T) {
	if got := SafeError(nil); got != "" {
		t.Fatalf("SafeError(nil) = %q", got)
	}
}
