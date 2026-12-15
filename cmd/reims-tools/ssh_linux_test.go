//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestUninstallRefusesUnrelatedFiles(t *testing.T) {
	home := t.TempDir()
	d := filepath.Join(home, ".local/lib/reims-guest")
	if err := os.MkdirAll(d, 0700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"agent", ".reims-v1", ".extra"} {
		if err := os.WriteFile(filepath.Join(d, n), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func() error {
		cmd := exec.Command("/bin/sh", "-c", dir+uninstall)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		return cmd.Run()
	}
	if run() == nil {
		t.Fatal("accepted foreign file")
	}
	for _, n := range []string{"agent", ".reims-v1", ".extra"} {
		if _, err := os.Stat(filepath.Join(d, n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(d, ".extra")); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
