package disk

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	diskFile = "disk.qcow2"
	varsFile = "vars.fd"
	maxSize  = 1 << 50
)

var hashRE = regexp.MustCompile("^[a-f0-9]{64}$")

// Reject indirect I/O before QEMU sees any bytes. Accept a single clean
// QCOW2 v2/v3 layer with only the optional feature-name table.
func header(f *handle) (int64, error) {
	b := make([]byte, 104)
	if _, err := f.ReadAt(b, 0); err != nil {
		return 0, fmt.Errorf("short qcow2 header: %w", err)
	}
	u32, u64 := binary.BigEndian.Uint32, binary.BigEndian.Uint64
	ver, bits, size := u32(b[4:]), u32(b[20:]), u64(b[24:])
	if string(b[:4]) != "QFI\xfb" || (ver != 2 && ver != 3) || bits < 9 || bits > 21 || size == 0 || size > maxSize || size%512 != 0 {
		return 0, fmt.Errorf("invalid qcow2 geometry or version")
	}
	if u64(b[8:]) != 0 || u32(b[16:]) != 0 || u32(b[32:]) != 0 || u32(b[60:]) != 0 || u64(b[64:]) != 0 {
		return 0, fmt.Errorf("backing chains, encryption and internal snapshots are unsupported")
	}
	pos := uint32(72)
	if ver == 3 {
		pos = u32(b[100:])
		if u64(b[72:]) != 0 || u64(b[80:])&^uint64(1) != 0 || u64(b[88:]) != 0 || (pos != 104 && pos != 112) {
			return 0, fmt.Errorf("dirty, corrupt, external data or unsupported qcow2 features")
		}
	}
	for pos+8 <= 1<<bits {
		if _, err := f.ReadAt(b[:8], int64(pos)); err != nil {
			return 0, err
		}
		typ, n := u32(b), u32(b[4:])
		if typ == 0 && n == 0 {
			return int64(size), nil
		}
		if typ != 0x6803f857 || n > 1<<bits {
			return 0, fmt.Errorf("unsafe qcow2 extension %x", typ)
		}
		pos += 8 + (n+7)&^7
	}
	return 0, fmt.Errorf("invalid qcow2 extensions")
}

func transfer(ctx context.Context, dst io.Writer, f *handle) (string, error) {
	h := sha256.New()
	if dst == nil {
		dst = io.Discard
	}
	buf := make([]byte, 256<<10)
	r := io.NewSectionReader(f, 0, 1<<62)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := r.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			if _, e := dst.Write(buf[:n]); e != nil {
				return "", e
			}
		}
		if err == io.EOF {
			return fmt.Sprintf("%x", h.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
	}
}

func copyFile(ctx context.Context, from *handle, to string) (string, error) {
	dst, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	hash, err := transfer(ctx, dst, from)
	if err == nil {
		err = dst.Sync()
	}
	if e := dst.Close(); err == nil {
		err = e
	}
	return hash, err
}

type Tool struct {
	Path   string
	SHA256 string
}

func (t Tool) pin(ctx context.Context, g *guards) error {
	if filepath.Clean(t.Path) != filepath.FromSlash(t.Path) || !strings.EqualFold(filepath.Base(t.Path), "qemu-img.exe") || !hashRE.MatchString(strings.ToLower(t.SHA256)) {
		return fmt.Errorf("absolute qemu-img.exe path and SHA-256 required")
	}
	if _, err := g.dir(filepath.Dir(t.Path)); err != nil {
		return err
	}
	f, err := g.hold(t.Path, sharedRead)
	if err != nil {
		return err
	}
	h, err := transfer(ctx, nil, f)
	if err != nil {
		return err
	}
	if !strings.EqualFold(h, t.SHA256) {
		return fmt.Errorf("qemu-img SHA-256 mismatch")
	}
	return nil
}

// Only unpublished private copies are ever passed to the external program.
func (t Tool) run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, t.Path, args...)
	cmd.Dir = filepath.Dir(t.Path)
	out, err := cmd.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("qemu-img %s: %w: %.1024s", args[0], err, e.Stderr)
		}
		return nil, err
	}
	return out, nil
}

func (t Tool) check(ctx context.Context, path string) error {
	out, err := t.run(ctx, "check", "--output=json", "-f", "qcow2", path)
	if err != nil {
		return err
	}
	var report struct {
		Format      string `json:"format"`
		Errors      *int   `json:"check-errors"`
		Leaks       int    `json:"leaks"`
		Corruptions int    `json:"corruptions"`
	}
	if json.Unmarshal(out, &report) != nil || report.Format != "qcow2" || report.Errors == nil || *report.Errors != 0 || report.Leaks != 0 || report.Corruptions != 0 {
		return fmt.Errorf("qemu-img check did not confirm a clean qcow2")
	}
	return nil
}
