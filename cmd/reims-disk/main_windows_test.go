package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestReadCommands(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	if err := run(t.Context(), []string{"--help"}, &out, io.Discard); err != nil || !strings.Contains(out.String(), "--confirm") {
		t.Fatal(err, out.String())
	}
	for _, args := range [][]string{{"init"}, {"snapshot", "list"}, {"snapshot", "tree"}, {"snapshot", "verify"}} {
		out.Reset()
		err := run(t.Context(), append(args, "--store", root), &out, io.Discard)
		if err != nil || !json.Valid(out.Bytes()) {
			t.Fatal(args, err, out.String())
		}
		if args[0] == "snapshot" && strings.TrimSpace(out.String()) != "[]" {
			t.Fatal(out.String())
		}
	}
}

func TestRefuseAmbiguousWrites(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"snapshot", "delete", "--name", "base"}, "--confirm"},
		{[]string{"snapshot", "delete", "--name", "base", "--confirm", "other"}, "--confirm"},
		{[]string{"snapshot", "restore", "--name", "base", "--to", "new", "--qemu-img", "x"}, "--sha256"},
		{[]string{"clone", "--source", "src", "--qemu-img", "x", "--sha256", "y"}, "--to"},
		{[]string{"expand", "--source", "src", "--to", "new", "--qemu-img", "x", "--sha256", "y", "--size-gib", "-1"}, "--size-gib"},
		{[]string{"snapshot", "list", "--source", "unexpected"}, "source"},
		{[]string{"snapshot", "verify", "--description", "unexpected"}, "description"},
		{[]string{"snapshot", "create", "--name", "base", "--source", "x", "--qemu-img", "x", "--sha256", "x", "--description", "非法\n换行"}, "single line"},
		{[]string{"init", "extra"}, "位置参数"},
	} {
		var out bytes.Buffer
		err := run(t.Context(), append(tc.args, "--store", root), &out, io.Discard)
		if err == nil || !strings.Contains(err.Error(), tc.want) || out.Len() != 0 {
			t.Errorf("%v returned %v, %q", tc.args, err, out.String())
		}
	}
}
