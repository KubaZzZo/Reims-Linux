package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoginUnit(t *testing.T) {
	body, err := loginUnit("/安装 路径/reims-share", "/密钥/%h", "10.0.2.2:9443", "-共享 $HOME", "/mnt/\"a\\b")
	if err != nil {
		t.Fatal(err)
	}
	want := "ExecStart=:\"/安装 路径/reims-share\" \"mount\" \"--keys\" \"/密钥/%%h\" \"--host\" \"10.0.2.2:9443\" \"--\" \"-共享 $HOME\" \"/mnt/\\\"a\\\\b\"\n"
	for _, s := range []string{want, "Restart=on-failure\nRestartSec=15s\n", "WantedBy=default.target\n"} {
		if !strings.Contains(body, s) {
			t.Fatalf("missing %q in %s", s, body)
		}
	}
	for _, name := range []string{"", "..", "docs/file", "docs\nExecStart=other", "\xff"} {
		if _, err := loginUnit("/bin/tool", "/keys", "10.0.2.2:9443", name, "/mnt/a"); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}

func TestLoginUnitLifecycle(t *testing.T) {
	dir := t.TempDir()
	body, err := loginUnit("/bin/tool", "/keys", "10.0.2.2:9443", "文档", "/mnt/a")
	if err != nil {
		t.Fatal(err)
	}
	name := unitName(body)
	if err := writeUnit(dir, body); err != nil {
		t.Fatal(err)
	}
	if err := writeUnit(dir, body); !os.IsExist(err) {
		t.Fatalf("duplicate: %v", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 || files[0].Name() != name {
		t.Fatal(files, err)
	}
	if err := removeUnit(dir, "../"+name); err == nil {
		t.Fatal("accepted path")
	}
	wants := filepath.Join(dir, "default.target.wants")
	if err := os.Mkdir(wants, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(wants, name)
	if err := os.WriteFile(link, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeUnit(dir, name); err == nil {
		t.Fatal("removed enabled unit")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := removeUnit(dir, name); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unit still exists: %v", err)
	}
	if err := os.WriteFile(path, []byte(body+"# edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeUnit(dir, name); err == nil {
		t.Fatal("removed edited unit")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != body+"# edited" {
		t.Fatal(err)
	}
}
