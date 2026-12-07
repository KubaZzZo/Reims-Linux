package driver

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPrimarySDLWindowMatchesOnlyNamedFirstDisplay(t *testing.T) {
	target := DisplayTarget{PID: 123, ProcessIdentity: "created-at-1", Title: displayTitle(displayName("ubuntu"))}
	for _, tc := range []struct {
		name string
		w    displayWindow
		want bool
	}{
		{"hidden-primary", displayWindow{pid: 123, class: "SDL_app", title: target.Title}, true},
		{"visible-primary", displayWindow{pid: 123, class: "SDL_app", title: target.Title, visible: true}, true},
		{"visible-grabbed", displayWindow{pid: 123, class: "SDL_app", title: target.Title + " - Press Ctrl-Alt-G to exit grab", visible: true}, true},
		{"hidden-grabbed", displayWindow{pid: 123, class: "SDL_app", title: target.Title + " - Press Ctrl-Alt-G to exit grab"}, false},
		{"secondary", displayWindow{pid: 123, class: "SDL_app", title: "QEMU (reims-linux-ubuntu-1)"}, false},
		{"other-vm", displayWindow{pid: 123, class: "SDL_app", title: "QEMU (reims-linux-ubuntu2-0)"}, false},
		{"other-pid", displayWindow{pid: 124, class: "SDL_app", title: target.Title}, false},
		{"other-class", displayWindow{pid: 123, class: "Other", title: target.Title}, false},
		{"unnamed", displayWindow{pid: 123, class: "SDL_app", title: "QEMU"}, false},
		{"stopped", displayWindow{pid: 123, class: "SDL_app", title: target.Title + " [Stopped]"}, false},
		{"trailing-text", displayWindow{pid: 123, class: "SDL_app", title: target.Title + " anything"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := primarySDLWindow(tc.w, target); got != tc.want {
				t.Fatalf("match=%v want=%v", got, tc.want)
			}
		})
	}
}

func TestSDLRecoveryWaitAndFailClosed(t *testing.T) {
	for _, scenario := range []string{"delayed", "visible", "ambiguous", "process-changed", "show-failed", "timeout", "never-visible", "enumeration-failed"} {
		t.Run(scenario, func(t *testing.T) {
			target := DisplayTarget{PID: 123, ProcessIdentity: "created-at-1", Title: displayTitle(displayName("ubuntu"))}
			w := displayWindow{handle: 11, pid: 123, class: "SDL_app", title: target.Title, visible: scenario == "visible"}
			calls, shown := 0, 0
			check := func() error {
				if scenario == "process-changed" {
					return errors.New("process creation identity changed")
				}
				return nil
			}
			windows := func() ([]displayWindow, error) {
				calls++
				if scenario == "enumeration-failed" {
					return nil, errors.New("enumeration failed")
				}
				if scenario == "timeout" || (scenario == "delayed" && calls == 1) {
					return []displayWindow{{handle: 12, pid: 123, class: "SDL_app", title: "QEMU (reims-linux-ubuntu-1)"}}, nil
				}
				if scenario == "ambiguous" {
					other := w
					other.handle++
					return []displayWindow{w, other}, nil
				}
				return []displayWindow{w}, nil
			}
			show := func(hwnd uintptr) error {
				shown++
				if hwnd != w.handle {
					t.Fatal("revealed the wrong window")
				}
				if scenario == "show-failed" {
					return errors.New("show failed")
				}
				w.visible = scenario != "never-visible"
				return nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 180*time.Millisecond)
			defer cancel()
			result, err := waitSDLDisplay(ctx, target, check, windows, show)
			if scenario == "delayed" || scenario == "visible" {
				if err != nil {
					t.Fatal(err)
				}
				want := 1
				if scenario == "visible" {
					want = 0
				}
				if shown != want || result == "" {
					t.Fatalf("shown=%d result=%q", shown, result)
				}
			} else {
				if err == nil {
					t.Fatal("unsafe or unavailable window accepted")
				}
				if scenario != "show-failed" && scenario != "never-visible" && shown != 0 {
					t.Fatal("unproven window was revealed")
				}
				if (scenario == "timeout" || scenario == "never-visible") && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("wait was not bounded by context: %v", err)
				}
			}
			if shown > 1 {
				t.Fatal("repeated the reveal operation")
			}
		})
	}
}

