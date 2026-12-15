package main

import (
	"os"
	"path/filepath"
	"testing"
)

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
