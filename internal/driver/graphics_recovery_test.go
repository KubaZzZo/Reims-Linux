package driver

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Nwflower/reims-go/pkg/pluginsdk"
	"reims-linux/internal/graphics"
	"reims-linux/internal/poc"
)

type missingGLRunner struct{}

func (missingGLRunner) Run(ctx context.Context, c poc.Command, out io.Writer) error {
	switch strings.Join(c.Args, " ") {
	case "-device help":
		_, err := fmt.Fprintln(out, "virtio-vga")
		return err
	case "-device virtio-vga-gl,help":
		return errors.New("unknown device")
	}
	return (graphicsRunner{version: "11.0.0"}).Run(ctx, c, out)
}

func TestHostAndDeclarationSelectionBeforeSpawn(t *testing.T) {
	for _, tc := range []struct {
		name, gpu, want string
		detect          graphics.Detector
		noGL            bool
		fail            bool
	}{
		{name: "detector-failure", gpu: "auto", want: "2d", detect: func(context.Context) graphics.Host { return graphics.Host{Error: "inventory unavailable"} }},
		{name: "no-physical-gpu", gpu: "auto", want: "2d", detect: func(context.Context) graphics.Host { return graphics.Host{Source: "injected empty"} }},
		{name: "no-gl-declaration", gpu: "auto", want: "2d", noGL: true},
		{name: "explicit-gl-no-declaration", gpu: "virgl", noGL: true, fail: true},
		{name: "explicit-venus-unknown-host", gpu: "venus", want: "venus", detect: func(context.Context) graphics.Host { return graphics.Host{Error: "unknown GPU"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, h, req := graphicsFixture(t, nil)
			if tc.detect != nil {
				d.services.DetectGraphics = tc.detect
			}
			if tc.noGL {
				d.services.Runner = missingGLRunner{}
			}
			req.Options["gpu"] = tc.gpu
			_, err := d.Create(context.Background(), req)
			if tc.fail {
				if err == nil || h.spawns != 0 {
					t.Fatalf("explicit unsupported mode launched: %v %d", err, h.spawns)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := d.Start(context.Background(), req.Name); err != nil {
				t.Fatal(err)
			}
			r, err := d.load(req.Name)
			if err != nil || r.Graphics.Selected != tc.want || r.Settings.GPU != tc.gpu || r.Graphics.GuestValidation != "not_checked_in_this_guest" {
				t.Fatalf("selection %+v %v", r, err)
			}
			display := "sdl,gl=off"
			if tc.want != "2d" {
				display = "sdl,gl=on"
			}
			assertGraphicsSpawn(t, h, tc.want, display, "on")
		})
	}
}

func TestNextStartRecoveryRequiresSpecificFailureExitAndPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, gpu, policy, failure   string
		exit, identityAlive, pending bool
	}{
		{"authorized", "auto", "auto_2d", "virgl renderer initialization failed", true, false, true},
		{"device-loss", "auto", "auto_2d", "VK_ERROR_DEVICE_LOST", true, false, true},
		{"default-manual", "auto", "manual", "virgl renderer initialization failed", true, false, false},
		{"explicit-virgl", "virgl", "auto_2d", "virgl renderer initialization failed", true, false, false},
		{"explicit-venus", "venus", "auto_2d", "VK_ERROR_DEVICE_LOST", true, false, false},
		{"running-job", "auto", "auto_2d", "virgl renderer initialization failed", false, false, false},
		{"live-orphan", "auto", "auto_2d", "virgl renderer initialization failed", true, true, false},
		{"whpx", "auto", "auto_2d", "WHPX failed to emulate MMIO access", true, false, false},
		{"media", "auto", "auto_2d", "could not open ISO", true, false, false},
		{"network", "auto", "auto_2d", "host forwarding port conflict", true, false, false},
		{"black-frame", "auto", "auto_2d", "black screenshot", true, false, false},
		{"qmp-timeout", "auto", "auto_2d", "QMP greeting deadline exceeded", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, h, req := graphicsFixture(t, nil)
			req.Options["gpu"], req.Options["graphics_recovery"] = tc.gpu, tc.policy
			ctx := context.Background()
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			d.services.ProcessIdentity = func(int) (string, bool, error) { return "synthetic-creation-identity", tc.identityAlive, nil }
			d.services.Dial = func(context.Context, string, int) (Control, error) {
				if tc.exit {
					h.running[req.Name] = false
				}
				return nil, errors.New(tc.failure)
			}
			if err := d.Start(ctx, req.Name); err == nil {
				t.Fatal("failure hidden")
			}
			r, err := d.load(req.Name)
			if err != nil || r.Graphics.Pending2D != tc.pending || r.Settings.GPU != tc.gpu || h.spawns != 1 || h.stops != 0 {
				t.Fatalf("recovery state %+v err=%v spawns=%d stops=%d", r, err, h.spawns, h.stops)
			}
			if tc.pending {
				if r.Lease != nil {
					t.Fatal("confirmed exit kept lease")
				}
				d.services.Dial = func(context.Context, string, int) (Control, error) { return readinessControl{status: "running"}, nil }
				if err := d.Start(ctx, req.Name); err != nil {
					t.Fatal(err)
				}
				assertGraphicsSpawn(t, h, "2d", "sdl,gl=off", "on")
				if h.spawns != 2 {
					t.Fatal("next start did not launch once")
				}
				// Recovery is deliberately sticky across clean cycles. A healthy
				// 2D boot does not validate the previously failed accelerated path.
				if err := d.Stop(ctx, req.Name, true); err != nil {
					t.Fatal(err)
				}
				if err := d.Start(ctx, req.Name); err != nil {
					t.Fatal(err)
				}
				assertGraphicsSpawn(t, h, "2d", "sdl,gl=off", "on")
				if err := d.Stop(ctx, req.Name, true); err != nil {
					t.Fatal(err)
				}
				if err := d.Set(ctx, SetRequest{Name: req.Name, Changes: map[string]any{"gpu": "virgl"}}); err != nil {
					t.Fatal(err)
				}
				if err := d.Start(ctx, req.Name); err != nil {
					t.Fatal(err)
				}
				assertGraphicsSpawn(t, h, "virgl", "sdl,gl=on", "on")
				reset, err := d.load(req.Name)
				if err != nil || reset.Graphics.Pending2D {
					t.Fatalf("explicit mode did not clear recovery: %+v %v", reset, err)
				}
			}
		})
	}
}

