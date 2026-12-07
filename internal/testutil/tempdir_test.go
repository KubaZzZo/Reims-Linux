package testutil

import (
	"errors"
	"io/fs"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func TestCleanupDoesNotSuppressErrors(t *testing.T) {
	errWant := errors.New("permanent fixture failure")
	calls := 0
	err := removeAllRetry("synthetic", func(string) error { calls++; return errWant }, func(time.Duration) { t.Fatal("non-retryable error was delayed") }, 4)
	if !errors.Is(err, errWant) || calls != 1 {
		t.Fatalf("permanent error: calls=%d err=%v", calls, err)
	}
}
func TestWindowsCleanupRetryIsBounded(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows error codes")
	}
	transient := &fs.PathError{Op: "unlinkat", Path: "synthetic", Err: syscall.Errno(145)}
	calls, waits := 0, 0
	err := removeAllRetry("synthetic", func(string) error {
		calls++
		if calls < 3 {
			return transient
		}
		return nil
	}, func(time.Duration) { waits++ }, 4)
	if err != nil || calls != 3 || waits != 2 {
		t.Fatalf("transient retry: calls=%d waits=%d err=%v", calls, waits, err)
	}
	calls = 0
	err = removeAllRetry("synthetic", func(string) error { calls++; return transient }, func(time.Duration) {}, 4)
	if !errors.Is(err, syscall.Errno(145)) || calls != 4 {
		t.Fatalf("persistent error suppressed: calls=%d err=%v", calls, err)
	}
}
