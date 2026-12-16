package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reims-linux/internal/share"
)

func TestLoginCLI(t *testing.T) {
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	pair := filepath.Join(t.TempDir(), "pair")
	if err := share.Pair(pair, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	keys := filepath.Join(pair, "guest")
	var out bytes.Buffer
	args := []string{"auto-add", "--keys", keys, "--host", "127.0.0.1:9443", "工作 资料", t.TempDir()}
	if err := run(t.Context(), args, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	unit := strings.TrimSpace(out.String())
	path := filepath.Join(config, "systemd", "user", unit)
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	if err := run(t.Context(), []string{"auto-remove", unit}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unit still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(keys, "guest.key")); err != nil {
		t.Fatal(err)
	}
	args[len(args)-1] = keys
	if err := run(t.Context(), args, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted nonempty target")
	}
}
