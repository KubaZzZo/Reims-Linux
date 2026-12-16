package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Only the explicitly launched test process may use an isolated display.
func TestMain(m *testing.M) {
	if os.Getenv("REIMS_TEST_DISPLAY") == "isolated" {
		if err := serve(true); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}
func TestInfo(t *testing.T) {
	v, err := info()
	if err != nil || v.CPUs <= 0 || v.MemoryBytes == 0 || v.AvailableBytes > v.MemoryBytes || v.RootFreeBytes > v.RootBytes || v.RootBytes == 0 || v.Kernel == "" {
		t.Fatal(v, err)
	}
}
func TestUserPermission(t *testing.T) {
	p := filepath.Join(t.TempDir(), "permission")
	if permitted(p) {
		t.Fatal("missing")
	}
	if err := os.WriteFile(p, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !permitted(p) {
		t.Fatal("private file")
	}
	if err := os.Chmod(p, 0644); err != nil {
		t.Fatal(err)
	}
	if permitted(p) {
		t.Fatal("public")
	}
	if err := os.Symlink(p, p+"-link"); err != nil {
		t.Fatal(err)
	}
	if permitted(p + "-link") {
		t.Fatal("symlink")
	}
}

func TestActiveDesktop(t *testing.T) {
	for _, kind := range []string{"x11", "wayland"} {
		props := "Active=yes\nLockedHint=no\nUser=1000\nType=" + kind + "\n"
		if !activeDesktop(props, kind, "1000") || activeDesktop(props, "tty", "1000") || activeDesktop(props, kind, "100") || activeDesktop("Active=yes\nLockedHint=yes\nUser=1000\nType="+kind+"\n", kind, "1000") {
			t.Fatal(kind)
		}
	}
	if activeDesktop("Active=yes\nLockedHint=no\nUser=1000\nType=wayland\n", "x11", "1000") {
		t.Fatal("display changed")
	}
}
