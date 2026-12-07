package qmp

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"
)

func TestGreetingEventsStatusAndPowerdown(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	done := make(chan error, 1)
	go func() {
		enc := json.NewEncoder(b)
		dec := json.NewDecoder(b)
		if err := enc.Encode(map[string]any{"QMP": map[string]any{"version": "synthetic"}}); err != nil {
			done <- err
			return
		}
		for _, command := range []string{"qmp_capabilities", "query-status", "system_powerdown"} {
			var req struct {
				Execute string `json:"execute"`
				ID      int    `json:"id"`
			}
			if err := dec.Decode(&req); err != nil {
				done <- err
				return
			}
			if req.Execute != command {
				t.Errorf("command %q want %q", req.Execute, command)
			}
			if command == "query-status" {
				_ = enc.Encode(map[string]any{"event": "RESUME"})
			}
			ret := map[string]any{}
			if command == "query-status" {
				ret["status"] = "running"
			}
			if err := enc.Encode(map[string]any{"id": req.ID, "return": ret}); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c, err := Connect(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	status, err := c.Status(ctx)
	if err != nil || status != "running" {
		t.Fatalf("status %s %v", status, err)
	}
	if err := c.Powerdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
func TestGreetingTimeout(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := Connect(ctx, a); err == nil {
		t.Fatal("stalled greeting accepted")
	}
}
