// Package disk manages private, detached copies on local Windows storage.
// Keep the store and the pinned tool directory under trusted, private ACLs.
package disk

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

type handle struct {
	*os.File
	id string
}

const (
	exclusive = iota
	sharedRead
	directory
	disposable
)

var kernel = syscall.NewLazyDLL("kernel32.dll")

// A zero share mask excludes both existing and future data handles. The OS
// releases the lease on process exit. Directory guards forbid renames.
func open(path string, mode int) (*handle, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	access, share, flags := uint32(syscall.GENERIC_READ), uint32(0), uint32(syscall.FILE_FLAG_OPEN_REPARSE_POINT)
	switch mode {
	case directory:
		access = 0
		flags |= syscall.FILE_FLAG_BACKUP_SEMANTICS
		share = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE
	case sharedRead:
		share = syscall.FILE_SHARE_READ
	case disposable:
		access |= 0x10000 // DELETE
	}
	h, err := syscall.CreateFile(p, access, share, nil, syscall.OPEN_EXISTING, flags, 0)
	if err != nil {
		return nil, &os.PathError{Op: "lock", Path: path, Err: err}
	}
	var info syscall.ByHandleFileInformation
	err = syscall.GetFileInformationByHandle(h, &info)
	attr := info.FileAttributes
	if err != nil || attr&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (attr&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != (mode == directory) || (mode != directory && info.NumberOfLinks != 1) {
		syscall.CloseHandle(h)
		return nil, fmt.Errorf("unsafe file type, reparse point or link count: %s", path)
	}
	if mode == disposable && attr&syscall.FILE_ATTRIBUTE_READONLY != 0 {
		syscall.CloseHandle(h)
		return nil, fmt.Errorf("refusing to delete read-only file %s", path)
	}
	return &handle{os.NewFile(uintptr(h), path), fmt.Sprintf("%08x%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)}, nil
}

// Mark precisely the verified open file. Never close then unlink by pathname.
func (f *handle) discard() error {
	flag := uint32(1)
	ok, _, err := kernel.NewProc("SetFileInformationByHandle").Call(f.Fd(), 4, uintptr(unsafe.Pointer(&flag)), 4)
	if ok == 0 {
		return fmt.Errorf("delete %s: %w", f.Name(), err)
	}
	return nil
}

type guards []*handle

func (g *guards) close() {
	for _, f := range *g {
		f.Close()
	}
	*g = nil
}

func (g *guards) hold(path string, mode int) (*handle, error) {
	f, err := open(path, mode)
	if err == nil {
		*g = append(*g, f)
	}
	return f, err
}

// Only canonical local drive paths. Walk from the root and retain each
// non-reparse directory handle until the operation finishes.
func (g *guards) dir(path string) (*handle, error) {
	path = filepath.FromSlash(path)
	if !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 || filepath.Clean(path) != path || strings.ContainsAny(path[2:], ":\x00") || len(path) <= 3 {
		return nil, fmt.Errorf("expected clean absolute local directory: %q", path)
	}
	root := path[:3]
	p, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return nil, err
	}
	kind, _, _ := kernel.NewProc("GetDriveTypeW").Call(uintptr(unsafe.Pointer(p)))
	if kind != 3 {
		return nil, errors.New("local fixed drive required")
	}
	var f *handle
	for _, part := range strings.Split(path[3:], "\\") {
		if !filepath.IsLocal(part) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return nil, fmt.Errorf("unsafe path component %q", part)
		}
		root = filepath.Join(root, part)
		f, err = g.hold(root, directory)
		if err != nil {
			return nil, err
		}
	}
	return f, nil
}

// Publish a completely initialized directory without replacing anything.
func publish(from, to string) error {
	src, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	dst, err := syscall.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return syscall.MoveFile(src, dst)
}

func exactFiles(dir string, names ...string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	remaining := make(map[string]bool)
	for _, name := range names {
		remaining[name] = true
	}
	for _, entry := range entries {
		if !remaining[entry.Name()] {
			return fmt.Errorf("unexpected entry %s in detached copy %s", entry.Name(), dir)
		}
		delete(remaining, entry.Name())
	}
	if len(remaining) > 0 {
		return fmt.Errorf("incomplete detached copy in %s", dir)
	}
	return nil
}
