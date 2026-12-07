package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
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
