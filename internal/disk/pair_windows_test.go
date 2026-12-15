package disk

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// A minimal header for unit tests only. Never passed to qemu-img.
func fixture(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	b := make([]byte, 512)
	copy(b, "QFI\xfb")
	binary.BigEndian.PutUint32(b[4:], 3)
	binary.BigEndian.PutUint32(b[20:], 9)
	binary.BigEndian.PutUint64(b[24:], 1<<20)
	binary.BigEndian.PutUint32(b[100:], 104)
	must(t, os.WriteFile(filepath.Join(d, diskFile), b, 0600))
	must(t, os.WriteFile(filepath.Join(d, varsFile), []byte("vars"), 0600))
	return d
}

func TestPairLeases(t *testing.T) {
	d := fixture(t)
	before, err := inspect(t.Context(), d)
	must(t, err)
	for _, name := range []string{varsFile, diskFile} {
		path := filepath.Join(d, name)
		f, err := os.Open(path)
		must(t, err)
		if _, err := inspect(t.Context(), d); err == nil {
			t.Error("accepted busy ", name)
		}
		must(t, f.Close())
		link := filepath.Join(t.TempDir(), name)
		must(t, os.Link(path, link))
		if _, err := inspect(t.Context(), d); err == nil {
			t.Error("accepted linked ", name)
		}
		must(t, os.Remove(link))
	}
	var g guards
	defer g.close()
	p, err := g.pair(d, exclusive)
	must(t, err)
	for _, name := range []string{varsFile, diskFile} {
		if f, err := os.OpenFile(filepath.Join(d, name), os.O_WRONLY, 0); err == nil {
			f.Close()
			t.Fatal("writer admitted during capture")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = p.capture(ctx, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	after, err := p.capture(t.Context(), "")
	must(t, err)
	if after != before {
		t.Fatal("changed input pair")
	}
}

func TestRejectUnsafeImages(t *testing.T) {
	for name, offset := range map[string]int{"magic": 0, "version": 7, "backing": 15, "length": 19, "cluster": 23, "alignment": 31, "crypt": 35, "snapshots": 63, "snapshotOffset": 71, "dirty": 79, "external": 78, "extensions": 104, "headerLength": 103} {
		t.Run(name, func(t *testing.T) {
			d := fixture(t)
			path := filepath.Join(d, diskFile)
			data, err := os.ReadFile(path)
			must(t, err)
			data[offset] = 1
			must(t, os.WriteFile(path, data, 0600))
			if _, err := inspect(t.Context(), d); err == nil {
				t.Fatal("accepted unsafe header")
			}
		})
	}
}
