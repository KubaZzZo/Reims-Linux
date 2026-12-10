package driver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Nwflower/reims-go/pkg/pluginsdk"
)

type shutdownControl struct {
	powerdown func(context.Context) error
}

func (c shutdownControl) Status(context.Context) (string, error) { return "running", nil }
func (c shutdownControl) Close() error                           { return nil }
func (c shutdownControl) Powerdown(ctx context.Context) error    { return c.powerdown(ctx) }

type shutdownHost struct {
	*testHost
	check func(context.Context, pluginsdk.VMRef) (bool, error)
}

func (h shutdownHost) IsVMProcessRunningByRef(ctx context.Context, ref pluginsdk.VMRef) (bool, error) {
	return h.check(ctx, ref)
}

func runningShutdownFixture(t *testing.T) (*Driver, *testHost, string, Lease) {
	t.Helper()
	d, h, req := fixture(t)
	if _, err := d.Create(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(context.Background(), req.Name); err != nil {
		t.Fatal(err)
	}
	r, err := d.load(req.Name)
	if err != nil || r.Lease == nil {
		t.Fatalf("running lease: %+v %v", r, err)
	}
	return d, h, req.Name, *r.Lease
}

func TestColdBootStopDefersOnlyPowerdownUntilGrace(t *testing.T) {
	for _, directRestart := range []bool{false, true} {
		t.Run(map[bool]string{false: "desktop-stop-start", true: "driver-restart"}[directRestart], func(t *testing.T) {
			d, h, name, lease := runningShutdownFixture(t)
			const grace = 120 * time.Millisecond
			d.services.BootGrace = grace
			d.services.ShutdownTimeout = 70 * time.Millisecond
			if lease.LaunchedAt.IsZero() || time.Until(lease.LaunchedAt) > 0 {
				t.Fatalf("spawn launch timestamp not persisted: %+v", lease)
			}
			// An already-running Start must retain the original launch age.
			if err := d.Start(context.Background(), name); err != nil {
				t.Fatal(err)
			}
			r, _ := d.load(name)
			if !r.Lease.LaunchedAt.Equal(lease.LaunchedAt) {
				t.Fatal("Start retry reset boot grace")
			}
			presses, ignored := 0, 0
			d.services.Dial = func(context.Context, string, int) (Control, error) {
				return shutdownControl{powerdown: func(context.Context) error {
					presses++
					if time.Since(lease.LaunchedAt) < grace {
						// QEMU accepts the command even though ACPI has not yet
						// enabled its power button and discards this early pulse.
						ignored++
						return nil
					}
					h.running[name] = false
					return nil
				}}, nil
			}
			var err error
			if directRestart {
				err = d.Restart(context.Background(), name)
			} else {
				err = d.Stop(context.Background(), name, false)
				if err == nil {
					err = d.Start(context.Background(), name)
				}
			}
			if err != nil {
				t.Fatalf("early reboot: %v (presses=%d ignored=%d)", err, presses, ignored)
			}
			r, err = d.load(name)
			if err != nil || r.Lease == nil || r.Lease.PID == lease.PID || !r.Lease.LaunchedAt.After(lease.LaunchedAt) {
				t.Fatalf("replacement lease: %+v %v", r.Lease, err)
			}
			if presses != 1 || ignored != 0 || h.stops != 0 || h.spawns != 2 || !h.running[name] {
				t.Fatalf("presses=%d ignored=%d force=%d spawns=%d running=%v", presses, ignored, h.stops, h.spawns, h.running[name])
			}
		})
	}
}

func TestColdBootGraceCompatibilityAndForce(t *testing.T) {
	for _, mode := range []string{"mature", "legacy", "force", "future-clock"} {
		t.Run(mode, func(t *testing.T) {
			d, h, name, _ := runningShutdownFixture(t)
			d.services.BootGrace = time.Second
			r, _ := d.load(name)
			switch mode {
			case "mature":
				r.Lease.LaunchedAt = time.Now().Add(-time.Hour)
			case "legacy":
				r.Lease.LaunchedAt = time.Time{}
			case "future-clock":
				d.services.BootGrace = 40 * time.Millisecond
				r.Lease.LaunchedAt = time.Now().Add(time.Hour)
			}
			if err := d.save(r); err != nil {
				t.Fatal(err)
			}
			if mode == "legacy" {
				b, err := json.Marshal(r.Lease)
				var fields map[string]json.RawMessage
				if err != nil || json.Unmarshal(b, &fields) != nil || fields["launched_at"] != nil {
					t.Fatalf("zero launch timestamp should be omitted: %s %v", b, err)
				}
			}
			presses := 0
			d.services.Dial = func(context.Context, string, int) (Control, error) {
				return shutdownControl{powerdown: func(context.Context) error {
					presses++
					h.running[name] = false
					return nil
				}}, nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			started := time.Now()
			if err := d.Stop(ctx, name, mode == "force"); err != nil {
				t.Fatal(err)
			}
			if mode == "future-clock" && time.Since(started) < d.services.BootGrace {
				t.Fatal("future clock bypassed grace")
			}
			wantPress, wantForce := 1, 0
			if mode == "force" {
				wantPress, wantForce = 0, 1
			}
			if presses != wantPress || h.stops != wantForce || h.spawns != 1 {
				t.Fatalf("presses=%d force=%d spawns=%d", presses, h.stops, h.spawns)
			}
		})
	}
}

func TestColdBootGraceObservesExitAndAuthority(t *testing.T) {
	for _, mode := range []string{"exit", "lost-authority", "untracked-live-process"} {
		t.Run(mode, func(t *testing.T) {
			d, h, name, lease := runningShutdownFixture(t)
			d.services.BootGrace = time.Second
			checks, presses := 0, 0
			d.services.Host = shutdownHost{testHost: h, check: func(ctx context.Context, ref pluginsdk.VMRef) (bool, error) {
				checks++
				if checks > 1 {
					if mode == "lost-authority" {
						return false, errors.New("broker unavailable")
					}
					h.running[name] = false
				}
				return h.IsVMProcessRunningByRef(ctx, ref)
			}}
			if mode == "untracked-live-process" {
				d.services.ProcessIdentity = func(int) (string, bool, error) { return lease.ProcessIdentity, true, nil }
			}
			d.services.Dial = func(context.Context, string, int) (Control, error) {
				presses++
				return nil, errors.New("unexpected QMP during grace")
			}
			err := d.Stop(context.Background(), name, false)
			if (err == nil) != (mode == "exit") {
				t.Fatalf("stop=%v", err)
			}
			r, _ := d.load(name)
			if (r.Lease == nil) != (mode == "exit") || presses != 0 || h.stops != 0 || h.spawns != 1 {
				t.Fatalf("lease=%+v QMP=%d force=%d spawns=%d", r.Lease, presses, h.stops, h.spawns)
			}
		})
	}
}

func TestColdBootShutdownFailureRetainsOriginalLease(t *testing.T) {
	for _, mode := range []string{"timeout", "restart-timeout", "cancel-grace", "deadline-grace", "dial-deadline", "powerdown-cancel", "host-deadline"} {
		t.Run(mode, func(t *testing.T) {
			d, h, name, lease := runningShutdownFixture(t)
			d.services.BootGrace = 15 * time.Millisecond
			d.services.ShutdownTimeout = 35 * time.Millisecond
			presses := 0
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			wantErr := error(context.DeadlineExceeded)
			d.services.Dial = func(qctx context.Context, _ string, _ int) (Control, error) {
				if mode == "dial-deadline" {
					// This must be the actual shutdown deadline, not a fresh5s
					// budget outside ShutdownTimeout.
					deadline, ok := qctx.Deadline()
					if !ok || time.Until(deadline) > d.services.ShutdownTimeout {
						return nil, errors.New("QMP dial exceeded shutdown budget")
					}
					<-qctx.Done()
					return nil, qctx.Err()
				}
				return shutdownControl{powerdown: func(pctx context.Context) error {
					presses++
					if mode == "powerdown-cancel" {
						cancel()
						<-pctx.Done()
						return pctx.Err()
					}
					return nil // QEMU acceptance alone cannot prove guest acknowledgement.
				}}, nil
			}
			if mode == "cancel-grace" {
				d.services.BootGrace = time.Second
				timer := time.AfterFunc(15*time.Millisecond, cancel)
				defer timer.Stop()
				wantErr = context.Canceled
			}
			if mode == "deadline-grace" || mode == "host-deadline" {
				d.services.BootGrace = time.Second
				var deadlineCancel context.CancelFunc
				ctx, deadlineCancel = context.WithTimeout(ctx, 20*time.Millisecond)
				defer deadlineCancel()
			}
			if mode == "host-deadline" {
				d.services.Host = shutdownHost{testHost: h, check: func(check context.Context, _ pluginsdk.VMRef) (bool, error) {
					if deadline, ok := check.Deadline(); !ok || time.Until(deadline) > 5*time.Second {
						return false, errors.New("host query unbounded")
					}
					<-check.Done()
					return false, check.Err()
				}}
			}
			if mode == "powerdown-cancel" {
				wantErr = context.Canceled
			}
			var err error
			if mode == "restart-timeout" {
				err = d.Restart(ctx, name)
			} else {
				err = d.Stop(ctx, name, false)
			}
			if !errors.Is(err, wantErr) {
				t.Fatalf("shutdown error=%v want=%v", err, wantErr)
			}
			r, loadErr := d.load(name)
			if loadErr != nil || r.Lease == nil || !reflect.DeepEqual(*r.Lease, lease) || !h.running[name] || h.stops != 0 || h.spawns != 1 {
				t.Fatalf("original process/lease lost: %+v %v running=%v force=%d spawns=%d", r.Lease, loadErr, h.running[name], h.stops, h.spawns)
			}
			wantPress := 1
			if mode == "cancel-grace" || mode == "deadline-grace" || mode == "dial-deadline" || mode == "host-deadline" {
				wantPress = 0
			}
			if presses != wantPress {
				t.Fatalf("presses=%d want=%d", presses, wantPress)
			}
		})
	}
}

func TestColdBootGraceSurvivesSidecarReopen(t *testing.T) {
	d, h, name, lease := runningShutdownFixture(t)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d.unlock = nil
	reopened, err := Open(filepath.Dir(d.root), d.services)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reopened.services.BootGrace = 60 * time.Millisecond
	r, err := reopened.load(name)
	if err != nil || !reflect.DeepEqual(r.Lease, &lease) {
		t.Fatalf("recovered launch age: %+v %v", r.Lease, err)
	}
	presses := 0
	reopened.services.Dial = func(context.Context, string, int) (Control, error) {
		return shutdownControl{powerdown: func(context.Context) error {
			presses++
			if time.Since(lease.LaunchedAt) < reopened.services.BootGrace {
				return errors.New("reopen bypassed persisted boot grace")
			}
			h.running[name] = false
			return nil
		}}, nil
	}
	if err := reopened.Stop(context.Background(), name, false); err != nil || presses != 1 {
		t.Fatalf("stop after reopen: %v presses=%d", err, presses)
	}
	if _, err := os.Stat(filepath.Join(reopened.root, name, "disk.qcow2")); err != nil {
		t.Fatalf("shutdown lost disk: %v", err)
	}
}

func TestColdBootOrderedShutdownReceivesNoSecondPress(t *testing.T) {
	d, h, name, _ := runningShutdownFixture(t)
	d.services.BootGrace = 40 * time.Millisecond
	d.services.ShutdownTimeout = 400 * time.Millisecond
	presses, exitChecks := 0, 0
	guestShuttingDown := false
	d.services.Dial = func(context.Context, string, int) (Control, error) {
		return shutdownControl{powerdown: func(context.Context) error {
			presses++
			if guestShuttingDown {
				return errors.New("second press during ordered guest shutdown")
			}
			// Only the synthetic guest knows it has begun ordered shutdown.
			// QMP still reports running and exposes no such acknowledgement.
			guestShuttingDown = true
			return nil
		}}, nil
	}
	d.services.Host = shutdownHost{testHost: h, check: func(ctx context.Context, ref pluginsdk.VMRef) (bool, error) {
		if guestShuttingDown {
			exitChecks++
			if exitChecks == 3 {
				h.running[name] = false
			}
		}
		return h.IsVMProcessRunningByRef(ctx, ref)
	}}
	if err := d.Stop(context.Background(), name, false); err != nil {
		t.Fatal(err)
	}
	if presses != 1 || exitChecks != 3 || h.stops != 0 || h.spawns != 1 {
		t.Fatalf("presses=%d exitChecks=%d force=%d spawns=%d", presses, exitChecks, h.stops, h.spawns)
	}
}

func TestColdBootProductionDefault(t *testing.T) {
	var services Services
	services.defaults()
	if services.BootGrace != 90*time.Second || services.ShutdownTimeout != 45*time.Second {
		t.Fatalf("unexpected production timing: grace=%v shutdown=%v", services.BootGrace, services.ShutdownTimeout)
	}
	stopBudget := services.BootGrace + 5*time.Second + services.ShutdownTimeout
	if stopBudget != 140*time.Second || driverCallTimeout("invokeAction", "restart")-stopBudget != 40*time.Second {
		t.Fatalf("stop budget=%v restart allowance=%v", stopBudget, driverCallTimeout("invokeAction", "restart")-stopBudget)
	}
}

func TestColdBootCancelledHostReplyCannotRetireLease(t *testing.T) {
	for _, mode := range []string{"initial-cancel", "grace-cancel", "exit-cancel", "exit-deadline"} {
		t.Run(mode, func(t *testing.T) {
			d, h, name, lease := runningShutdownFixture(t)
			d.services.BootGrace = 150 * time.Millisecond
			d.services.ShutdownTimeout = 30 * time.Millisecond
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			checks, presses := 0, 0
			d.services.Dial = func(context.Context, string, int) (Control, error) {
				return shutdownControl{powerdown: func(context.Context) error { presses++; return nil }}, nil
			}
			d.services.Host = shutdownHost{testHost: h, check: func(check context.Context, ref pluginsdk.VMRef) (bool, error) {
				checks++
				if mode == "initial-cancel" || (mode == "grace-cancel" && checks == 2) || presses > 0 {
					if mode == "exit-deadline" {
						<-check.Done()
					} else {
						cancel()
					}
					// A late successful reply must not authorize lease retirement
					// after the caller's cancellation/deadline has won.
					return false, nil
				}
				return h.IsVMProcessRunningByRef(check, ref)
			}}
			err := d.Stop(ctx, name, false)
			wantErr := error(context.Canceled)
			if mode == "exit-deadline" {
				wantErr = context.DeadlineExceeded
			}
			r, loadErr := d.load(name)
			if !errors.Is(err, wantErr) || loadErr != nil || !reflect.DeepEqual(r.Lease, &lease) || h.stops != 0 || h.spawns != 1 || !h.running[name] {
				t.Fatalf("err=%v lease=%+v load=%v force=%d spawns=%d running=%v", err, r.Lease, loadErr, h.stops, h.spawns, h.running[name])
			}
		})
	}
}

func TestColdBootGraceAuthorityReplyCrossesTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, h, name, _ := runningShutdownFixture(t)
		// File preparation and graphics logging must not consume the grace this
		// test exercises. Fake time makes the last query cross it deterministically.
		r, err := d.load(name)
		if err != nil {
			t.Fatal(err)
		}
		r.Lease.LaunchedAt = time.Now()
		if err := d.save(r); err != nil {
			t.Fatal(err)
		}
		d.services.BootGrace = 120 * time.Millisecond
		d.services.ShutdownTimeout = 40 * time.Millisecond
		checks, presses := 0, 0
		d.services.Host = shutdownHost{testHost: h, check: func(ctx context.Context, ref pluginsdk.VMRef) (bool, error) {
			checks++
			if checks == 2 {
				// The grace timer becomes ready during the last authority query.
				timer := time.NewTimer(80 * time.Millisecond)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-ctx.Done():
					return false, ctx.Err()
				}
			}
			return h.IsVMProcessRunningByRef(ctx, ref)
		}}
		d.services.Dial = func(context.Context, string, int) (Control, error) {
			if checks != 2 {
				return nil, errors.New("redundant authority query after grace boundary")
			}
			return shutdownControl{powerdown: func(context.Context) error {
				presses++
				h.running[name] = false
				return nil
			}}, nil
		}
		if err := d.Stop(context.Background(), name, false); err != nil || presses != 1 || h.stops != 0 || h.spawns != 1 {
			t.Fatalf("stop=%v presses=%d force=%d spawns=%d", err, presses, h.stops, h.spawns)
		}
	})
}
