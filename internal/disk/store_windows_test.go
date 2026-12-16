package disk

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSnapshotDescription(t *testing.T) {
	for _, bad := range []string{strings.Repeat("汉", 513), "\xff", "a\x00b", "\r", "\n", "\t", "\u2028", "\u2029"} {
		if _, err := (Store{}).CreateWithDescription(t.Context(), "", "base", "", bad); err == nil || !strings.Contains(err.Error(), "description") {
			t.Errorf("description %q: %v", bad, err)
		}
	}
	must(t, validateDescription(strings.Repeat("汉", 512)))
	id := strings.Repeat("0", 24)
	r := record{Snapshot: Snapshot{Name: strings.Repeat("x", 64), Parent: strings.Repeat("y", 64), Description: strings.Repeat("&", 512), Created: time.Now().UTC(), Pair: Pair{maxSize, strings.Repeat("a", 64), strings.Repeat("b", 64)}}, StoreID: id, DirID: id, DiskID: id, VarsID: id}
	b, err := r.encode()
	must(t, err)
	if len(b) > 4096 {
		t.Fatalf("escaped manifest too large: %d", len(b))
	}
}

// Build a published snapshot from the same synthetic header as TestPairLeases.
func addFixture(t *testing.T, s Store, name, parent, description string) string {
	t.Helper()
	dir := filepath.Join(s.Root, snapshots, name)
	must(t, publish(fixture(t), dir))
	var g guards
	defer g.close()
	id, err := s.lock(&g)
	must(t, err)
	d, err := g.hold(dir, directory)
	must(t, err)
	p, err := g.pair(dir, exclusive)
	must(t, err)
	pair, err := p.capture(t.Context(), "")
	must(t, err)
	r := record{Snapshot: Snapshot{Name: name, Parent: parent, Description: description, Created: time.Now().UTC(), Pair: pair}, StoreID: id, DirID: d.id, DiskID: p.disk.id, VarsID: p.vars.id}
	b, err := r.encode()
	must(t, err)
	if description == "" && bytes.Contains(b, []byte("description")) {
		t.Fatal("empty description changed legacy manifest")
	}
	must(t, writeNew(filepath.Join(dir, manifest), b))
	return dir
}

