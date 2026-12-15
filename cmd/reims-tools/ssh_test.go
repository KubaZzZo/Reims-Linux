package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPinnedEndpoint(t *testing.T) {
	p := filepath.Join(t.TempDir(), "test pin")
	if err := os.WriteFile(p, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	e := endpoint{2226, "demo", p, p}
	a, err := e.args()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"none", "StrictHostKeyChecking=yes", "UpdateHostKeys=no", "BatchMode=yes", "GlobalKnownHostsFile=none", "IdentityAgent=none", "IdentitiesOnly=yes", `UserKnownHostsFile="` + filepath.ToSlash(p) + `"`, "demo@127.0.0.1"} {
		if !slices.Contains(a, s) {
			t.Fatal(s)
		}
	}
	for _, name := range []string{"root", "-v", "user@host", "x;sh", "user\n", strings.Repeat("a", 33)} {
		e.user = name
		if _, err = e.args(); err == nil {
			t.Fatal(name)
		}
	}
	e.user = "demo"
	e.known = "relative"
	if _, err = e.args(); err == nil {
		t.Fatal("accepted unpinned path")
	}
}