func TestStartRestoresDisplayOnlyAfterReadyOnSameLease(t *testing.T) {
	for _, scenario := range []string{"ready", "headless", "qmp-failed", "qmp-paused", "reveal-failed", "legacy", "identity-missing", "authority-changed"} {
		t.Run(scenario, func(t *testing.T) {
			d, h, req := fixture(t)
			ctx := context.Background()
			if scenario == "headless" {
				req.Options["display"] = "none"
			}
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			ready, reveals := false, 0
			d.services.Dial = func(context.Context, string, int) (Control, error) {
				if scenario == "qmp-failed" {
					return nil, errors.New("QMP unavailable")
				}
				return displayReadyControl{status: func() string {
					if scenario == "qmp-paused" {
						return "paused"
					}
					ready = true
					return "running"
				}}, nil
			}
			d.services.RestoreDisplay = func(ctx context.Context, target DisplayTarget) (string, error) {
				reveals++
				if !ready || target.Title != "QEMU (reims-linux-ubuntu-0)" || target.PID <= 0 || target.ProcessIdentity != "synthetic-creation-identity" {
					t.Fatalf("reveal before ready or wrong target: %+v", target)
				}
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 3*time.Second {
					t.Fatal("recovery has no bounded deadline")
				}
				if scenario == "reveal-failed" {
					return "", errors.New("primary display did not appear")
				}
				return "already visible; unchanged", nil
			}
			if scenario == "identity-missing" {
				d.services.ProcessIdentity = func(int) (string, bool, error) { return "", false, nil }
			}
			err := d.Start(ctx, req.Name)
			wantErr := scenario == "qmp-failed" || scenario == "qmp-paused" || scenario == "reveal-failed" || scenario == "identity-missing"
			if (err != nil) != wantErr {
				t.Fatalf("start err=%v wantErr=%v", err, wantErr)
			}
			if scenario == "reveal-failed" {
				logs, logErr := d.Logs(ctx, req.Name, false)
				if logErr != nil || !strings.Contains(logs, "primary display did not appear") || !strings.Contains(err.Error(), "run-") {
					t.Fatalf("reveal failure diagnosis lost: %s %v %v", logs, logErr, err)
				}
			}
			r, err := d.load(req.Name)
			if err != nil || r.Lease == nil || r.Lease.PID <= 0 || !h.running[req.Name] {
				t.Fatalf("display handling lost host lease: %+v %v", r, err)
			}
			if scenario == "legacy" {
				r.Lease.DisplayName = ""
				if err := d.save(r); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "authority-changed" {
				d.services.Authority = "other-host"
			}
			before := reveals
			_ = d.Start(ctx, req.Name)
			if h.spawns != 1 {
				t.Fatal("repeat Start replaced the host process")
			}
			wantReveals := 0
			if scenario == "ready" || scenario == "reveal-failed" {
				wantReveals = 1
			}
			if reveals-before != wantReveals {
				t.Fatalf("repeat reveals=%d want=%d", reveals-before, wantReveals)
			}
			if scenario != "headless" && !strings.Contains(strings.Join(h.args, " "), "-name reims-linux-ubuntu") {
				t.Fatal("host process was not launched with the explicit display name")
			}
			if scenario == "headless" && slices.Contains(h.args, "-name") {
				t.Fatal("headless VM was given a display name")
			}
			if scenario == "reveal-failed" {
				d.services.RestoreDisplay = func(context.Context, DisplayTarget) (string, error) { return "restored", nil }
				if err := d.Start(ctx, req.Name); err != nil || h.spawns != 1 {
					t.Fatalf("display retry did not recover the same lease: %v spawns=%d", err, h.spawns)
				}
			}
		})
	}
}

func TestDisplayNameCannotBeChangedInLease(t *testing.T) {
	d, _, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	r, _ := d.load(req.Name)
	r.Lease.DisplayName = "another-vm"
	if err := d.save(r); err != nil {
		t.Fatal(err)
	}
	if _, err := d.load(req.Name); err == nil {
		t.Fatalf("foreign display lease accepted: %+v", r.Lease)
	}
}

type displayReadyControl struct{ status func() string }

func (c displayReadyControl) Status(context.Context) (string, error) { return c.status(), nil }
func (c displayReadyControl) Powerdown(context.Context) error        { return nil }
func (c displayReadyControl) Close() error                           { return nil }
