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
}
