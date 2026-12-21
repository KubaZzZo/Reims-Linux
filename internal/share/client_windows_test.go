package share

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func (x fixture) guestClient(t *testing.T) *Client {
	t.Helper()
	c, err := NewClient(strings.TrimPrefix(x.base, "https://"), x.guest)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestPollingClientTimeouts(t *testing.T) {
	x := start(t)
	ordinary := x.guestClient(t)
	polling, err := NewPollingClient(strings.TrimPrefix(x.base, "https://"), x.guest)
	if err != nil {
		t.Fatal(err)
	}
	defer polling.Close()
	normal := ordinary.http.Transport.(*http.Transport)
	retry := polling.http.Transport.(*http.Transport)
	if normal.DialContext != nil || retry.DialContext == nil {
		t.Fatal("only polling should override the default dialer")
	}
	if polling.http.Timeout != ordinary.http.Timeout || retry.TLSHandshakeTimeout != normal.TLSHandshakeTimeout {
		t.Fatal("dial timeout changed transfer or TLS timeout")
	}
	if _, err := polling.List(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
}

func TestGuest(t *testing.T) {
	x := start(t)
	c := x.guestClient(t)
	ctx := t.Context()
	path := "rw/数据 🎈 #% &+.bin"
	if err := c.Put(ctx, path, strings.NewReader("x"), 1, false); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(ctx, path, strings.NewReader("y"), 1, false); err == nil {
		t.Fatal("overwrote existing file")
	}
	entries, err := c.List(ctx, "rw")
	if err != nil || len(entries) != 1 || entries[0] != (Entry{Path: path, Writable: true, Size: 1}) {
		t.Fatal(entries, err)
	}
	if err := c.Put(ctx, "rw/empty", strings.NewReader(""), 0, false); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"读 only/file", "/absolute", "rw/../invalid", `rw\file`, "rw//file"} {
		if err := c.Put(ctx, path, strings.NewReader("x"), 1, true); err == nil {
			t.Fatal(path)
		}
	}
	for _, name := range []string{"读 only", "rw"} {
		args, cache, err := c.mountArgs(ctx, name, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		for flag, want := range map[string]string{"--file-perms": "0600", "--dir-perms": "0700", "--option": "noexec"} {
			i := slices.Index(args, flag)
			if i < 0 || i+1 >= len(args) || args[i+1] != want {
				t.Fatalf("missing %s %s for %s", flag, want, name)
			}
		}
		timeout := slices.Index(args, "--contimeout")
		if name == "rw" {
			if timeout < 0 || timeout+1 >= len(args) || args[timeout+1] != "3s" {
				t.Fatalf("missing bounded reconnect for cached writes: %v", args)
			}
		} else if timeout >= 0 {
			t.Fatal("changed read-only mount timeout")
		}
		if (cache != "") != (name == "rw") || cache != "" && !slices.Contains(args, cache) {
			t.Fatalf("wrong VFS cache for %s: %q %v", name, cache, args)
		}
		if slices.Contains(args, "--read-only") != (name == "读 only") || !slices.Contains(args, ":webdav:"+name) || !slices.Contains(args, "--client-key") || !slices.Contains(args, "--ca-cert") || slices.Contains(args, "--no-check-certificate") {
			t.Fatal(args)
		}
	}
	if _, _, err := c.mountArgs(ctx, "missing", t.TempDir()); err == nil {
		t.Fatal("unknown grant")
	}
	if _, _, err := c.mountArgs(ctx, "rw", x.ro); err == nil {
		t.Fatal("nonempty mountpoint")
	}
}

func TestConcurrentTransfers(t *testing.T) {
	x := start(t)
	c := x.guestClient(t)
	ctx := t.Context()
	var wg sync.WaitGroup
	var targets [12]string
	for i := range targets {
		targets[i] = fmt.Sprintf("并发 %d.bin", i)
		wg.Go(func() {
			path := "rw/" + targets[i]
			payload := bytes.Repeat([]byte{byte(i), 0, 255}, 128<<10)
			if err := c.Put(ctx, path, bytes.NewReader(payload), int64(len(payload)), false); err != nil {
				t.Error(err)
				return
			}
			var buf bytes.Buffer
			if err := c.Get(ctx, path, &buf); err != nil || !bytes.Equal(buf.Bytes(), payload) {
				t.Error(path, err)
			}
		})
	}
	wg.Wait()
	// Check for leaked upload staging files before DELETE can affect the listing.
	files, err := os.ReadDir(x.rw)
	if err != nil || len(files) != len(targets) {
		t.Fatalf("unexpected files before deletion: %v %v", files, err)
	}
	for _, file := range files {
		if !file.Type().IsRegular() || !slices.Contains(targets[:], file.Name()) {
			t.Fatalf("unexpected entry before deletion: %v", file)
		}
	}
	transient := make(map[string]bool)
	for i, name := range targets {
		x.check(t, "DELETE", fmt.Sprintf("/rw/并发%%20%d.bin", i), 204)
		transient[strings.TrimSuffix(name, ".bin")+".BIN.tmp"] = true
	}
	if err := checkTransferDirEmpty(x.rw, transient); err != nil {
		t.Fatal(err)
	}
}

// On Windows a deleted target can briefly acquire a NAME.BIN.tmp sibling.
// Recheck only those exact names. Never remove or ignore any directory entry.
func checkTransferDirEmpty(dir string, transient map[string]bool) error {
	for attempt := 0; ; attempt++ {
		files, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		if len(files) == 0 {
			return nil
		}
		for _, file := range files {
			if !file.Type().IsRegular() || !transient[file.Name()] {
				return fmt.Errorf("unexpected entry after deletion: %v", file)
			}
		}
		if attempt == 5 {
			return fmt.Errorf("files still present after deletion: %v", files)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestCheckTransferDirEmpty(t *testing.T) {
	const tmp = "并发 4.BIN.tmp"
	transient := map[string]bool{tmp: true}
	t.Run("transient", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, tmp)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), tmp)
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			time.AfterFunc(time.Millisecond, func() {
				if err := os.Rename(path, outside); err != nil {
					t.Error(err)
				}
			})
			if err := checkTransferDirEmpty(dir, transient); err != nil || time.Since(start) != 5*time.Millisecond {
				t.Fatalf("expected an empty directory on the first recheck, got %v after %v", err, time.Since(start))
			}
		})
	})
	for _, tc := range []struct {
		name    string
		entries []string
		wait    time.Duration
	}{
		{"persistent", []string{tmp}, 25 * time.Millisecond},
		{"staging", []string{staging + "unfinished"}, 0},
		{"target", []string{"并发 4.bin"}, 0},
		{"wrong case", []string{"并发 4.bin.tmp"}, 0},
		{"unrelated", []string{tmp, "并发 9.BIN.tmp"}, 0},
		{"read error", nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.entries == nil {
				dir = filepath.Join(dir, "missing")
			}
			for _, name := range tc.entries {
				if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				err := checkTransferDirEmpty(dir, transient)
				if err == nil || time.Since(start) != tc.wait {
					t.Fatalf("got %v after %v, want failure after %v", err, time.Since(start), tc.wait)
				}
			})
		})
	}
}

