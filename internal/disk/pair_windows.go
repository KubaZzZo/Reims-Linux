package disk

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
)

// A Pair describes the two files from one offline capture.
type Pair struct {
	Size int64  `json:"virtualBytes"`
	Disk string `json:"diskSHA256"`
	Vars string `json:"varsSHA256"`
}

type pairFiles struct {
	disk, vars *handle
	size       int64
}

// Acquire both leases before reading either file and retain them through commit.
func (g *guards) pair(dir string, mode int) (pairFiles, error) {
	var p pairFiles
	var err error
	p.disk, err = g.hold(filepath.Join(dir, diskFile), mode)
	if err != nil {
		return p, err
	}
	p.vars, err = g.hold(filepath.Join(dir, varsFile), mode)
	if err != nil {
		return p, err
	}
	info, err := p.vars.Stat()
	if err != nil {
		return p, err
	}
	if info.Size() == 0 {
		return p, fmt.Errorf("empty UEFI VARS")
	}
	p.size, err = header(p.disk)
	return p, err
}

// With no destination this verifies an existing pair without writing it.
func (p pairFiles) capture(ctx context.Context, dst string) (Pair, error) {
	copyOne := func(f *handle) (string, error) {
		if dst == "" {
			return transfer(ctx, nil, f)
		}
		return copyFile(ctx, f, filepath.Join(dst, filepath.Base(f.Name())))
	}
	result := Pair{Size: p.size}
	var err error
	result.Disk, err = copyOne(p.disk)
	if err == nil {
		result.Vars, err = copyOne(p.vars)
	}
	return result, err
}

func inspect(ctx context.Context, dir string) (Pair, error) {
	var g guards
	defer g.close()
	p, err := g.pair(dir, exclusive)
	if err != nil {
		return Pair{}, err
	}
	return p.capture(ctx, "")
}

// qemu-img runs only against a verified private staging directory. Check both
// before and after a resize. Never pass a shrink option or a relative size.
func (t Tool) validate(ctx context.Context, dir string, want Pair, grow int64) (Pair, error) {
	got, err := inspect(ctx, dir)
	if err != nil {
		return Pair{}, err
	}
	if got != want {
		return Pair{}, fmt.Errorf("staged QCOW2/VARS digest mismatch")
	}
	path := filepath.Join(dir, diskFile)
	if err = t.check(ctx, path); err != nil {
		return Pair{}, err
	}
	if grow == 0 {
		return got, nil
	}
	if grow <= want.Size || grow > maxSize || grow%512 != 0 {
		return Pair{}, fmt.Errorf("invalid expansion target")
	}
	if _, err = t.run(ctx, "resize", "-q", "-f", "qcow2", path, strconv.FormatInt(grow, 10)); err != nil {
		return Pair{}, err
	}
	got, err = inspect(ctx, dir)
	if err != nil {
		return Pair{}, err
	}
	if got.Size != grow || got.Vars != want.Vars {
		return Pair{}, fmt.Errorf("unexpected expanded size or changed VARS")
	}
	if err = t.check(ctx, path); err != nil {
		return Pair{}, err
	}
	return got, nil
}
