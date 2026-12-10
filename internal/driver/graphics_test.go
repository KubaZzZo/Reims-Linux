package driver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reims-linux/internal/graphics"
	"reims-linux/internal/poc"
)

type graphicsRunner struct{ version string }

func (r graphicsRunner) Run(ctx context.Context, c poc.Command, out io.Writer) error {
	if len(c.Args) == 1 && c.Args[0] == "--version" {
		_, err := fmt.Fprintln(out, "QEMU emulator version "+r.version)
		return err
	}
	return (syntheticRunner{}).Run(ctx, c, out)
}
func graphicsFixture(t *testing.T, change func(*poc.Config)) (*Driver, *testHost, CreateRequest) {
	t.Helper()
	d, h, req := fixture(t)
	path := req.Options["runtime_config"].(string)
	c, err := poc.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	// The existing synthetic firmware file can also be the split template:
	// Prepare publishes independent writable per-VM variables as usual.
	c.Profile, c.Version, c.CPU, c.IRQChip = "winq-emu-alpha10", "11.0.0", "host", "on"
	c.Firmware.Layout = "split"
	c.Firmware.Vars = c.Firmware.Code
	c.Firmware.VarsSHA256 = c.Firmware.CodeSHA256
	if change != nil {
		change(&c)
	}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	d.services.Runner = graphicsRunner{version: c.Version}
	d.services.DetectGraphics = func(context.Context) graphics.Host {
		return graphics.Host{Source: "injected", Adapters: []graphics.Adapter{{Description: "NVIDIA GeForce RTX 4050 Laptop GPU", HardwareID: `PCI\VEN_10DE&DEV_28A1`, VendorID: "10DE", DeviceID: "28A1", DriverVersion: "synthetic-driver"}}}
	}
	return d, h, req
}
func assertGraphicsSpawn(t *testing.T, h *testHost, mode, display, irqchip string) {
	t.Helper()
	args := strings.Join(h.args, " ")
	device := "virtio-vga"
	if mode == "virgl" {
		device = "virtio-vga-gl"
	}
	if mode == "venus" {
		device = "virtio-vga-gl,blob=on,hostmem=4G,venus=on"
	}
	// New Alpha10 VMs receive an initial 1080p display hint. The QEMU test
	// plan validates the same properties that are passed to the host broker.
	if strings.Contains(args, ",xres=") {
		device += ",xres=1920,yres=1080"
	}
	for _, want := range []string{"-device " + device + " ", "-display " + display + " ", "whpx,kernel-irqchip=" + irqchip, "-m 4096", "-smp 4", "usb-kbd,bus=xhci.0", "usb-tablet,bus=xhci.0"} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %q in spawn %s", want, args)
		}
	}
}
func TestAutoGraphicsDefaultCreateAndNormalSpawn(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		change                 func(*poc.Config)
		display, mode, irqchip string
	}{
		{"tested", nil, "sdl,gl=on", "virgl", "on"},
		{"irqchip-off", func(c *poc.Config) { c.IRQChip = "off" }, "sdl,gl=off", "2d", "off"},
		{"different-version", func(c *poc.Config) { c.Version = "11.0.1" }, "sdl,gl=off", "2d", "on"},
		{"different-cpu", func(c *poc.Config) { c.CPU = "qemu64" }, "sdl,gl=off", "2d", "on"},
		{"legacy", func(c *poc.Config) { c.Profile = "qemu-virgl-whpx-v0.0.5"; c.CPU = "qemu64"; c.IRQChip = "off" }, "sdl,gl=off", "2d", "off"},
		{"headless", nil, "none", "2d", "on"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, h, req := graphicsFixture(t, tc.change)
			ctx := context.Background()
			if tc.name == "headless" {
				req.Options["display"] = "none"
			}
			if issues := d.ValidateCreate(ctx, req); len(issues) != 0 {
				t.Fatal(issues)
			}
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			r, err := d.load(req.Name)
			if err != nil || r.Settings.GPU != "auto" {
				t.Fatalf("new default preference %+v %v", r.Settings, err)
			}
			if err := d.Start(ctx, req.Name); err != nil {
				t.Fatal(err)
			}
			assertGraphicsSpawn(t, h, tc.mode, tc.display, tc.irqchip)
			logs, err := d.Logs(ctx, req.Name, false)
			if err != nil || !strings.Contains(logs, `"mode": "`+tc.mode+`"`) {
				t.Fatalf("effective log mode %q: %v", tc.mode, err)
			}
		})
	}
}
func TestGraphicsSettingsAndExplicitSavedVMs(t *testing.T) {
	d, h, req := graphicsFixture(t, nil)
	ctx := context.Background()
	req.Options["gpu"] = "2d"
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"2d", "virgl", "venus", "auto"} {
		if mode != "2d" {
			update := SetRequest{Name: req.Name, Changes: map[string]any{"gpu": mode}}
			if issues := d.ValidateSet(ctx, update); len(issues) > 0 {
				t.Fatal(issues)
			}
			if err := d.Set(ctx, update); err != nil {
				t.Fatal(err)
			}
		}
		r, err := d.load(req.Name)
		if err != nil || r.Settings.GPU != mode {
			t.Fatalf("stored preference mutated: %+v %v", r.Settings, err)
		}
		if err := d.Start(ctx, req.Name); err != nil {
			t.Fatal(err)
		}
		effective, display := mode, "sdl,gl=on"
		if mode == "auto" {
			effective = "virgl"
		}
		if mode == "2d" {
			display = "sdl,gl=off"
		}
		assertGraphicsSpawn(t, h, effective, display, "on")
		if err := d.Stop(ctx, req.Name, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Set(ctx, SetRequest{Name: req.Name, Changes: map[string]any{"display": "none"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	assertGraphicsSpawn(t, h, "2d", "none", "on")
	if err := d.Stop(ctx, req.Name, true); err != nil {
		t.Fatal(err)
	}
	if err := d.Set(ctx, SetRequest{Name: req.Name, Changes: map[string]any{"gpu": "virgl"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	assertGraphicsSpawn(t, h, "virgl", "none", "on")
	// No migration: show/load retain the user's explicit setting, not an
	// effective mode written back by policy resolution.
	r, err := d.load(req.Name)
	if err != nil || r.Settings.GPU != "virgl" {
		t.Fatal("existing explicit preference changed")
	}
	if _, err := os.Stat(filepath.Join(d.root, req.Name, "disk.qcow2")); err != nil {
		t.Fatal(err)
	}
}
