package driver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestScreenshotCapabilityMatchesManifest(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Contributes struct {
			GuestDrivers []struct {
				ID, ConsoleEndpoint string
				Capabilities        []string
			}
		}
	}
	if err := json.Unmarshal(b, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, gd := range manifest.Contributes.GuestDrivers {
		if gd.ID == ID {
			if gd.ConsoleEndpoint != "driver" || !slices.Equal(gd.Capabilities, Capabilities) ||
				!slices.Contains(Capabilities, "console_screenshot") || slices.Contains(Capabilities, "console") {
				t.Fatalf("invalid preview declaration: %+v, driver %v", gd, Capabilities)
			}
			return
		}
	}
	t.Fatal("missing Linux driver")
}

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

func runningPreview(t *testing.T) (*Driver, string, string, os.FileInfo) {
	t.Helper()
	d, host, req := fixture(t)
	if _, err := d.Create(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(t.Context(), req.Name); err != nil {
		t.Fatal(err)
	}
	d.services.ProcessIdentity = func(int) (string, bool, error) {
		host.mu.Lock()
		defer host.mu.Unlock()
		return "synthetic-creation-identity", host.running[req.Name], nil
	}
	path := filepath.Join(t.TempDir(), "console-123.frame")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return d, req.Name, path, st
}

func TestBlockedPreviewAllowsStopAndRejectsStaleFrame(t *testing.T) {
	d, name, path, st := runningPreview(t)
	entered, release := make(chan struct{}), make(chan struct{})
	d.services.WindowFrame = func(DisplayTarget) ([]byte, error) {
		close(entered)
		<-release
		return []byte("stale"), nil
	}
	done := make(chan error, 1)
	go func() { done <- d.captureReserved(t.Context(), name, path, st) }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("capture did not enter SDL: %v", err)
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("capture did not start")
	}
	if !d.mu.TryLock() {
		close(release)
		t.Fatal("window capture held the lifecycle lock")
	}
	d.mu.Unlock()
	err := d.Stop(t.Context(), name, true)
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "VM changed") {
		t.Fatalf("late frame accepted or wrong failure: %v", err)
	}
	if b, err := os.ReadFile(path); err != nil || len(b) != 0 {
		t.Fatal("stale frame published", err)
	}
}

type previewControl struct{ readinessControl }

func (previewControl) ScreenDump(_ context.Context, path string) error {
	return os.WriteFile(path, []byte("QMP"), 0600)
}

func TestCancelledPreviewBoundsWorkersAndFallsBack(t *testing.T) {
	d, name, path, st := runningPreview(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	d.services.WindowFrame = func(DisplayTarget) ([]byte, error) {
		cancel()
		<-release
		return []byte("late"), nil
	}
	d.services.Dial = func(context.Context, string, int) (Control, error) { return previewControl{}, nil }
	if err := d.captureReserved(ctx, name, path, st); !errors.Is(err, context.Canceled) {
		t.Fatalf("capture cancellation: %v", err)
	}
	if err := d.captureReserved(t.Context(), name, path, st); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "QMP" {
		t.Fatalf("fallback frame = %q, %v", b, err)
	}
}
