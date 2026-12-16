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

func TestDetectionAndFirstInstall(t *testing.T) {
	home := t.TempDir()
	run := func(script string) int {
		cmd := exec.Command("/bin/sh", "-c", dir+script)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		if err := cmd.Run(); err != nil {
			return cmd.ProcessState.ExitCode()
		}
		return 0
	}
	if run(detect) != 70 || run(fresh) != 0 || run(detect) != 78 {
		t.Fatal("wrong absent/incomplete status")
	}
	file := filepath.Join(home, ".local/lib/reims-guest/agent")
	if err := os.WriteFile(file, []byte("original"), 0700); err != nil {
		t.Fatal(err)
	}
	if run(detect) != 0 || run(fresh) == 0 {
		t.Fatal("ensure must refuse concurrent install")
	}
	if err := os.Remove(filepath.Join(filepath.Dir(file), ".reims-v1")); err != nil {
		t.Fatal(err)
	}
	if run(detect) != 77 {
		t.Fatal("foreign installation")
	}
}
