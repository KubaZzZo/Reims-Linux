package share

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// Folder is an explicit grant. The zero value of Writable means read-only.
type Folder struct {
	Name, Path string
	Writable   bool
}

type chain []*os.File

func (c chain) last() *os.File { return c[len(c)-1] }
func (c chain) close() {
	for _, f := range slices.Backward(c) {
		f.Close()
	}
}

// Keep every ancestor open until the operation (or the grant) ends.
func walk(base *os.File, parts []string) (chain, error) {
	var c chain
	for _, part := range parts {
		if !component(part) {
			c.close()
			return nil, denied
		}
		next, err := child(base, part, readAttributes|traverse, fileOpen, directory, shareRW)
		if err != nil {
			c.close()
			return nil, err
		}
		c = append(c, next)
		base = next
	}
	return c, nil
}

var driveType = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDriveTypeW")

func pin(path string) (chain, error) {
	path = strings.TrimSuffix(filepath.FromSlash(path), `\`)
	if len(path) < 4 || path[1:3] != `:\` || !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz", rune(path[0])) {
		return nil, denied
	}
	drive, _ := syscall.UTF16PtrFromString(path[:3])
	if typ, _, _ := driveType.Call(uintptr(unsafe.Pointer(drive))); typ != 3 {
		return nil, denied
	} // DRIVE_FIXED
	h, err := syscall.CreateFile(drive, readAttributes|traverse, shareRW, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	root := os.NewFile(uintptr(h), path[:3])
	defer root.Close()
	if _, err = info(root); err != nil {
		return nil, err
	}
	return walk(root, strings.Split(path[3:], `\`))
}

// Compare file identities, including ancestors, so 8.3 aliases cannot turn
// a read-only subtree into part of a writable export.
type identity struct{ volume, high, low uint32 }

func identities(c chain) ([]identity, error) {
	var ids []identity
	for _, f := range c {
		i, err := info(f)
		if err != nil {
			return nil, err
		}
		ids = append(ids, identity{i.VolumeSerialNumber, i.FileIndexHigh, i.FileIndexLow})
	}
	return ids, nil
}

type grant struct {
	root     chain
	writable bool
	commit   sync.RWMutex // exclude rename during local snapshots, never network I/O
}
type exports map[string]*grant

func (e exports) close() {
	for _, g := range e {
		g.root.close()
	}
}
func authorize(folders []Folder, private chain) (exports, error) {
	if len(folders) == 0 {
		return nil, errors.New("no folders selected")
	}
	ids, err := identities(private)
	if err != nil {
		return nil, err
	}
	reserved := [][]identity{ids}
	e := exports{}
	for _, folder := range folders {
		if !component(folder.Name) {
			e.close()
			return nil, errors.New("invalid share name")
		}
		for name := range e {
			if strings.EqualFold(name, folder.Name) {
				e.close()
				return nil, errors.New("duplicate share name")
			}
		}
		root, err := pin(folder.Path)
		if err != nil {
			e.close()
			return nil, fmt.Errorf("open %q: %w", folder.Name, err)
		}
		e[folder.Name] = &grant{root: root, writable: folder.Writable}
		ids, err := identities(root)
		if err != nil {
			e.close()
			return nil, err
		}
		for _, other := range reserved {
			if slices.Contains(other, ids[len(ids)-1]) || slices.Contains(ids, other[len(other)-1]) {
				e.close()
				return nil, errors.New("overlapping shared or private directories")
			}
		}
		reserved = append(reserved, ids)
	}
	return e, nil
}

// Check an existing destination without following it. The actual commit is
// always a single relative rename. No partially received data is published.
func destination(parent *os.File, name string) (bool, error) {
	f, err := child(parent, name, readAttributes, fileOpen, 0, shareRW)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, err
	}
	if !st.Mode().IsRegular() {
		return false, conflict
	}
	return true, nil
}

func (g *grant) upload(parent *os.File, name string, src io.Reader, replace bool) (bool, error) {
	exists, err := destination(parent, name)
	if err != nil {
		return false, err
	}
	if exists && !replace {
		return false, os.ErrExist
	}
	f, err := child(parent, staging+rand.Text(), syscall.GENERIC_WRITE|readAttributes|deleteAccess, fileCreate, 0, 0)
	if err != nil {
		return false, err
	}
	committed := false
	defer func() {
		if !committed {
			remove(f)
			f.Close()
		}
	}()
	if _, err = io.Copy(f, src); err != nil {
		return false, err
	}
	if err = f.Sync(); err != nil {
		return false, err
	}
	g.commit.Lock()
	defer g.commit.Unlock()
	if err = rename(f, parent, name, exists && replace); err != nil {
		return false, err
	}
	committed = true
	f.Close() // Release the exclusive staging handle before allowing the next GET.
	return exists, nil
}
