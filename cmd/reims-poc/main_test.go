package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"reims-linux/internal/poc"
	"reims-linux/internal/testutil"
)

func TestHelpAndInvalidCLI(t *testing.T) {
	for _, args := range [][]string{nil, {"help"}, {"--help"}, {"boot", "--help"}, {"probe", "--help"}} {
		var out, errOut bytes.Buffer
		if err := run(context.Background(), args, &out, &errOut); err != nil {
			t.Fatal(args, err)
		}
		if out.Len()+errOut.Len() == 0 {
			t.Fatal("empty help")
		}
	}
	for _, args := range [][]string{{"unknown"}, {"boot"}, {"probe"}, {"boot", "--config", "x", "unexpected"}, {"boot", "--unsafe"}} {
		if err := run(context.Background(), args, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
			t.Fatal("invalid CLI accepted", args)
		}
	}
	var out bytes.Buffer
	if err := run(context.Background(), []string{"help"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "--run") {
		t.Fatal("help does not explain dry run")
	}
}

func TestDefaultAutoGraphicsPreviewAndOverrides(t *testing.T) {
	root := testutil.TempDir(t)
	write := func(name string, b []byte) (string, string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		return p, hex.EncodeToString(sum[:])
	}
	q, qh := write("synthetic-qemu.exe", []byte("not executable"))
	img, imgh := write("synthetic-img.exe", []byte("not executable"))
	fw, fwh := write("code.fd", make([]byte, 4096))
	vars, varsh := write("vars.fd", make([]byte, 4096))
	isoBytes := make([]byte, 40960)
	copy(isoBytes[32769:], "CD001")
	iso, isoh := write("synthetic.iso", isoBytes)
	data := filepath.Join(root, "vm-data")
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	base := poc.Config{Profile: "winq-emu-alpha10", Version: "11.0.0", CPU: "host", IRQChip: "on", QEMU: q, QEMUSHA256: qh, QEMUImg: img, QEMUImgSHA256: imgh, Firmware: poc.Firmware{Layout: "split", Code: fw, CodeSHA256: fwh, Vars: vars, VarsSHA256: varsh}}
	for _, tc := range []struct{ name, gpu, irqchip, version, want string }{
		{"default", "", "on", "11.0.0", "virgl"},
		{"explicit-auto", "auto", "on", "11.0.0", "virgl"},
		{"explicit-2d", "2d", "on", "11.0.0", "2d"},
		{"explicit-venus", "venus", "on", "11.0.0", "venus"},
		{"irqchip-off-default", "", "off", "11.0.0", "2d"},
		{"irqchip-off-explicit", "virgl", "off", "11.0.0", "virgl"},
		{"other-version", "", "on", "11.0.1", "2d"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := base
			c.IRQChip, c.Version = tc.irqchip, tc.version
			b, err := json.Marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			config, _ := write("runtime.json", b)
			args := []string{"boot", "--config", config, "--data-root", data, "--iso", iso, "--iso-sha256", isoh}
			if tc.gpu != "" {
				args = append(args, "--gpu", tc.gpu)
			}
			var out bytes.Buffer
			if err := run(context.Background(), args, &out, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			var p poc.Plan
			if err := json.Unmarshal(out.Bytes(), &p); err != nil {
				t.Fatal(err)
			}
			if p.Mode != tc.want {
				t.Fatalf("CLI effective mode %q want %q", p.Mode, tc.want)
			}
			cmd := strings.Join(p.QEMU.Args, " ")
			display := "sdl,gl=on"
			if tc.want == "2d" {
				display = "sdl,gl=off"
			}
			for _, want := range []string{"-display " + display + " ", "-smp 4", "-m 4096", "whpx,kernel-irqchip=" + tc.irqchip, "-cpu host"} {
				if !strings.Contains(cmd, want) {
					t.Errorf("missing %q in %s", want, cmd)
				}
			}
			if _, err := os.Stat(p.VMDir); !os.IsNotExist(err) {
				t.Fatal("preview created VM data")
			}
		})
	}
}

func TestRunLocksBeforeRuntimeHashValidation(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("real boot entry targets Windows")
	}
	root := t.TempDir()
	vm := filepath.Join(root, "ubuntu")
	if err := os.MkdirAll(filepath.Join(vm, ".lock"), 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, "runtime.json")
	// This intentionally invalid config must not be validated until after lock.
	if err := os.WriteFile(config, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"boot", "--config", config, "--data-root", root, "--run"}
	err := run(context.Background(), args, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "已锁定") {
		t.Fatalf("runtime validated before lock: %v", err)
	}
}
