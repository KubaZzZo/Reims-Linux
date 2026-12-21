package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reims-linux/internal/share"
)

func TestCommands(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	keys := filepath.Join(t.TempDir(), "pair")
	ro, rw := t.TempDir(), t.TempDir()
	if err := run(ctx, []string{"pair", "--keys", keys}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	done := make(chan struct{})
	var serveErr error
	go func() {
		defer close(done)
		serveErr = run(ctx, []string{"serve", "--listen", addr, "--keys", keys, "--ro", "docs=" + ro, "--rw", "work=" + rw}, io.Discard, io.Discard)
	}()
	defer func() {
		cancel()
		<-done
		if serveErr != nil {
			t.Error(serveErr)
		}
	}()
	var out bytes.Buffer
	guest := func(op string, args ...string) error {
		out.Reset()
		return run(ctx, append([]string{op, "--keys", filepath.Join(keys, "guest"), "--host", addr}, args...), &out, io.Discard)
	}
	for {
		err = guest("list")
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(err)
		case <-done:
			t.Fatal(serveErr)
		case <-time.After(20 * time.Millisecond):
		}
	}
	var entries []share.Entry
	if err := json.Unmarshal(out.Bytes(), &entries); err != nil || len(entries) != 2 || entries[0].Path != "docs" || entries[0].Writable || entries[1].Path != "work" || !entries[1].Writable {
		t.Fatal(entries, err)
	}
	source := filepath.Join(t.TempDir(), "data")
	target := source + "-download"
	if err := os.WriteFile(source, []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := guest("put", source, "docs/拒绝"); err == nil {
		t.Fatal("wrote to RO share")
	}
	const remote = "work/示例 🎈"
	if err := guest("put", source, remote); err != nil {
		t.Fatal(err)
	}
	if err := guest("put", source, remote); err == nil {
		t.Fatal("overwrote without --replace")
	}
	if err := guest("put", "--replace", source, remote); err != nil {
		t.Fatal(err)
	}
	if err := guest("verify", source, remote); err != nil || out.String() != fmt.Sprintf("sha256 %x  7 bytes\n", sha256.Sum256([]byte("payload"))) {
		t.Fatal("verify", err, out.String())
	}
	t.Run("busy file", func(t *testing.T) {
		// An open writer denies the server's read-only sharing mode even
		// without modifying the file. Ordinary polls must still fail fast.
		writer, err := os.OpenFile(filepath.Join(rw, "示例 🎈"), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer writer.Close()
		for _, wait := range []string{"0", "1s"} {
			err := guest("verify", "--wait", wait, source, remote)
			if !errors.Is(err, share.ErrGetConflict) || out.Len() != 0 {
				t.Fatalf("ordinary verify --wait %s: %v %q", wait, err, out.String())
			}
		}
	})
	if err := guest("verify", source, "work/missing"); err == nil || out.Len() != 0 {
		t.Fatal("confirmed missing file")
	}
	if err := os.WriteFile(source, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := guest("verify", source, remote); err == nil || out.Len() != 0 {
		t.Fatal("confirmed stale file of the same size")
	}
	if err := guest("verify", "--wait", "100ms", source, remote); !errors.Is(err, context.DeadlineExceeded) || out.Len() != 0 {
		t.Fatalf("stale host content should time out without a digest: %v %q", err, out.String())
	}
	if err := guest("verify", "--wait", "100ms", source, "work/missing"); !errors.Is(err, context.DeadlineExceeded) || out.Len() != 0 {
		t.Fatalf("missing file should time out without a digest: %v %q", err, out.String())
	}
	if err := guest("verify", "--wait", "-1s", source, remote); err == nil {
		t.Fatal("accepted negative wait")
	}
	if err := guest("get", "work/missing", target); err == nil {
		t.Fatal("missing file")
	}
	if err := guest("get", remote, target); err != nil {
		t.Fatal(err)
	}
	if err := guest("get", remote, target); err == nil {
		t.Fatal("overwrote local file")
	}
	if files, err := os.ReadDir(filepath.Dir(target)); err != nil || len(files) != 2 {
		t.Fatalf("download cleanup: %v %v", files, err)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "payload" {
		t.Fatal(string(b), err)
	}
	t.Run("writer during extra poll", func(t *testing.T) {
		c, err := share.NewClient(addr, filepath.Join(keys, "guest"))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		f, err := os.Open(source)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		// Set up each state at its poll boundary, independently of host load.
		calls := 0
		get := func(req context.Context, name string, dst io.Writer) error {
			calls++
			switch calls {
			case 4:
				if err := c.Put(req, name, bytes.NewBufferString("old"), 3, false); err != nil {
					t.Fatal(err)
				}
			case 5:
				writer, err := os.OpenFile(filepath.Join(rw, "late"), os.O_RDWR, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer writer.Close()
				err = c.Get(req, name, dst)
				if !errors.Is(err, share.ErrGetConflict) {
					t.Fatalf("expected sharing conflict, got %v", err)
				}
				return err
			case 6:
				if err := c.Put(req, name, bytes.NewBufferString("changed"), 7, true); err != nil {
					t.Fatal(err)
				}
			}
			return c.Get(req, name, dst)
		}
		out.Reset()
		err = verifyFile(ctx, get, f, st, "work/late", 10*time.Second, &out)
		if err != nil || calls != 6 || out.String() != fmt.Sprintf("sha256 %x  7 bytes\n", sha256.Sum256([]byte("changed"))) {
			t.Fatalf("polls %d, output %q, error %v", calls, out.String(), err)
		}
	})
}
