package poc

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testedGraphicsConfig(t *testing.T, c Config) Config {
	t.Helper()
	c.Profile, c.Version, c.CPU, c.IRQChip = "winq-emu-alpha10", "11.0.0", "host", "on"
	vars := filepath.Join(filepath.Dir(c.Firmware.Code), "OVMF_VARS.fd")
	if err := os.WriteFile(vars, make([]byte, 4096), 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := hashFile(vars)
	if err != nil {
		t.Fatal(err)
	}
	c.Firmware = Firmware{Layout: "split", Code: c.Firmware.Code, CodeSHA256: c.Firmware.CodeSHA256, Vars: vars, VarsSHA256: hash}
	return c
}

func TestAutoGraphicsEffectivePlan(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Config, *Options)
		want   string
	}{
		{"tested", func(*Config, *Options) {}, "virgl"},
		{"irqchip-off", func(c *Config, _ *Options) { c.IRQChip = "off" }, "2d"},
		{"different-version", func(c *Config, _ *Options) { c.Version = "11.0.1" }, "2d"},
		{"different-cpu", func(c *Config, _ *Options) { c.CPU = "qemu64" }, "2d"},
		{"host-cpu-features", func(c *Config, _ *Options) { c.CPU = "host,+sse4.2" }, "2d"},
		{"combined-firmware", func(c *Config, _ *Options) {
			c.Firmware.Layout = "combined"
			c.Firmware.Vars = ""
			c.Firmware.VarsSHA256 = ""
		}, "2d"},
		{"legacy-profile", func(c *Config, _ *Options) { c.Profile = "qemu-virgl-whpx-v0.0.5"; c.CPU = "qemu64"; c.IRQChip = "off" }, "2d"},
		{"headless", func(_ *Config, o *Options) { o.Display = "none" }, "2d"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, o := fixture(t)
			c = testedGraphicsConfig(t, c)
			o.Mode = "auto"
			tc.change(&c, &o)
			p, err := BuildPlan(c, o)
			if err != nil {
				t.Fatal(err)
			}
			if p.Mode != tc.want {
				t.Fatalf("effective mode %q want %q", p.Mode, tc.want)
			}
			args := strings.Join(p.QEMU.Args, " ")
			device, display := "virtio-vga", "sdl,gl=off"
			if tc.want == "virgl" {
				device, display = "virtio-vga-gl", "sdl,gl=on"
			}
			if o.Display == "none" {
				display = "none"
			}
			for _, want := range []string{"-device " + device + " ", "-display " + display + " ", "whpx,kernel-irqchip=" + c.IRQChip, "-cpu " + c.CPU + " ", "-m 4096", "-smp 4", "usb-kbd,bus=xhci.0", "usb-tablet,bus=xhci.0"} {
				if !strings.Contains(args, want) {
					t.Errorf("missing %q in %s", want, args)
				}
			}
		})
	}
}

func TestAutoGraphicsExplicitOverrides(t *testing.T) {
	c, o := fixture(t)
	c = testedGraphicsConfig(t, c)
	for _, mode := range []string{"2d", "virgl", "venus"} {
		for _, display := range []string{"sdl", "none"} {
			o.Mode, o.Display = mode, display
			p, err := BuildPlan(c, o)
			if err != nil {
				t.Fatal(err)
			}
			if p.Mode != mode {
				t.Fatalf("explicit mode changed: %q -> %q", mode, p.Mode)
			}
		}
	}
}

func TestAutoGraphicsProbesSelectedModeWithoutRuntimeFallback(t *testing.T) {
	for _, fail := range []string{"missing-gl", "runtime-error"} {
		t.Run(fail, func(t *testing.T) {
			c, o := fixture(t)
			c = testedGraphicsConfig(t, c)
			o.Mode = "auto"
			r := &fakeRunner{version: "11.0.0", noGL: fail == "missing-gl", failBoot: fail == "runtime-error"}
			logPath, err := Launch(context.Background(), c, o, r, io.Discard)
			if err == nil {
				t.Fatal("selected VirGL failure hidden")
			}
			b, readErr := os.ReadFile(logPath)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if !strings.Contains(string(b), `"mode": "virgl"`) {
				t.Fatalf("effective mode missing from log: %s", b)
			}
			launches := 0
			for _, call := range r.calls {
				if len(call.Args) > 0 && call.Args[0] == "-accel" && len(call.Args) > 1 && call.Args[1] != "help" {
					launches++
					if !strings.Contains(strings.Join(call.Args, " "), "-display sdl,gl=on") {
						t.Fatal("retried with 2D")
					}
				}
			}
			wantLaunches := 1
			if fail == "missing-gl" {
				wantLaunches = 0
			}
			if launches != wantLaunches {
				t.Fatalf("launches=%d want %d", launches, wantLaunches)
			}
		})
	}
}
