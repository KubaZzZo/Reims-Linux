package disk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type Result struct {
	Directory string `json:"directory"`
	Pair
}

type operation struct {
	source, name, parent, restore, job string
	description                        string
	snapshot                           bool
	grow                               int64
}

func (s Store) Create(ctx context.Context, source, name, parent string) (Result, error) {
	return s.CreateWithDescription(ctx, source, name, parent, "")
}

func (s Store) CreateWithDescription(ctx context.Context, source, name, parent, description string) (Result, error) {
	if err := validateDescription(description); err != nil {
		return Result{}, err
	}
	return s.copy(ctx, operation{source: source, name: name, parent: parent, description: description, snapshot: true})
}
func (s Store) Clone(ctx context.Context, source, name string) (Result, error) {
	return s.copy(ctx, operation{source: source, name: name})
}
func (s Store) Expand(ctx context.Context, source, name string, size int64) (Result, error) {
	if size <= 0 || size > maxSize || size%512 != 0 {
		return Result{}, fmt.Errorf("invalid target size in bytes")
	}
	return s.copy(ctx, operation{source: source, name: name, grow: size})
}
func (s Store) Restore(ctx context.Context, name, to string) (Result, error) {
	if !valid(name) {
		return Result{}, fmt.Errorf("invalid snapshot name %q", name)
	}
	return s.copy(ctx, operation{restore: name, name: to})
}

var jobRE = regexp.MustCompile(`^(delete|pending)-[0-9]{1,10}$`)

// Recover exports a complete snapshot left in work by an interrupted operation.
// Never promote an orphan into the index or reclaim the original evidence.
func (s Store) Recover(ctx context.Context, job, name, to string) (Result, error) {
	if !jobRE.MatchString(job) || !valid(name) {
		return Result{}, fmt.Errorf("invalid recovery job or snapshot name")
	}
	return s.copy(ctx, operation{restore: name, name: to, job: job})
}

func (s Store) source(g *guards, id string, op operation) (pairFiles, Pair, error) {
	if op.restore != "" {
		dir := filepath.Join(s.Root, snapshots, op.restore)
		if op.job != "" {
			dir = filepath.Join(s.Root, work, op.job)
			if strings.HasPrefix(op.job, "delete-") {
				if _, err := g.hold(dir, directory); err != nil {
					return pairFiles{}, Pair{}, err
				}
				if err := exactFiles(dir, op.restore); err != nil {
					return pairFiles{}, Pair{}, err
				}
				dir = filepath.Join(dir, op.restore)
			}
		}
		r, err := load(g, dir, op.restore, id, exclusive)
		if err != nil {
			return pairFiles{}, Pair{}, err
		}
		files, err := r.files(g, dir, exclusive)
		return files, r.Pair, err
	}
	if _, err := g.dir(op.source); err != nil {
		return pairFiles{}, Pair{}, err
	}
	if err := exactFiles(op.source, diskFile, varsFile); err != nil {
		return pairFiles{}, Pair{}, err
	}
	p, err := g.pair(op.source, exclusive)
	return p, Pair{}, err
}