func TestLargeTransfer(t *testing.T) {
	c := start(t).guestClient(t)
	ctx := t.Context()
	const size = 64<<20 + 123
	want, got := sha256.New(), sha256.New()
	src := io.TeeReader(rand.NewChaCha8([32]byte{42}), want)
	if err := c.Put(ctx, "rw/large", src, size, false); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, "rw/large", got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want.Sum(nil), got.Sum(nil)) || !bytes.Equal(want.Sum(nil), sumFixture(size)) {
		t.Fatal("digest mismatch")
	}
}

func sumFixture(n int64) []byte {
	h := sha256.New()
	io.CopyN(h, rand.NewChaCha8([32]byte{42}), n)
	return h.Sum(nil)
}

func TestRclone(t *testing.T) {
	bin := os.Getenv("REIMS_TEST_RCLONE")
	if bin == "" {
		t.Skip("set REIMS_TEST_RCLONE to an absolute rclone path for compatibility test")
	}
	if !filepath.IsAbs(bin) {
		t.Fatal("absolute path required")
	}
	x := start(t)
	c := x.guestClient(t)
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		flags := append(c.webdavArgs(), "--cache-dir", dir, "--retries", "1", "--low-level-retries", "1")
		cmd := exec.CommandContext(t.Context(), bin, append(flags, args...)...)
		cmd.Dir = dir
		cmd.Env = mountEnv()
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		b, err := cmd.Output()
		if err != nil {
			t.Fatalf("rclone %q: %v %s", args, err, stderr.String())
		}
		return string(b)
	}
	if data := run("cat", ":webdav:读 only/file"); data != "original" {
		t.Fatal(data)
	}
	path := filepath.Join(dir, "sample")
	if err := os.WriteFile(path, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	const dest = ":webdav:rw/新建/测试 🎈.txt"
	run("copyto", path, dest)
	if list := run("lsf", ":webdav:rw/新建"); !strings.Contains(list, "测试 🎈.txt") {
		t.Fatal(list)
	}
	run("moveto", dest, ":webdav:rw/moved")
	if data := run("cat", ":webdav:rw/moved"); data != "sample" {
		t.Fatal(data)
	}
	run("deletefile", ":webdav:rw/moved")
}
