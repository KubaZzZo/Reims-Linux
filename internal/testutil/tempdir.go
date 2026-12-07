// Package testutil contains helpers for synthetic test fixtures only.
package testutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TempDir retains testing.T's cleanup and adds a bounded cleanup of the owned
// subdirectory before it. On this Windows machine, reading and then removing
// files can briefly leave externally held NAME.EXT.tmp entries. Go 1.26 retries
// sharing/access errors, but its testing cleanup does not retry DIR_NOT_EMPTY.
// Persistent errors still fail the test, and the framework cleanup still runs.
func TempDir(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() {
		real, err := filepath.EvalSymlinks(dir)
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		if err != nil || !strings.EqualFold(filepath.Clean(real), filepath.Clean(dir)) {
			t.Errorf("fixture cleanup refuses redirected directory %s: %v", dir, err)
			return
		}
		if err := removeAllRetry(dir, os.RemoveAll, time.Sleep, 100); err != nil {
			t.Errorf("fixture cleanup failed after bounded retries: %v", err)
		}
	})
	return dir
}

func cleanupRetryable(err error) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	var code syscall.Errno
	return errors.As(err, &code) && (code == 5 || code == 32 || code == 145)
}

func removeAllRetry(path string, remove func(string) error, wait func(time.Duration), attempts int) error {
	if attempts < 1 {
		return fmt.Errorf("cleanup needs at least one attempt")
	}
	for i := 0; ; i++ {
		err := remove(path)
		if err == nil || !cleanupRetryable(err) || i+1 >= attempts {
			return err
		}
		wait(20 * time.Millisecond)
	}
}
