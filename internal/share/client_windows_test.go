package share

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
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
	for i := range 12 {
		wg.Go(func() {
			path := fmt.Sprintf("rw/并发 %d.bin", i)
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
	// Exercise deletion after concurrent downloads and check for leaked staging files.
	for i := range 12 {
		x.check(t, "DELETE", fmt.Sprintf("/rw/并发%%20%d.bin", i), 204)
	}
	if files, err := os.ReadDir(x.rw); err != nil || len(files) != 0 {
		t.Fatalf("unexpected files after transfers: %v %v", files, err)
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