func TestGraphicsReadinessRetryUpdatesExecutionHealthWithoutRenderingClaim(t *testing.T) {
	d, h, req := graphicsFixture(t, nil)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	d.services.Dial = func(context.Context, string, int) (Control, error) { return nil, errors.New("QMP startup unavailable") }
	if err := d.Start(ctx, req.Name); err == nil {
		t.Fatal("startup failure hidden")
	}
	d.services.Dial = func(context.Context, string, int) (Control, error) { return readinessControl{status: "running"}, nil }
	for _, symptom := range []string{"", "black-screen"} {
		if symptom != "" {
			if _, err := d.GraphicsDiagnose(ctx, req.Name, symptom); err != nil {
				t.Fatal(err)
			}
		}
		if err := d.Start(ctx, req.Name); err != nil {
			t.Fatal(err)
		}
		r, err := d.load(req.Name)
		if err != nil || r.Graphics.Health != "qmp-running-rendering-unverified" || r.Graphics.FailureReason == "" || r.Graphics.GuestValidation != "not_checked_in_this_guest" || h.spawns != 1 || h.stops != 0 {
			t.Fatalf("retry health/evidence incorrect: %+v %v", r, err)
		}
	}
}

func TestGraphicsSpawnAmbiguityNeverDowngradesOrDuplicates(t *testing.T) {
	for _, failure := range []error{io.ErrUnexpectedEOF, context.DeadlineExceeded, &pluginsdk.Error{Code: -32000, Message: "failed to initialize virgl"}} {
		t.Run(failure.Error(), func(t *testing.T) {
			d, h, req := graphicsFixture(t, nil)
			req.Options["graphics_recovery"] = "auto_2d"
			ctx := context.Background()
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			h.spawnErr = failure
			if err := d.Start(ctx, req.Name); err == nil {
				t.Fatal("ambiguous spawn hidden")
			}
			r, err := d.load(req.Name)
			if err != nil || r.Lease == nil || r.Lease.PID != 0 || r.Graphics.Pending2D || r.Graphics.Health != "spawn-outcome-unknown" {
				t.Fatalf("ambiguous state %+v %v", r, err)
			}
			if err := d.Start(ctx, req.Name); err == nil || h.spawns != 1 || h.stops != 0 {
				t.Fatalf("ambiguous respawn/stop: %v %d %d", err, h.spawns, h.stops)
			}
			if err := d.GraphicsDowngrade(ctx, req.Name); err == nil {
				t.Fatal("downgraded unknown lease")
			}
		})
	}
}

