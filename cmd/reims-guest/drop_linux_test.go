package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reims-linux/internal/guesttools"
)

func TestReceiveFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inbox")
	data := "hello\x00world"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	send := func(name, body string, allowed func() bool) error {
		b, _ := json.Marshal(guesttools.Drop{Name: name, Size: int64(len(data)), SHA256: sum})
		_, err := saveDrop(dir, strings.NewReader(string(b)+"\n"+body), allowed)
		return err
	}
	yes := func() bool { return true }
	for _, name := range []string{"../escape", "a/b", "a\\b", ".hidden", ".", "", "a\nb"} {
		if send(name, data, yes) == nil {
			t.Fatal(name)
		}
	}
	for _, bad := range []string{data + "!", data[1:], strings.ToUpper(data)} {
		if send("bad", bad, yes) == nil {
			t.Fatal("bad body")
		}
	}
	count := 0
	if send("revoked", data, func() bool { count++; return count == 1 }) == nil {
		t.Fatal("revoked during upload")
	}
	name := "测试 文件.txt"
	if err := send(name, data, yes); err != nil {
		t.Fatal(err)
	}
	if send(name, data, yes) == nil {
		t.Fatal("duplicate accepted")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(b) != data {
		t.Fatal(err)
	}
}
