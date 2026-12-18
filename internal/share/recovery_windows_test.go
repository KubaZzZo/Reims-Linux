package share

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reims-linux/internal/testutil"
)

func TestShareWriteRecovery(t *testing.T) {
	for _, mode := range []string{"disconnect", "stalled", "finish"} {
		t.Run(mode, func(t *testing.T) {
			root := testutil.TempDir(t)
			keys, dir := filepath.Join(root, "keys"), filepath.Join(root, "work")
			if err := Pair(keys, "127.0.0.1"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "file")
			if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			addr := "127.0.0.1:0"
			startService := func(grace time.Duration) (context.CancelFunc, <-chan error) {
				t.Helper()
				s, release, err := server(keys, []Folder{{"rw", dir, true}})
				if err != nil {
					t.Fatal(err)
				}
				ln, err := net.Listen("tcp", addr)
				if err != nil {
					release()
					t.Fatal(err)
				}
				addr = ln.Addr().String()
				stopping := make(chan struct{})
				s.RegisterOnShutdown(func() { close(stopping) })
				ctx, stop := context.WithCancel(t.Context())
				done := make(chan error, 1)
				go func() {
					err := serveTLS(ctx, s, ln, grace)
					release()
					done <- err
					close(done)
				}()
				t.Cleanup(func() {
					stop()
					<-done
				})
				return func() {
					t.Helper()
					stop()
					select {
					case <-stopping:
					case <-time.After(3 * time.Second):
						t.Fatal("shutdown did not start")
					}
				}, done
			}
			grace := 5 * time.Second
			if mode == "stalled" {
				grace = 100 * time.Millisecond
			}
			stop, done := startService(grace)
			guest := filepath.Join(keys, "guest")
			cfg, err := credentials(guest, false)
			if err != nil {
				t.Fatal(err)
			}
			conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", addr, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(10 * time.Second))
			if _, err := fmt.Fprintf(conn, "PUT /rw/file HTTP/1.1\r\nHost: %s\r\nContent-Length: 6\r\n\r\nabc", addr); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				files, err := os.ReadDir(dir)
				if err != nil || time.Now().After(deadline) {
					t.Fatalf("upload never staged: %v", err)
				}
				if len(files) == 2 && strings.HasPrefix(files[0].Name(), staging) {
					break
				}
				time.Sleep(time.Millisecond)
			}
			want := "original"
			if mode == "disconnect" {
				conn.Close()
			}
			stop()
			if mode == "finish" {
				if _, err := io.WriteString(conn, "def"); err != nil {
					t.Fatal(err)
				}
				resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusNoContent {
					t.Fatal(resp.Status)
				}
				want = "abcdef"
			}
			select {
			case err := <-done:
				if mode == "stalled" && !errors.Is(err, context.DeadlineExceeded) || mode != "stalled" && err != nil {
					t.Fatalf("unexpected stop result: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("shutdown stuck with an incomplete PUT")
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 1 || files[0].Name() != "file" {
				t.Fatalf("staging cleanup: %v %v", files, err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != want {
				t.Fatalf("after stop: %q %v", data, err)
			}
			startService(5 * time.Second)
			client, err := NewClient(addr, guest)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := client.Put(ctx, "rw/file", strings.NewReader("retry"), 5, true); err != nil {
				t.Fatal(err)
			}
			var got strings.Builder
			if err := client.Get(ctx, "rw/file", &got); err != nil || got.String() != "retry" {
				t.Fatalf("after retry: %q %v", got.String(), err)
			}
		})
	}
}
