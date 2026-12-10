package driver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reims-linux/internal/testutil"
)

func TestProcessLogEvidenceBoundedAndScoped(t *testing.T) {
	root := testutil.TempDir(t)
	d := &Driver{root: filepath.Join(root, "plugins", "data", PluginID, "vms")}
	dir := filepath.Join(root, "plugins", "logs", "vm-test", "launch-test")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("old\n", 20000) + "WHPX: Unexpected VP exit code 4\n"
	if err := os.WriteFile(filepath.Join(dir, "stderr.log"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "exit.json"), []byte(`{"code":1,"pid":123}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "launch.json"), []byte(`{"plugin_id":"community.reims-linux","driver_id":"community.driver.reims-linux","vm":"test","pid":123}`), 0600); err != nil {
		t.Fatal(err)
	}
	r := Record{Name: "test", Graphics: &GraphicsState{ProcessLogs: &ProcessLogs{Dir: dir, PID: 123}}}
	info := d.processLogEvidence(r)
	stderr := info["stderr.log"].(map[string]any)
	if info["available"] != true || stderr["signal_class"] != "virtualization-failure" || len(stderr["tail"].(string)) != 64<<10 {
		t.Fatalf("invalid process evidence: %+v", info)
	}
	copy := cloneGraphics(r.Graphics)
	copy.ProcessLogs.Dir = "changed"
	if r.Graphics.ProcessLogs.Dir != dir {
		t.Fatal("graphics clone aliases process logs")
	}
	r.Graphics.ProcessLogs.PID = 124
	if d.processLogEvidence(r)["available"] != false {
		t.Fatal("unrelated launch metadata accepted")
	}
	r.Graphics.ProcessLogs.Dir = root
	if d.processLogEvidence(r)["available"] != false {
		t.Fatal("outside log root accepted")
	}
	if d.processLogEvidence(Record{})["available"] != false {
		t.Fatal("old host invented logs")
	}
}

func TestProcessLogClassificationNeverExpandsRecovery(t *testing.T) {
	for text, want := range map[string]string{
		"WHPX: Unexpected VP exit code 4":                  "virtualization-failure",
		"VK_ERROR_DEVICE_LOST":                             "device-loss",
		"failed to create Vulkan instance":                 "gpu-initialization",
		"VK_TIMEOUT":                                       "vulkan-timeout",
		"presentation timed out":                           "presentation-timeout",
		"render server died":                               "renderer-crash",
		"Kernel panic - not syncing":                       "guest-boot-failure",
		"query-status running, SDL visible, futex waiting": "unknown",
	} {
		if got := processFailure(text); got != want {
			t.Errorf("%q = %q want %q", text, got, want)
		}
		if want != "device-loss" && want != "gpu-initialization" && graphicsFailure(text) != "unknown" {
			t.Errorf("diagnostic broadened recovery: %s", text)
		}
	}
}

func TestProcessLogsCannotAuthorizeAutomaticRecovery(t *testing.T) {
	d, h, req := graphicsFixture(t, nil)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	before, err := d.load(req.Name)
	if err != nil {
		t.Fatal(err)
	}
	v, err := d.GraphicsDiagnose(ctx, req.Name, "")
	if err != nil || v.DriverData["process_logs"].(map[string]any)["available"] != false {
		t.Fatalf("old host diagnostic: %+v %v", v, err)
	}
	after, err := d.load(req.Name)
	if err != nil || after.Lease.PID != before.Lease.PID || h.spawns != 1 || h.stops != 0 || after.Graphics.Pending2D {
		t.Fatalf("logs changed lifecycle: %+v %v", after, err)
	}
}
