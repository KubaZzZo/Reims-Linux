package driver

import (
	"crypto/sha256"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise both directions on the same stopped VM. The 0.1.0 fixture has no
// desktop tools, so install them once and check that rollback leaves them intact.
func verifyUpgrade(t *testing.T, run func(...string) string, root, private, stage string) {
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	var manifest struct{ Version string }
	if err := json.Unmarshal(read(filepath.Join(stage, "plugin.json")), &manifest); err != nil || manifest.Version == "" || manifest.Version == "0.1.0" {
		t.Fatalf("expected a different candidate version, got %q: %v", manifest.Version, err)
	}
	assertActive := func(pkg, version string) {
		t.Helper()
		var state struct {
			Plugins map[string]struct {
				Version string
				Enabled bool
			}
		}
		if err := json.Unmarshal(read(filepath.Join(root, "plugins", "state.json")), &state); err != nil {
			t.Fatal(err)
		}
		if p := state.Plugins[PluginID]; !p.Enabled || p.Version != version {
			t.Fatalf("expected active plugin %s, got %+v", version, p)
		}
		const exe = "bin/reims-linux-driver.exe"
		installed := filepath.Join(root, "plugins", "pkgs", PluginID, version, exe)
		if sha256.Sum256(read(installed)) != sha256.Sum256(read(filepath.Join(pkg, exe))) {
			t.Fatalf("installed driver differs from %s build", version)
		}
	}
	install := func(pkg, version string) {
		t.Helper()
		run("plugin", "install", pkg+".zip")
		run("plugin", "enable", "--approve-high-risk", PluginID)
		assertActive(pkg, version)
		t.Logf("activated %s", version)
	}
	baseline := stage + "-0.1.0"
	install(baseline, "0.1.0")
	run("vm", "create", "--driver", ID, "--cpus", "2", "--memory", "2G", "--disk-size", "16G", "upgrade")
	run("plugin", "run", PluginID, "dev-ports", "name=upgrade", "ports=18080:8080")
	dir := filepath.Join(private, "vms", "upgrade")
	registry := filepath.Join(dir, "driver.json")
	protected := make(map[string][sha256.Size]byte)
	for _, file := range []string{"disk.qcow2", "firmware.fd", "vm.json", ".reims-linux-owner", ".reims-go-driver"} {
		path := filepath.Join(dir, file)
		protected[path] = sha256.Sum256(read(path))
	}
	runtimeConfig := filepath.Join(private, "runtime.json")
	protected[runtimeConfig] = sha256.Sum256(read(runtimeConfig))
	check := func(cpus int, ports string) {
		t.Helper()
		listed := run("vm", "list")
		if !strings.Contains(listed, `"name": "upgrade"`) || !strings.Contains(listed, `"state": "stopped"`) || !strings.Contains(listed, ID) {
			t.Fatalf("stopped VM missing after version switch: %s", listed)
		}
		var r Record
		if err := json.Unmarshal(read(registry), &r); err != nil {
			t.Fatal(err)
		}
		if r.Settings.CPUs != cpus || r.Settings.MemoryMiB != 2048 || r.Settings.PortForwards != ports || r.Lease != nil || r.Detached {
			t.Fatalf("unexpected VM after version switch: %+v", r.Settings)
		}
		for path, want := range protected {
			if sha256.Sum256(read(path)) != want {
				t.Fatalf("version switch changed %s", path)
			}
		}
	}
	protected[registry] = sha256.Sum256(read(registry))
	install(stage, manifest.Version)
	desktop := filepath.Join(private, "desktop")
	if err := os.CopyFS(desktop, os.DirFS(stage+"-desktop")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"reims-manager.exe", "reims-share.exe", "reims-tools.exe", "reims-guest", "reims-share"} {
		protected[filepath.Join(desktop, name)] = sha256.Sum256(read(filepath.Join(stage+"-desktop", name)))
	}
	check(2, "18080:8080")
	// Each version must also accept changes written through the other one's UI/CLI.
	run("plugin", "run", PluginID, "linux-tools", "vm=upgrade", "op=save", "partial=yes", "cpus=3")
	protected[registry] = sha256.Sum256(read(registry))
	install(baseline, "0.1.0")
	check(3, "18080:8080")
	run("plugin", "run", PluginID, "dev-ports", "name=upgrade", "ports=15173:5173")
	protected[registry] = sha256.Sum256(read(registry))
	// Simulate a partial download without modifying the candidate or installed files.
	partial := filepath.Join(root, "partial.zip")
	archive := read(stage + ".zip")
	if err := os.WriteFile(partial, archive[:len(archive)/2], 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Getenv("REIMS_LINUX_HOST_EXE"), "--data-root", root, "plugin", "install", partial)
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "not a valid zip file") {
		t.Fatalf("expected rejection of partial archive, got %v: %s", err, out)
	}
	assertActive(baseline, "0.1.0")
	check(3, "15173:5173")
	t.Log("partial archive rejected, previous installation and VM preserved")
	install(stage, manifest.Version)
	check(3, "15173:5173")
	panel := run("plugin", "run", PluginID, "linux-tools", "vm=upgrade", "op=read")
	if !strings.Contains(panel, `"cpus": 3`) || !strings.Contains(panel, `"port_forwards": "15173:5173"`) {
		t.Fatalf("settings missing from upgraded panel: %s", panel)
	}
}
