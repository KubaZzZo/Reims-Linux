package disk

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const (
	marker    = ".reims-disk-v1"
	snapshots = "snapshots"
	copies    = "copies"
	work      = "work"
	manifest  = "snapshot.json"
)

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func valid(name string) bool { return nameRE.MatchString(name) && filepath.IsLocal(name) }

type Store struct {
	Root string
	Tool Tool
}

type Snapshot struct {
	Name    string    `json:"name"`
	Parent  string    `json:"parent,omitempty"`
	Created time.Time `json:"created"`
	Pair
}

type record struct {
	manifestFile *handle // Set only while loaded, never serialized.
	Snapshot
	StoreID string `json:"storeID"`
	DirID   string `json:"dirID"`
	DiskID  string `json:"diskID"`
	VarsID  string `json:"varsID"`
}

// Canonical encoding plus checksum detects accidental edits to the metadata,
// including a changed parent. The store's ACL is the trust boundary.
func (r record) encode() ([]byte, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		Record record `json:"record"`
		Digest string `json:"sha256"`
	}{r, fmt.Sprintf("%x", sha256.Sum256(b))})
}

func writeNew(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}

// Init requires a dedicated, existing empty directory. Write the lock file
// last so interrupted initialization can never yield a usable partial store.
func (s Store) Init() error {
	var g guards
	defer g.close()
	root, err := g.dir(s.Root)
	if err != nil {
		return err
	}
	if err = exactFiles(s.Root); err != nil {
		return err
	}
	for _, sub := range []string{snapshots, copies, work} {
		if err = os.Mkdir(filepath.Join(s.Root, sub), 0700); err != nil {
			return err
		}
	}
	return writeNew(filepath.Join(s.Root, marker), []byte(root.id))
}

func (s Store) lock(g *guards) (string, error) {
	root, err := g.dir(s.Root)
	if err != nil {
		return "", err
	}
	if err = exactFiles(s.Root, marker, snapshots, copies, work); err != nil {
		return "", err
	}
	f, err := g.hold(filepath.Join(s.Root, marker), exclusive)
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(f, 64))
	if err != nil || string(data) != root.id {
		return "", fmt.Errorf("unrecognized or relocated store")
	}
	for _, sub := range []string{snapshots, copies, work} {
		if _, err = g.hold(filepath.Join(s.Root, sub), directory); err != nil {
			return "", err
		}
	}
	return root.id, nil
}

func load(g *guards, dir, name, storeID string, mode int) (record, error) {
	var r record
	d, err := g.hold(dir, directory)
	if err != nil {
		return r, err
	}
	if err = exactFiles(dir, manifest, diskFile, varsFile); err != nil {
		return r, err
	}
	f, err := g.hold(filepath.Join(dir, manifest), mode)
	if err != nil {
		return r, err
	}
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return r, err
	}
	var doc struct {
		Record record `json:"record"`
	}
	if len(b) > 4096 || json.Unmarshal(b, &doc) != nil {
		return r, fmt.Errorf("invalid snapshot %q", name)
	}
	r = doc.Record
	r.manifestFile = f
	canonical, err := r.encode()
	if err != nil || !bytes.Equal(canonical, b) || r.Name != name || r.StoreID != storeID || r.DirID != d.id || r.Created.IsZero() || !hashRE.MatchString(r.Disk) || !hashRE.MatchString(r.Vars) {
		return r, fmt.Errorf("invalid snapshot metadata or identity: %q", name)
	}
	return r, nil
}

func (r record) files(g *guards, dir string, mode int) (pairFiles, error) {
	p, err := g.pair(dir, mode)
	if err == nil && (p.disk.id != r.DiskID || p.vars.id != r.VarsID || p.size != r.Size) {
		err = fmt.Errorf("snapshot files replaced: %q", r.Name)
	}
	return p, err
}

type Node struct {
	Snapshot
	Children []*Node `json:"children"`
}

// Return deterministic sibling order. Every node must be reachable from a
// root, so cycles and missing parents cannot silently hide a descendant.
func Tree(list []Snapshot) ([]*Node, error) {
	nodes := make(map[string]*Node, len(list))
	roots := make([]*Node, 0)
	for _, s := range list {
		if !valid(s.Name) || nodes[s.Name] != nil {
			return nil, fmt.Errorf("invalid or duplicate snapshot name %q", s.Name)
		}
		nodes[s.Name] = &Node{s, []*Node{}}
	}
	for _, s := range list {
		n := nodes[s.Name]
		if s.Parent == "" {
			roots = append(roots, n)
			continue
		}
		p := nodes[s.Parent]
		if p == nil {
			return nil, fmt.Errorf("missing parent %q", s.Parent)
		}
		p.Children = append(p.Children, n)
	}
	queue := append([]*Node(nil), roots...)
	for i := 0; i < len(queue); i++ {
		queue = append(queue, queue[i].Children...)
	}
	if len(queue) != len(list) {
		return nil, fmt.Errorf("snapshot parent cycle")
	}
	return roots, nil
}

func (s Store) index(id string) ([]Snapshot, error) {
	base := filepath.Join(s.Root, snapshots)
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil, err
	}
	list := make([]Snapshot, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if !valid(name) {
			return nil, fmt.Errorf("unexpected snapshot entry %q", name)
		}
		dir := filepath.Join(base, name)
		var g guards
		r, err := load(&g, dir, name, id, exclusive)
		if err == nil {
			_, err = r.files(&g, dir, exclusive)
		}
		g.close()
		if err != nil {
			return nil, err
		}
		list = append(list, r.Snapshot)
	}
	_, err = Tree(list)
	return list, err
}

func (s Store) List() ([]Snapshot, error) {
	var g guards
	defer g.close()
	id, err := s.lock(&g)
	if err != nil {
		return nil, err
	}
	return s.index(id)
}