func (s Store) copy(ctx context.Context, op operation) (result Result, err error) {
	if !valid(op.name) {
		return result, fmt.Errorf("invalid destination name %q", op.name)
	}
	var g guards
	defer g.close()
	id, err := s.lock(&g)
	if err != nil {
		return result, err
	}
	sub := copies
	if op.snapshot {
		sub = snapshots
		list, e := s.index(ctx, id, false)
		if e != nil {
			return result, e
		}
		if op.parent != "" && !slices.ContainsFunc(list, func(n Snapshot) bool { return n.Name == op.parent }) {
			return result, fmt.Errorf("unknown parent %q", op.parent)
		}
	}
	dest := filepath.Join(s.Root, sub, op.name)
	if _, e := os.Lstat(dest); !errors.Is(e, os.ErrNotExist) {
		if e != nil {
			return result, e
		}
		return result, fmt.Errorf("destination exists: %s", dest)
	}
	src, expected, err := s.source(&g, id, op)
	if err != nil {
		return result, err
	}
	if op.grow != 0 && op.grow <= src.size {
		return result, fmt.Errorf("target must exceed %d bytes", src.size)
	}
	if err = s.Tool.pin(ctx, &g); err != nil {
		return result, err
	}
	stage, err := os.MkdirTemp(filepath.Join(s.Root, work), "pending-")
	if err != nil {
		return result, err
	}
	var staging guards
	d, err := staging.hold(stage, directory)
	if err != nil {
		return result, err
	}
	defer func() {
		staging.close()
		if err != nil {
			err = errors.Join(err, cleanup(stage, d.id))
		}
	}()
	pair, err := src.capture(ctx, stage)
	if err != nil {
		return result, err
	}
	if op.restore != "" && pair != expected {
		return result, fmt.Errorf("snapshot QCOW2/VARS digest mismatch")
	}
	pair, err = s.Tool.validate(ctx, stage, pair, op.grow)
	if err != nil {
		return result, err
	}
	names := []string{diskFile, varsFile}
	if op.snapshot {
		p, e := staging.pair(stage, exclusive)
		if e != nil {
			return result, e
		}
		r := record{
			Snapshot: Snapshot{Name: op.name, Parent: op.parent, Description: op.description, Created: time.Now().UTC(), Pair: pair},
			StoreID:  id, DirID: d.id, DiskID: p.disk.id, VarsID: p.vars.id,
		}
		b, e := r.encode()
		if e != nil {
			return result, e
		}
		if e = writeNew(filepath.Join(stage, manifest), b); e != nil {
			return result, e
		}
		names = append(names, manifest)
	}
	if err = exactFiles(stage, names...); err != nil {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	staging.close()
	if err = publish(stage, dest); err != nil {
		return result, fmt.Errorf("publish %s: %w", dest, err)
	}
	return Result{dest, pair}, nil
}

// Only clean our own unpublished directory. Don't recurse into unexpected entries.
func cleanup(dir, id string) error {
	var g guards
	defer g.close()
	d, err := g.hold(dir, directory)
	if err != nil {
		return err
	}
	if d.id != id {
		return fmt.Errorf("staging directory replaced: %s", dir)
	}
	for _, name := range []string{diskFile, varsFile, manifest} {
		f, e := g.hold(filepath.Join(dir, name), disposable)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return e
		}
		if e = f.discard(); e != nil {
			return e
		}
	}
	g.close()
	return os.Remove(dir)
}

func verifyDelete(ctx context.Context, dir, name, id string, remove bool) error {
	var g guards
	defer g.close()
	r, err := load(&g, dir, name, id, disposable)
	if err != nil {
		return err
	}
	p, err := r.files(&g, dir, disposable)
	if err != nil {
		return err
	}
	actual, err := p.capture(ctx, "")
	if err != nil {
		return err
	}
	if actual != r.Pair {
		return fmt.Errorf("refusing to delete damaged snapshot %q", name)
	}
	if remove {
		for _, f := range []*handle{p.disk, p.vars, r.manifestFile} {
			if err = f.discard(); err != nil {
				return err
			}
		}
		g.close()
		return os.Remove(dir)
	}
	return nil
}

// Delete moves a verified leaf out of the index before reclaiming files. A
// crash during reclamation cannot leave a half-deleted published snapshot.
func (s Store) Delete(ctx context.Context, name string) error {
	if !valid(name) {
		return fmt.Errorf("invalid snapshot name %q", name)
	}
	var g guards
	defer g.close()
	id, err := s.lock(&g)
	if err != nil {
		return err
	}
	list, err := s.index(ctx, id, false)
	if err != nil {
		return err
	}
	for _, n := range list {
		if n.Parent == name {
			return fmt.Errorf("snapshot has child %q", n.Name)
		}
	}
	dir := filepath.Join(s.Root, snapshots, name)
	if err = verifyDelete(ctx, dir, name, id, false); err != nil {
		return err
	}
	trash, err := os.MkdirTemp(filepath.Join(s.Root, work), "delete-")
	if err != nil {
		return err
	}
	target := filepath.Join(trash, name)
	if err = ctx.Err(); err == nil {
		err = publish(dir, target)
	}
	if err != nil {
		return errors.Join(err, os.Remove(trash))
	}
	if err = verifyDelete(ctx, target, name, id, true); err == nil {
		err = os.Remove(trash)
	}
	if err != nil {
		return fmt.Errorf("snapshot unlisted, cleanup incomplete in %s: %w", trash, err)
	}
	return nil
}
