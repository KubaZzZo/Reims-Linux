package driver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"reims-linux/internal/testutil"
)

// TestHostRegistrationAndCreate uses a real, isolated Reims-Go CLI process for
// manifest validation, handshake, VM registration, list/settings and deletion.
// It starts only this repository's synthetic QMP fixture through the broker,
// never a desktop app, QEMU, or an installer.
func TestHostRegistrationAndCreate(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("real host smoke requires Windows")
	}
	exerciseHost(t, "", false)
}

func TestPackagedHost(t *testing.T) {
	exerciseHost(t, packagedStage(t), false)
}

func TestPackagedUpgrade(t *testing.T) {
	exerciseHost(t, packagedStage(t), true)
}

func packagedStage(t *testing.T) string {
	t.Helper()
	stage := os.Getenv("REIMS_LINUX_TEST_PACKAGE")
	if stage == "" {
		t.Skip("run scripts/stage1.ps1 verify-package with a trusted Reims-Go host")
	}
	if runtime.GOOS != "windows" || !filepath.IsAbs(stage) || !filepath.IsAbs(os.Getenv("REIMS_LINUX_HOST_EXE")) {
		t.Fatal("packaged acceptance requires Windows and absolute package and host paths")
	}
	return stage
}

// On a stopped fixture detect must pass the installed driver's digest checks
// before refusing to connect. No guest credentials or live session are used.
func checkInstalledTools(t *testing.T, host, hostRoot, desktop string) {
	t.Helper()
	expect := func(want string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), host, "--data-root", hostRoot, "plugin", "run", PluginID, "linux-tools", "vm=smoke", "op=detect")
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), want) {
			t.Fatalf("expected %q from installed driver, got %v: %s", want, err, out)
		}
	}
	expect("VM is not running")
	tool := filepath.Join(desktop, "reims-guest")
	original, err := os.ReadFile(tool)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tool, []byte("different build"), 0600); err != nil {
		t.Fatal(err)
	}
	expect("desktop tool version mismatch: reims-guest")
	if err := os.WriteFile(tool, original, 0600); err != nil {
		t.Fatal(err)
	}
	expect("VM is not running")
}

