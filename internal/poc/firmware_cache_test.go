package poc

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cacheFirmwareFixture(t *testing.T) (Config, Options) {
	t.Helper()
	c, o := fixture(t)
	c = testedGraphicsConfig(t, c)
	b, err := os.ReadFile(c.Firmware.Code)
	if err != nil {
		t.Fatal(err)
	}
	b[0] ^= 1
	path := filepath.Join(filepath.Dir(c.Firmware.Code), "patched-code.fd")
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := hashFile(path)
	if err != nil {
		t.Fatal(err)
	}
	c.Firmware.GPUSharedBAR = &GPUSharedBARFirmware{Code: path, CodeSHA256: hash}
	return c, o
}

func TestSharedBARFirmwareSelectionAndRollback(t *testing.T) {
	c, o := cacheFirmwareFixture(t)
	before := vmIdentity(c)
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"venus", "virgl", "2d", "auto"} {
		o.Mode = mode
		p, err := BuildPlan(c, o)
		if err != nil {
			t.Fatal(err)
		}
		var code map[string]any
		for i, arg := range p.QEMU.Args {
			if arg == "-blockdev" {
				var block map[string]any
				if err := json.Unmarshal([]byte(p.QEMU.Args[i+1]), &block); err != nil {
					t.Fatal(err)
				}
				if block["node-name"] == "fw0" {
					code = block
				}
				if block["node-name"] == "fw1" && block["file"].(map[string]any)["filename"] != filepath.Join(p.VMDir, "vars.fd") {
					t.Fatal("existing VARS path changed")
				}
			}
		}
		want := c.Firmware.Code
		if mode == "venus" {
			want = c.Firmware.GPUSharedBAR.Code
		}
		if code["file"].(map[string]any)["filename"] != want || code["read-only"] != true {
			t.Fatalf("wrong CODE: %v", code)
		}
		if strings.Contains(strings.Join(p.QEMU.Args, " "), "opt/reims/virtio-gpu-shmem-cache") != (mode == "venus") {
			t.Fatal("wrong cache opt-in")
		}
	}
	c.Firmware.GPUSharedBAR = nil
	if vmIdentity(c) != before {
		t.Fatal("override changes existing VM identity or prevents rollback")
	}
	o.Mode = "venus"
	p, err := BuildPlan(c, o)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(p.QEMU.Args, " "), "opt/reims/virtio-gpu-shmem-cache") {
		t.Fatal("rollback retained opt-in")
	}
}

func TestSharedBARFirmwareRejectsInvalidArtifacts(t *testing.T) {
	for _, kind := range []string{"digest", "size", "same-file", "layout", "profile", "version", "inside-vm"} {
		t.Run(kind, func(t *testing.T) {
			c, o := cacheFirmwareFixture(t)
			patch := c.Firmware.GPUSharedBAR
			switch kind {
			case "digest":
				patch.CodeSHA256 = strings.Repeat("0", 64)
			case "size":
				if err := os.WriteFile(patch.Code, make([]byte, 4096), 0600); err != nil {
					t.Fatal(err)
				}
				patch.CodeSHA256, _ = hashFile(patch.Code)
			case "same-file":
				patch.Code, patch.CodeSHA256 = c.Firmware.Code, c.Firmware.CodeSHA256
			case "layout":
				c.Firmware.Layout = "combined"
				c.Firmware.Vars = ""
				c.Firmware.VarsSHA256 = ""
			case "profile":
				c.Profile = "qemu-virgl-whpx-v0.0.5"
				c.CPU = "qemu64"
				c.IRQChip = "off"
			case "version":
				c.Version = "11.0.1"
			case "inside-vm":
				patch.Code = filepath.Join(o.Root, o.Name, "patched.fd")
				if err := os.MkdirAll(filepath.Dir(patch.Code), 0700); err != nil {
					t.Fatal(err)
				}
				o.Mode = "venus"
				if _, err := BuildPlan(c, o); err == nil {
					t.Fatal("managed output accepted as firmware input")
				}
				return
			}
			if err := c.Validate(); err == nil {
				t.Fatal("invalid override accepted")
			}
		})
	}
}

func TestSharedBARFirmwareFollowsFinalGraphicsPolicy(t *testing.T) {
	for _, mode := range []string{"venus", "virgl", "2d"} {
		t.Run(mode, func(t *testing.T) {
			c, o := cacheFirmwareFixture(t)
			o.Mode = "venus"
			if mode == "venus" {
				o.Mode = "2d"
			}
			o.SelectGraphics = func(ProbeReport) (string, error) { return mode, nil }
			p, _, err := PreparePlan(context.Background(), c, o, &fakeRunner{version: "11.0.0"}, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Join(p.QEMU.Args, " ")
			if strings.Contains(args, "opt/reims/virtio-gpu-shmem-cache") != (mode == "venus") {
				t.Fatal("firmware did not follow final mode")
			}
			if strings.Contains(args, "patched-code.fd") != (mode == "venus") {
				t.Fatal("stale CODE after policy selection")
			}
			// Launch preparation again with the original CODE. Existing writable
			// state must survive without firmware migration or identity changes.
			paths := []string{filepath.Join(p.VMDir, "vars.fd"), filepath.Join(p.VMDir, "disk.qcow2"), filepath.Join(p.VMDir, "vm.json")}
			before := make([][]byte, len(paths))
			for i, path := range paths {
				before[i], err = os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
			}
			c.Firmware.GPUSharedBAR = nil
			if _, err := Prepare(context.Background(), c, o, &fakeRunner{version: "11.0.0"}, io.Discard); err != nil {
				t.Fatal(err)
			}
			for i, path := range paths {
				after, err := os.ReadFile(path)
				if err != nil || string(after) != string(before[i]) {
					t.Fatalf("rollback changed %s: %v", path, err)
				}
			}
		})
	}
}
