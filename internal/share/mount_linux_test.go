package share

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestCacheLockAcrossExec(t *testing.T) {
	const key = "REIMS_TEST_CACHE_LOCK_DIR"
	if dir := os.Getenv(key); dir != "" {
		if os.Getenv("REIMS_TEST_CACHE_CHECK") == "1" {
			if _, err := lockCache(dir); !errors.Is(err, syscall.EWOULDBLOCK) {
				t.Fatalf("second writer: %v", err)
			}
			return
		}
		if _, err := lockCache(dir); err != nil {
			t.Fatal(err)
		}
		t.Fatal(syscall.Exec(os.Args[0], os.Args, append(os.Environ(), "REIMS_TEST_CACHE_CHECK=1")))
	}
	dir := filepath.Join(t.TempDir(), "cache")
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCacheLockAcrossExec$")
	cmd.Env = append(os.Environ(), key+"="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	fd, err := lockCache(dir)
	if err != nil {
		t.Fatalf("lock remained after process exit: %v", err)
	}
	defer syscall.Close(fd)
	if err := os.Symlink(dir, dir+"-alias"); err != nil {
		t.Fatal(err)
	}
	if _, err := lockCache(dir + "-alias"); err == nil || errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatalf("cache symlink followed: %v", err)
	}
}

func TestUserRclone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	dir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "rclone")
	if err := os.WriteFile(bin, nil, 0700); err != nil {
		t.Fatal(err)
	}
	got, err := findRclone()
	if os.Geteuid() == 0 {
		if err == nil {
			t.Fatal("root used fallback")
		}
	} else if err != nil || got != bin {
		t.Fatal(got, err)
	}
	first := filepath.Join(home, "rclone")
	if err := os.WriteFile(first, nil, 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := findRclone(); err != nil || got != first {
		t.Fatal(got, err)
	}
}
