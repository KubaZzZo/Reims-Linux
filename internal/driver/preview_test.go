package driver

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestInstallMediaLabel(t *testing.T) {
	dir := t.TempDir()
	for _, iso := range []string{"", "notubuntu-24.04-desktop-amd64.iso", "fedora.iso"} {
		if got := guestSystem(dir, iso); got.Distro != "" || got.Version != "" {
			t.Fatal(got)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "install-media.txt"), []byte("ubuntu-24.04.5.1-desktop-amd64.iso"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := guestSystem(dir, ""); got.Distro != "Ubuntu" || got.Version != "24.04" {
		t.Fatal(got)
	}
}
func TestRejectForeignFramePath(t *testing.T) {
	d := Driver{root: filepath.Join(t.TempDir(), "plugins", "data", PluginID, "vms")}
	for _, name := range []string{"console-12.frame", "driver.json"} {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := d.capture(context.Background(), "vm", path); err == nil {
			t.Fatal(path)
		}
	}
}