func TestVerifySnapshots(t *testing.T) {
	s := Store{Root: t.TempDir()}
	must(t, s.Init())
	addFixture(t, s, "base", "", "")
	const desc = "升级前 🎨"
	dir := addFixture(t, s, "child", "base", desc)
	list, err := s.List()
	must(t, err)
	tree, err := Tree(list)
	must(t, err)
	if len(list) != 2 || list[0].Description != "" || list[1].Description != desc || tree[0].Children[0].Description != desc {
		t.Fatal(list)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Verify(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, file := range []string{diskFile, varsFile, manifest} {
		path := filepath.Join(dir, file)
		must(t, os.Chmod(path, 0400))
		verified, err := s.Verify(t.Context())
		must(t, os.Chmod(path, 0600))
		must(t, err)
		if len(verified) != 2 || verified[1] != list[1] {
			t.Fatal(verified)
		}
		b, err := os.ReadFile(path)
		must(t, err)
		changed := bytes.Clone(b)
		if file == manifest {
			changed = bytes.Replace(b, []byte("升级前"), []byte("升级后"), 1)
		} else {
			changed[len(changed)-1] ^= 1
		}
		must(t, os.WriteFile(path, changed, 0600))
		if file != manifest {
			_, err = s.List()
			must(t, err)
		}
		got, err := s.Verify(t.Context())
		if got != nil || err == nil || !strings.Contains(err.Error(), "child") || (file != manifest && !strings.Contains(err.Error(), file+" SHA-256 mismatch")) {
			t.Fatalf("%s: %v %v", file, got, err)
		}
		after, err := os.ReadFile(path)
		must(t, err)
		if !bytes.Equal(after, changed) {
			t.Fatalf("verify modified %s", file)
		}
		must(t, os.WriteFile(path, b, 0600))
	}
	must(t, exactFiles(filepath.Join(s.Root, work)))
	must(t, exactFiles(filepath.Join(s.Root, copies)))
}

func TestTreeAndNames(t *testing.T) {
	for _, name := range []string{"", `..\x`, "/escape", "X", "x:stream", "con", "com1", "a.", strings.Repeat("a", 65)} {
		if valid(name) {
			t.Fatalf("accepted %q", name)
		}
	}
	for _, list := range [][]Snapshot{
		{{Name: "one", Parent: "missing"}},
		{{Name: "one"}, {Name: "one"}},
		{{Name: "one", Parent: "two"}, {Name: "two", Parent: "one"}},
	} {
		if _, err := Tree(list); err == nil {
			t.Fatalf("accepted %+v", list)
		}
	}
	tree, err := Tree([]Snapshot{{Name: "a", Parent: "root"}, {Name: "b", Parent: "root"}, {Name: "root"}})
	must(t, err)
	if len(tree) != 1 || len(tree[0].Children) != 2 || tree[0].Children[1].Name != "b" {
		t.Fatal(tree)
	}
}

func TestIsolation(t *testing.T) {
	s := Store{Root: t.TempDir()}
	must(t, s.Init())
	for _, job := range []string{"", "..", `delete-1\..`, "pending-1:stream", "delete-123.bad"} {
		if _, err := s.Recover(t.Context(), job, "base", "output"); err == nil || !strings.Contains(err.Error(), "invalid recovery") {
			t.Fatalf("accepted job %q: %v", job, err)
		}
	}
	if s.Init() == nil {
		t.Fatal("reinitialized store")
	}
	var g guards
	defer g.close()
	_, err := s.lock(&g)
	must(t, err)
	if _, err = s.List(); err == nil {
		t.Fatal("store lock ignored")
	}
	g.close()
	d := fixture(t)
	must(t, os.WriteFile(filepath.Join(d, "vm.json"), []byte("{}"), 0600))
	if _, err = s.Clone(t.Context(), d, "vm"); err == nil || !strings.Contains(err.Error(), "vm.json") {
		t.Fatal(err)
	}
	if (Store{Root: d}).Init() == nil {
		t.Fatal("initialized over existing files")
	}
	if _, err = s.Create(t.Context(), d, "branch", "missing"); err == nil || !strings.Contains(err.Error(), "parent") {
		t.Fatal(err)
	}
	if _, err = s.Expand(t.Context(), fixture(t), "small", 512); err == nil || !strings.Contains(err.Error(), "exceed") {
		t.Fatal(err)
	}
	stage := filepath.Join(s.Root, work, "leftover")
	must(t, os.Mkdir(stage, 0700))
	if list, err := s.List(); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	if err = publish(stage, filepath.Join(s.Root, copies)); err == nil {
		t.Fatal("overwrote destination")
	}
}

// Opt in with an absolute path and an independently trusted SHA-256. Only
// temporary files created in this test are used for image operations.
func TestQEMUImgOffline(t *testing.T) {
	tool := Tool{Path: os.Getenv("REIMS_DISK_TEST_IMG"), SHA256: os.Getenv("REIMS_DISK_TEST_SHA256")}
	if tool.Path == "" && tool.SHA256 == "" {
		t.Skip("set REIMS_DISK_TEST_IMG and REIMS_DISK_TEST_SHA256")
	}
	ctx := t.Context()
	var g guards
	defer g.close()
	must(t, tool.pin(ctx, &g))
	run := func(args ...string) { t.Helper(); _, err := tool.run(ctx, args...); must(t, err) }
	source := t.TempDir()
	raw := filepath.Join(t.TempDir(), "synthetic.raw")
	data := make([]byte, 4<<20)
	copy(data[512:], "Reims-Linux")
	copy(data[len(data)-32:], "last sector")
	must(t, os.WriteFile(raw, data, 0600))
	run("convert", "-f", "raw", "-O", "qcow2", raw, filepath.Join(source, diskFile))
	must(t, os.WriteFile(filepath.Join(source, varsFile), []byte("vars-A"), 0600))
	original, err := inspect(ctx, source)
	must(t, err)
	s := Store{Root: filepath.Join(t.TempDir(), "disk store"), Tool: tool}
	must(t, os.Mkdir(s.Root, 0700))
	must(t, s.Init())
	t.Run("reject-real-backing-chain", func(t *testing.T) {
		overlay := t.TempDir()
		run("create", "-f", "qcow2", "-F", "qcow2", "-b", filepath.Join(source, diskFile), filepath.Join(overlay, diskFile))
		must(t, os.WriteFile(filepath.Join(overlay, varsFile), []byte("vars-B"), 0600))
		if _, err := s.Clone(ctx, overlay, "linked"); err == nil || !strings.Contains(err.Error(), "backing") {
			t.Fatalf("expected backing rejection: %v", err)
		}
		must(t, exactFiles(filepath.Join(s.Root, copies)))
	})
	// Keep the real header but truncate the tables so only the external
	// consistency check can catch the damage. Nothing should be published.
	broken := t.TempDir()
	disk, err := os.ReadFile(filepath.Join(source, diskFile))
	must(t, err)
	must(t, os.WriteFile(filepath.Join(broken, diskFile), disk[:65536], 0600))
	must(t, os.WriteFile(filepath.Join(broken, varsFile), []byte("vars"), 0600))
	if _, err = s.Create(ctx, broken, "bad", ""); err == nil || !strings.Contains(err.Error(), "qemu-img check") {
		t.Fatalf("expected qemu-img to reject truncated image, got %v", err)
	}
	must(t, exactFiles(filepath.Join(s.Root, work)))
	must(t, exactFiles(filepath.Join(s.Root, snapshots)))
	bad := s
	bad.Tool.SHA256 = strings.Repeat("0", 64)
	if _, err = bad.Clone(ctx, source, "wrong"); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatal(err)
	}
	first, err := s.Create(ctx, source, "base", "")
	must(t, err)
	clone, err := s.Clone(ctx, source, "new")
	must(t, err)
	if first.Pair != original || clone.Pair != original {
		t.Fatal("copy differs from source")
	}
	if _, err = s.Clone(ctx, source, "new"); err == nil {
		t.Fatal("overwrote clone")
	}
	if _, err = s.Create(ctx, source, "base", ""); err == nil {
		t.Fatal("overwrote snapshot")
	}
	must(t, os.WriteFile(filepath.Join(clone.Directory, varsFile), []byte("vars-B"), 0600))
	grown, err := s.Expand(ctx, clone.Directory, "larger", 8<<20)
	must(t, err)
	if grown.Size != 8<<20 || grown.Vars == original.Vars {
		t.Fatal("invalid expanded pair")
	}
	run("compare", "-f", "raw", "-F", "qcow2", raw, filepath.Join(grown.Directory, diskFile))
	second, err := s.CreateWithDescription(ctx, grown.Directory, "child", "base", "扩容后")
	must(t, err)
	list, err := s.List()
	must(t, err)
	if len(list) != 2 || list[0].Pair != original || list[1].Parent != "base" || list[1].Description != "扩容后" || list[1].Pair != grown.Pair {
		t.Fatal(list)
	}
	if err = s.Delete(ctx, "base"); err == nil || !strings.Contains(err.Error(), "child") {
		t.Fatal(err)
	}
	for name, want := range map[string]Pair{"base": original, "child": grown.Pair} {
		r, err := s.Restore(ctx, name, "restored-"+name)
		must(t, err)
		got, err := inspect(ctx, r.Directory)
		must(t, err)
		if got != want {
			t.Fatalf("wrong restored pair for %s", name)
		}
		if _, err = s.Restore(ctx, name, "new"); err == nil {
			t.Fatal("restored over existing output")
		}
	}
	vars := filepath.Join(second.Directory, varsFile)
	must(t, os.Chmod(vars, 0400))
	deleteErr := s.Delete(ctx, "child")
	must(t, os.Chmod(vars, 0600))
	if deleteErr == nil {
		t.Fatal("deleted read-only snapshot")
	}
	list, err = s.List()
	must(t, err)
	if len(list) != 2 {
		t.Fatal("unlisted read-only snapshot")
	}
	busy, err := os.Open(vars)
	must(t, err)
	if s.Delete(ctx, "child") == nil {
		t.Fatal("deleted busy snapshot")
	}
	must(t, busy.Close())
	for _, file := range []string{varsFile, diskFile, manifest} {
		path := filepath.Join(second.Directory, file)
		b, err := os.ReadFile(path)
		must(t, err)
		b[len(b)-1] ^= 1
		must(t, os.WriteFile(path, b, 0600))
		if _, err = s.Restore(ctx, "child", "broken"); err == nil {
			t.Fatal("restored corrupted", file)
		}
		if s.Delete(ctx, "child") == nil {
			t.Fatal("deleted corrupted", file)
		}
		b[len(b)-1] ^= 1
		must(t, os.WriteFile(path, b, 0600))
	}
	must(t, s.Delete(ctx, "child"))
	must(t, s.Delete(ctx, "base"))
	must(t, exactFiles(filepath.Join(s.Root, work)))
	must(t, exactFiles(filepath.Join(s.Root, snapshots)))
	must(t, exactFiles(filepath.Join(s.Root, copies), "new", "larger", "restored-base", "restored-child"))
	for _, prefix := range []string{"delete-", "pending-"} {
		t.Run("recover-"+prefix+"snapshot", func(t *testing.T) {
			// Simulate interruption immediately after unlisting or before publication.
			store := Store{Root: t.TempDir(), Tool: tool}
			must(t, store.Init())
			snap, err := store.Create(ctx, source, "base", "")
			must(t, err)
			job, err := os.MkdirTemp(filepath.Join(store.Root, work), prefix)
			must(t, err)
			dir := job
			if prefix == "delete-" {
				dir = filepath.Join(job, "base")
			} else {
				must(t, os.Remove(job)) // empty placeholder for the staged directory
			}
			must(t, publish(snap.Directory, dir))
			jobName := filepath.Base(job)
			if _, err = store.Recover(ctx, jobName, "other", "wrong"); err == nil {
				t.Fatal("recovered with incorrect name")
			}
			got, err := store.Recover(ctx, jobName, "base", "rescued")
			must(t, err)
			if got.Pair != original {
				t.Fatal("recovered pair differs")
			}
			must(t, exactFiles(dir, diskFile, varsFile, manifest))
			must(t, exactFiles(filepath.Join(store.Root, snapshots)))
			if _, err = store.Recover(ctx, jobName, "base", "rescued"); err == nil {
				t.Fatal("overwrote rescued copy")
			}
			vars := filepath.Join(dir, varsFile)
			must(t, os.WriteFile(vars, []byte("vars-X"), 0600))
			if _, err = store.Recover(ctx, jobName, "base", "changed"); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
				t.Fatalf("corrupted recovery: %v", err)
			}
			must(t, os.Remove(vars))
			if _, err = store.Recover(ctx, jobName, "base", "missing"); err == nil {
				t.Fatal("recovered incomplete job")
			}
			must(t, exactFiles(filepath.Join(store.Root, copies), "rescued"))
		})
	}
	after, err := inspect(ctx, source)
	must(t, err)
	if after != original {
		t.Fatal("source changed")
	}
}
