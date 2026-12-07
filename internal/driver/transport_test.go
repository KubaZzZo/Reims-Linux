package driver

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRealLocalSocketReconnect(t *testing.T) {
	d, _, _ := fixture(t)
	path := filepath.Join(d.root, "qmp.sock")
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	address, err := localSocketAddress(cwd, path)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", address)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 2; i++ {
			conn, err := listener.Accept()
			if err != nil {
				done <- err
				return
			}
			dec := json.NewDecoder(conn)
			enc := json.NewEncoder(conn)
			err = enc.Encode(map[string]any{"QMP": map[string]any{}})
			if err != nil {
				conn.Close()
				done <- err
				return
			}
			for j := 0; j < 2; j++ {
				var req struct {
					Execute string `json:"execute"`
					ID      int    `json:"id"`
				}
				if err := dec.Decode(&req); err != nil {
					conn.Close()
					done <- err
					return
				}
				result := map[string]any{}
				if req.Execute == "query-status" {
					result["status"] = "running"
				}
				if err := enc.Encode(map[string]any{"id": req.ID, "return": result}); err != nil {
					conn.Close()
					done <- err
					return
				}
			}
			conn.Close()
		}
		done <- nil
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for i := 0; i < 2; i++ {
		ctl, err := DialLocalQMP(ctx, path, 123)
		if err != nil {
			t.Fatal(err)
		}
		status, err := ctl.Status(ctx)
		ctl.Close()
		if err != nil || status != "running" {
			t.Fatalf("local QMP status %q %v", status, err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
