package share

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func pinned(t *testing.T, dir string) chain {
	t.Helper()
	c, err := pin(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.close)
	return c
}

func TestFolders(t *testing.T) {
	dir := t.TempDir()
	private := t.TempDir()
	priv := pinned(t, private)
	nested := filepath.Join(dir, "我的资料")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	for _, folders := range [][]Folder{nil, {{"private", private, true}}, {{"a", dir, true}, {"b", nested, false}}, {{"a", dir, false}, {"A", nested, true}}, {{".", dir, false}}, {{"a", `C:\`, true}}, {{"a", `relative`, true}}, {{"a", dir + `\..`, true}}} {
		if e, err := authorize(folders, priv); err == nil {
			e.close()
			t.Fatalf("accepted %+v", folders)
		}
	}
}

func TestUpload(t *testing.T) {
	var g grant
	dir := t.TempDir()
	parent := pinned(t, dir).last()
	const name = "文件 🚀.txt"
	for i, s := range []string{"first", "second"} {
		exists, err := g.upload(parent, name, strings.NewReader(s), true)
		if err != nil || exists != (i == 1) {
			t.Fatalf("upload %d: %v %v", i, exists, err)
		}
	}
	if _, err := g.upload(parent, name, io.MultiReader(strings.NewReader("partial"), errReader{}), true); err == nil {
		t.Fatal("partial accepted")
	}
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(b) != "second" {
		t.Fatal(string(b), err)
	}
	list, err := child(parent, "", syscall.FILE_LIST_DIRECTORY|readAttributes, fileOpen, directory, shareRW)
	if err != nil {
		t.Fatal(err)
	}
	defer list.Close()
	names, err := list.Readdirnames(-1)
	if err != nil || len(names) != 1 || names[0] != name {
		t.Fatal(names, err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("interrupted") }

// Use a junction in a synthetic tree, without requiring symlink privileges.
func junction(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", "junction", `..\outside`)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("junction: %v %s", err, out)
	}
}

func TestPinAndLinks(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "allowed")
	outside := filepath.Join(base, "outside")
	for _, path := range []string{dir, outside} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	junction(t, dir)
	if c, err := pin(filepath.Join(dir, "junction")); err == nil {
		c.close()
		t.Fatal("junction as root")
	}
	target := filepath.Join(outside, "data")
	if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	root := pinned(t, dir).last()
	var g grant
	if err := os.Rename(dir, dir+"-moved"); err == nil {
		t.Fatal("root moved during grant")
	}
	for _, name := range []string{"link", "junction"} {
		if f, err := child(root, name, readAttributes, fileOpen, 0, shareRW); err == nil {
			f.Close()
			t.Fatal(name)
		}
		if _, err := g.upload(root, name, strings.NewReader("changed"), true); err == nil {
			t.Fatal(name)
		}
	}
}
