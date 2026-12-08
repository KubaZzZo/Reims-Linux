package driver

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestDriverCallTimeoutScopesColdBootAllowance(t *testing.T) {
	for _, method := range []string{"list", "show", "validateCreate", "create", "validateSet", "set", "start", "stop", "delete", "phase", "logs", "invokeAction", "unknown"} {
		for _, action := range []string{"", "restart", "eject", "unknown"} {
			t.Run(method+"/"+action, func(t *testing.T) {
				want := 2 * time.Minute
				if method == "stop" || (method == "invokeAction" && action == "restart") {
					want = 3 * time.Minute
				}
				if got := driverCallTimeout(method, action); got != want {
					t.Fatalf("RPC bound=%v want=%v", got, want)
				}
			})
		}
	}
}

func TestAdapterColdBootDefaultHonorsShorterCallerDeadline(t *testing.T) {
	for _, method := range []string{"stop", "invokeAction"} {
		t.Run(method, func(t *testing.T) {
			d, h, name, _ := runningShutdownFixture(t)
			d.services.BootGrace = 0
			d.services.defaults()
			r, err := d.load(name)
			if err != nil {
				t.Fatal(err)
			}
			// Actual Ubuntu was still in firmware at49.9s and splash at59.6s.
			// The original35s default would already send a doomed pulse here.
			r.Lease.LaunchedAt = time.Now().Add(-60 * time.Second)
			if err := d.save(r); err != nil {
				t.Fatal(err)
			}
			r, err = d.load(name)
			if err != nil {
				t.Fatal(err)
			}
			original := *r.Lease
			dials := 0
			d.services.Dial = func(context.Context, string, int) (Control, error) {
				dials++
				return testControl{host: h, name: name}, nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			raw, _ := json.Marshal(map[string]any{"name": name, "vm_name": name, "action": "restart"})
			_, err = (&Adapter{driver: d}).handle(ctx, method, raw)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("short caller deadline: %v", err)
			}
			r, loadErr := d.load(name)
			if loadErr != nil || !reflect.DeepEqual(r.Lease, &original) || dials != 0 || h.stops != 0 || h.spawns != 1 || !h.running[name] {
				t.Fatalf("lease=%+v load=%v dials=%d force=%d spawns=%d running=%v", r.Lease, loadErr, dials, h.stops, h.spawns, h.running[name])
			}
		})
	}
}
