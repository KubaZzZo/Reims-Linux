package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reims-linux/internal/poc"
	"reims-linux/internal/testutil"
)

func TestGraphicsDLLsPreviewAndProbeRejectDrift(t *testing.T) {
	root := testutil.TempDir(t)
	write := func(name string, content []byte) (string, string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(content)
		return path, hex.EncodeToString(sum[:])
	}
	q, qh := write("qemu.exe", []byte("synthetic, never executed"))
	fw, fwh := write("code.fd", make([]byte, 4096))
	c := poc.Config{Profile: "winq-emu-alpha10", Version: "11.0.0", CPU: "host", IRQChip: "on", QEMU: q, QEMUSHA256: qh, QEMUImg: q, QEMUImgSHA256: qh, Firmware: poc.Firmware{Layout: "split", Code: fw, CodeSHA256: fwh, Vars: fw, VarsSHA256: fwh}, GraphicsDLLs: poc.GraphicsDLLs{}}
	for _, name := range []string{"libvirglrenderer-1.dll", "libepoxy-0.dll", "SDL2.dll"} {
		_, c.GraphicsDLLs[name] = write(name, []byte(name))
	}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	config, _ := write("runtime.json", b)
	isoBytes := make([]byte, 40960)
	copy(isoBytes[32769:], "CD001")
	iso, isoh := write("synthetic.iso", isoBytes)
	preview := []string{"boot", "--config", config, "--data-root", root, "--iso", iso, "--iso-sha256", isoh}
	if err := run(context.Background(), preview, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	write("SDL2.dll", []byte("changed"))
	for _, args := range [][]string{preview, {"probe", "--config", config}} {
		var out bytes.Buffer
		err := run(context.Background(), args, &out, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "SDL2.dll") || !strings.Contains(err.Error(), "SHA-256") || out.Len() != 0 {
			t.Fatalf("entry accepted DLL drift: %v %s", err, out.String())
		}
	}
	if _, err := os.Stat(filepath.Join(root, "ubuntu")); !os.IsNotExist(err) {
		t.Fatal("preview created VM data")
	}
}