func TestGraphicsDiagnosisAndManualRecoveryPreserveData(t *testing.T) {
	d, h, req := graphicsFixture(t, nil)
	req.Options["gpu"] = "venus"
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	files := []string{"disk.qcow2", "vars.fd", "vm.json", ".reims-linux-owner", ".reims-go-driver"}
	hashes := map[string][32]byte{}
	for _, name := range files {
		b, err := os.ReadFile(filepath.Join(d.root, req.Name, name))
		if err != nil {
			t.Fatal(err)
		}
		hashes[name] = sha256.Sum256(b)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	// Make Show's identity check succeed so query-status=running is present.
	d.services.ProcessIdentity = func(int) (string, bool, error) { return "synthetic-creation-identity", true, nil }
	v, err := d.GraphicsDiagnose(ctx, req.Name, "black-screen")
	if err != nil || v.State != "running" || v.DriverData["qmp_status"] != "running" {
		t.Fatalf("diagnose %+v %v", v, err)
	}
	r, err := d.load(req.Name)
	if err != nil || r.Graphics.Health != "operator-reported-black-screen" || r.Graphics.GuestValidation != "not_checked_in_this_guest" || r.Graphics.Pending2D || h.spawns != 1 || h.stops != 0 {
		t.Fatalf("diagnosis altered lifecycle/rendering evidence %+v %v", r, err)
	}
	if err := d.GraphicsDowngrade(ctx, req.Name); err == nil {
		t.Fatal("running VM downgraded")
	}
	if err := d.Set(ctx, SetRequest{Name: req.Name, Changes: map[string]any{"gpu": "2d"}}); err == nil {
		t.Fatal("running VM setting changed")
	}
	d.services.ProcessIdentity = func(int) (string, bool, error) { return "synthetic-creation-identity", false, nil }
	if err := d.Stop(ctx, req.Name, false); err != nil {
		t.Fatal(err)
	}
	if err := d.GraphicsDowngrade(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	r, err = d.load(req.Name)
	if err != nil || r.Settings.GPU != "2d" || r.Graphics.Health != "recovery-configured" || r.Graphics.FailureReason == "" || r.Lease != nil || h.spawns != 1 {
		t.Fatalf("manual recovery %+v %v", r, err)
	}
	for _, name := range files {
		b, err := os.ReadFile(filepath.Join(d.root, req.Name, name))
		if err != nil || sha256.Sum256(b) != hashes[name] {
			t.Fatalf("data changed %s %v", name, err)
		}
	}
}

func TestGraphicsActionAndCommandContracts(t *testing.T) {
	d, _, req := graphicsFixture(t, nil)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	a := &Adapter{driver: d}
	call := func(method string, v any) (any, error) {
		b, _ := json.Marshal(v)
		if method == "command" {
			return a.graphicsCommand(ctx, b)
		}
		return a.handle(ctx, method, b)
	}
	if _, err := call("invokeAction", map[string]any{"ref": ref(req.Name), "action": "graphics-diagnose", "params": map[string]any{"symptom": "device-loss"}}); err != nil {
		t.Fatal(err)
	}
	r, _ := d.load(req.Name)
	if r.Graphics.Health != "operator-reported-device-loss" {
		t.Fatal("host params not handled")
	}
	if _, err := call("command", map[string]any{"command": "graphics-downgrade", "args": map[string]string{"name": req.Name}}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []any{
		map[string]any{"ref": ref(req.Name), "vm_name": "other", "action": "graphics-downgrade"},
		map[string]any{"name": req.Name, "action": "graphics-diagnose", "symptom": "hang"},
		map[string]any{"ref": pluginsdk.VMRef{DriverID: "foreign", Name: req.Name}, "action": "graphics-diagnose"},
	} {
		if _, err := call("invokeAction", bad); err == nil {
			t.Fatalf("invalid action accepted: %+v", bad)
		}
	}
	if _, err := call("command", map[string]any{"command": "graphics-downgrade", "args": map[string]string{"name": req.Name, "force": "true"}}); err == nil {
		t.Fatal("unknown command argument accepted")
	}
}

func TestGraphicsLogSignalIsBoundedUnattributedEvidenceOnly(t *testing.T) {
	d, h, req := graphicsFixture(t, nil)
	req.Options["graphics_recovery"] = "auto_2d"
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(d.root, req.Name, "qemu.log")
	if err := os.WriteFile(path, []byte(strings.Repeat("old log\n", 12000)+"VK_ERROR_DEVICE_LOST\n"), 0600); err != nil {
		t.Fatal(err)
	}
	v, err := d.GraphicsDiagnose(ctx, req.Name, "")
	if err != nil {
		t.Fatal(err)
	}
	log := v.DriverData["graphics_log"].(map[string]any)
	if log["signal_class"] != "device-loss" || len(log["tail"].(string)) != 64<<10 || !strings.Contains(log["scope"].(string), "unattributed") {
		t.Fatalf("log diagnostic incorrect %+v", log)
	}
	r, err := d.load(req.Name)
	if err != nil || r.Graphics.Pending2D || !h.running[req.Name] || h.spawns != 1 || h.stops != 0 {
		t.Fatalf("untrusted log affected lifecycle %+v %v", r, err)
	}
}

func TestPersistedFailureReasonBoundedAndDefiniteRejectionLabeled(t *testing.T) {
	d, h, req := graphicsFixture(t, nil)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	h.spawnErr = &pluginsdk.Error{Code: pluginsdk.InvalidParams, Message: strings.Repeat("x", 2<<20)}
	if err := d.Start(ctx, req.Name); err == nil {
		t.Fatal("rejection hidden")
	}
	r, err := d.load(req.Name)
	if err != nil || r.Lease != nil || r.Graphics.Health != "spawn-rejected" || len(r.Graphics.FailureReason) > 4200 {
		t.Fatalf("rejection corrupted state %+v %v", r.Graphics, err)
	}
}

func TestSpawnedIdentityFailurePersistsUnknownHealthWithoutRecovery(t *testing.T) {
	d, h, req := graphicsFixture(t, nil)
	req.Options["graphics_recovery"] = "auto_2d"
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	d.services.ProcessIdentity = func(int) (string, bool, error) { return "", false, errors.New("identity access denied") }
	if err := d.Start(ctx, req.Name); err == nil {
		t.Fatal("identity error hidden")
	}
	r, err := d.load(req.Name)
	if err != nil || r.Lease == nil || r.Lease.PID <= 0 || r.Graphics.Pending2D || r.Graphics.Health != "startup-unconfirmed" || !strings.Contains(r.Graphics.FailureReason, "identity access denied") || h.spawns != 1 || h.stops != 0 {
		t.Fatalf("identity failure metadata/lifecycle %+v %v", r, err)
	}
}