func exerciseHost(t *testing.T, packaged string, upgrade bool) {
	t.Helper()
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	host := os.Getenv("REIMS_LINUX_HOST_EXE")
	if host == "" {
		host = filepath.Join(repo, ".debug", "runs", "stage1-host", "reims-go-v0.2.15-windows-amd64.exe")
	}
	if _, err := os.Stat(host); err != nil {
		if packaged != "" || os.Getenv("REIMS_LINUX_HOST_EXE") != "" {
			t.Fatal(err)
		}
		t.Skip("real Reims-Go host unavailable; set REIMS_LINUX_HOST_EXE to run host acceptance of registration/create")
	}
	root := testutil.TempDir(t)
	goexe := filepath.Join(runtime.GOROOT(), "bin", "go.exe")
	run := func(exe string, args ...string) string {
		t.Helper()
		cmd := exec.Command(exe, args...)
		cmd.Dir = repo
		b, err := cmd.CombinedOutput()
		if err != nil {
			_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, e error) error {
				if e == nil && !entry.IsDir() && (strings.HasSuffix(path, ".log") || entry.Name() == "driver.json") {
					content, readErr := os.ReadFile(path)
					if readErr == nil && len(content) < 128<<10 {
						t.Logf("diagnostic %s:\n%s", path, content)
					}
				}
				return nil
			})
			t.Fatalf("%s %v: %v\n%s", filepath.Base(exe), args, err, b)
		}
		return string(b)
	}
	tool := filepath.Join(root, "synthetic-runtime.exe")
	run(goexe, "build", "-o", tool, "./internal/driver/testdata/runtime")
	toolBytes, err := os.ReadFile(tool)
	if err != nil {
		t.Fatal(err)
	}
	toolSum := sha256.Sum256(toolBytes)
	fw := filepath.Join(root, "firmware.fd")
	fwBytes := make([]byte, 4096)
	if err := os.WriteFile(fw, fwBytes, 0600); err != nil {
		t.Fatal(err)
	}
	fwSum := sha256.Sum256(fwBytes)
	hostRoot := filepath.Join(root, "host")
	private := filepath.Join(hostRoot, "plugins", "data", PluginID)
	if err := os.MkdirAll(private, 0700); err != nil {
		t.Fatal(err)
	}
	config := map[string]any{"profile": "qemu-virgl-whpx-v0.0.5", "qemu": tool, "qemuImg": tool, "version": "10.0.50", "qemuSHA256": hex.EncodeToString(toolSum[:]), "qemuImgSHA256": hex.EncodeToString(toolSum[:]), "cpu": "qemu64", "irqchip": "off", "firmware": map[string]any{"layout": "combined", "code": fw, "codeSHA256": hex.EncodeToString(fwSum[:])}}
	b, _ := json.Marshal(config)
	if err := os.WriteFile(filepath.Join(private, "runtime.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	hostRun := func(args ...string) string {
		t.Helper()
		return run(host, append([]string{"--data-root", hostRoot}, args...)...)
	}
	if upgrade {
		verifyUpgrade(t, hostRun, hostRoot, private, packaged)
		return
	}
	if packaged == "" {
		stage := filepath.Join(root, "plugin")
		bin := filepath.Join(stage, "bin")
		if err := os.MkdirAll(bin, 0700); err != nil {
			t.Fatal(err)
		}
		run(goexe, "build", "-o", filepath.Join(bin, "reims-linux-driver.exe"), "./cmd/driver")
		if err := os.Mkdir(filepath.Join(stage, "ui"), 0700); err != nil {
			t.Fatal(err)
		}
		for _, asset := range []string{"plugin.json", "ui/tools.html"} {
			data, err := os.ReadFile(filepath.Join(repo, asset))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stage, asset), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		pack := hostRun("plugin", "pack", "--json", "--out", filepath.Join(root, "plugin.zip"), stage)
		if !strings.Contains(pack, `"passed": true`) {
			t.Fatalf("host pack gate did not pass: %s", pack)
		}
		hostRun("plugin", "link", stage)
	} else {
		hostRun("plugin", "install", packaged+".zip")
		if err := os.CopyFS(filepath.Join(private, "desktop"), os.DirFS(packaged+"-desktop")); err != nil {
			t.Fatal(err)
		}
	}
	hostRun("plugin", "enable", "--approve-high-risk", PluginID)
	hostRun("vm", "create", "--driver", ID, "--cpus", "2", "--memory", "2G", "--disk-size", "16G", "smoke")
	if packaged != "" {
		checkInstalledTools(t, host, hostRoot, filepath.Join(private, "desktop"))
	}
	listed := hostRun("vm", "list")
	if !strings.Contains(listed, ID) || !strings.Contains(listed, `"name": "smoke"`) {
		t.Fatalf("host did not list plugin VM: %s", listed)
	}
	hostRun("vm", "set", "--driver", ID, "--cpus", "3", "--memory", "3G", "smoke")
	panel := hostRun("plugin", "run", PluginID, "linux-tools", "vm=smoke", "op=read")
	if !strings.Contains(panel, `"cpus": 3`) || strings.Contains(panel, "runtime_config") {
		t.Fatalf("unexpected inline settings: %s", panel)
	}
	listed = hostRun("vm", "list")
	if !strings.Contains(listed, `"cpus": 3`) {
		t.Fatalf("host settings not reflected: %s", listed)
	}
	hostRun("vm", "set", "--driver", ID, "--gpu", "2d", "smoke")
	listed = hostRun("vm", "list")
	if !strings.Contains(listed, `"gpu": "2d"`) {
		t.Fatalf("host explicit 2D setting not retained: %s", listed)
	}
	hostRun("vm", "set", "--driver", ID, "--gpu", "auto", "smoke")
	listed = hostRun("vm", "list")
	if !strings.Contains(listed, `"gpu": "auto"`) {
		t.Fatalf("host GPU auto setting not retained: %s", listed)
	}
	// Exercise the manifest-to-registry-to-command/invoke path with actual
	// host CLI processes. These stopped commands must never modify VM data.
	beforeGraphics := make(map[string][32]byte)
	for _, name := range []string{"disk.qcow2", "firmware.fd", "vm.json", ".reims-linux-owner", ".reims-go-driver"} {
		b, err := os.ReadFile(filepath.Join(private, "vms", "smoke", name))
		if err != nil {
			t.Fatal(err)
		}
		beforeGraphics[name] = sha256.Sum256(b)
	}
	diagnosed := hostRun("plugin", "run", PluginID, "graphics-diagnose", "name=smoke", "symptom=black-screen")
	if !strings.Contains(diagnosed, "operator-reported-black-screen") || !strings.Contains(diagnosed, "rendering") || !strings.Contains(diagnosed, "graphics_log") {
		t.Fatalf("real host graphics diagnostic contract missing: %s", diagnosed)
	}
	hostRun("plugin", "run", PluginID, "graphics-downgrade", "name=smoke")
	listed = hostRun("vm", "list")
	if !strings.Contains(listed, `"gpu": "2d"`) || !strings.Contains(listed, "recovery-configured") {
		t.Fatalf("real host downgrade not persisted: %s", listed)
	}
	for name, want := range beforeGraphics {
		b, err := os.ReadFile(filepath.Join(private, "vms", "smoke", name))
		if err != nil || sha256.Sum256(b) != want {
			t.Fatalf("real host graphics recovery changed %s: %v", name, err)
		}
	}
	badCommand := exec.Command(host, "--data-root", hostRoot, "plugin", "run", PluginID, "graphics-downgrade", "name=smoke", "force=true")
	badCommand.Dir = repo
	if out, err := badCommand.CombinedOutput(); err == nil || !strings.Contains(string(out), "unknown graphics command argument") {
		t.Fatalf("host command accepted unknown unsafe option: %v %s", err, out)
	}
	// The pinned CLI has no generic ISO attach flag and its desktop consumes
	// only create_schema. Seed a stopped fixture through the production Set
	// path, then verify the actual supported host action for cold-boot eject.
	isoBytes := make([]byte, 40960)
	copy(isoBytes[32769:], "CD001")
	iso := filepath.Join(root, "synthetic.iso")
	if err := os.WriteFile(iso, isoBytes, 0600); err != nil {
		t.Fatal(err)
	}
	isoSum := sha256.Sum256(isoBytes)
	setupHost := &testHost{running: map[string]bool{}}
	setup, err := Open(private, Services{Host: setupHost, Authority: "fixture-settings", Runner: syntheticRunner{}, Dial: func(context.Context, string, int) (Control, error) { return readinessControl{status: "running"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	err = setup.Set(context.Background(), SetRequest{Name: "smoke", Changes: map[string]any{"iso": iso, "iso_sha256": hex.EncodeToString(isoSum[:])}})
	closeErr := setup.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("attach stopped synthetic fixture: %v %v", err, closeErr)
	}
	listed = hostRun("vm", "list")
	if !strings.Contains(listed, `"phase": "installer"`) {
		t.Fatalf("attached ISO not reported: %s", listed)
	}
	hostRun("vm", "eject", "--driver", ID, "smoke")
	listed = hostRun("vm", "list")
	if !strings.Contains(listed, `"phase": "normal"`) || strings.Contains(listed, `"phase": "installer"`) {
		t.Fatalf("host eject did not restore disk-boot phase: %s", listed)
	}
	bytes, err := os.ReadFile(filepath.Join(private, "vms", "smoke", "driver.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ejected Record
	if err := json.Unmarshal(bytes, &ejected); err != nil || ejected.Settings.ISO != "" || ejected.Settings.ISOSHA256 != "" {
		t.Fatalf("host eject did not clear ISO and hash: %+v %v", ejected.Settings, err)
	}
	hostRun("vm", "delete", "--driver", ID, "smoke")
	if _, err := os.Stat(filepath.Join(private, "vms", "smoke")); !os.IsNotExist(err) {
		t.Fatalf("owned VM files remained after host delete: %v", err)
	}
	hostRun("vm", "create", "--driver", ID, "--memory", "2G", "--disk-size", "16G", "retained")
	hostRun("vm", "delete", "--driver", ID, "--keep-files", "retained")
	if _, err := os.Stat(filepath.Join(private, "vms", "retained", "disk.qcow2")); err != nil {
		t.Fatal("host keep-files lost disk", err)
	}
	if listed := hostRun("vm", "list"); strings.Contains(listed, `"name": "retained"`) {
		t.Fatalf("detached VM still listed: %s", listed)
	}
	// The real broker owns a synthetic child even after the short-lived CLI
	// exits. A later CLI has a fresh broker and must refuse orphan adoption.
	recordPath := filepath.Join(private, "vms", "orphan", "driver.json")
	t.Cleanup(func() {
		b, err := os.ReadFile(recordPath)
		if err != nil {
			return
		}
		var saved Record
		if json.Unmarshal(b, &saved) != nil || saved.Lease == nil || saved.Lease.PID <= 0 {
			return
		}
		p, err := os.FindProcess(saved.Lease.PID)
		if err == nil {
			_ = p.Kill()
			_, _ = p.Wait()
		}
	})
	hostRun("vm", "create", "--driver", ID, "--memory", "2G", "--disk-size", "16G", "orphan")
	// This fixture deliberately has no SDL display. Configure its supported
	// headless mode through the normal stopped-VM settings path before launch.
	setup, err = Open(private, Services{Host: setupHost, Authority: "fixture-settings", Runner: syntheticRunner{}, Dial: func(context.Context, string, int) (Control, error) { return readinessControl{status: "running"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	err = setup.Set(context.Background(), SetRequest{Name: "orphan", Changes: map[string]any{"display": "none"}})
	closeErr = setup.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("configure headless synthetic runtime: %v %v", err, closeErr)
	}
	hostRun("vm", "start", "--driver", ID, "orphan")
	bytes, err = os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	var record Record
	if err := json.Unmarshal(bytes, &record); err != nil || record.Lease == nil || record.Lease.PID <= 0 {
		t.Fatalf("missing broker process identity: %v", err)
	}
	listed = hostRun("vm", "list")
	if !strings.Contains(listed, `"name": "orphan"`) || !strings.Contains(listed, `"state": "broken"`) || !strings.Contains(listed, "host authority changed") {
		t.Fatalf("new host silently adopted orphan: %s", listed)
	}
	cmd := exec.Command(host, "--data-root", hostRoot, "vm", "delete", "--driver", ID, "orphan")
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(strings.ToLower(string(out)), "host authority changed") {
		t.Fatalf("new host deleted orphan: %v %s", err, out)
	}
	t.Log("Real host manifest/handshake/create/list/set/graphics-diagnose/downgrade/data-preservation/eject/phase-normal/delete/keep-files and broker spawn/local QMP/orphan refusal passed using synthetic fixture; no guest or graphical acceptance was attempted")
}
