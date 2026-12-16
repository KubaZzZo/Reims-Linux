package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"reims-linux/internal/guesttools"
)

func receive() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	ctx := context.Background()
	if os.Geteuid() == 0 || sessionEnv(ctx) != nil {
		return os.ErrPermission
	}
	allowed := func() bool {
		return permitted(filepath.Join(home, ".local/lib/reims-guest/allow-drop")) && unlocked(ctx)
	}
	sum, err := saveDrop(filepath.Join(home, "Reims-Inbox"), os.Stdin, allowed)
	if err == nil {
		fmt.Println(sum)
	}
	return err
}

func saveDrop(dir string, in io.Reader, allowed func() bool) (string, error) {
	if !allowed() {
		return "", os.ErrPermission
	}
	r := bufio.NewReader(in)
	header, err := r.ReadSlice('\n')
	var meta guesttools.Drop
	if err != nil || json.Unmarshal(header, &meta) != nil || !meta.Valid() {
		return "", errors.New("invalid file header")
	}
	if err = os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return "", errors.New("expected a private inbox directory")
	}
	f, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	hash := sha256.New()
	_, err = io.CopyN(io.MultiWriter(f, hash), r, meta.Size)
	closed := f.Close()
	if err != nil {
		return "", err
	}
	if closed != nil {
		return "", closed
	}
	if _, err = r.ReadByte(); err != io.EOF || fmt.Sprintf("%x", hash.Sum(nil)) != meta.SHA256 {
		return "", errors.New("file size or checksum mismatch")
	}
	if !allowed() {
		return "", os.ErrPermission
	}
	// Atomic publication without replacing an existing file, including a symlink.
	if err = os.Link(f.Name(), filepath.Join(dir, meta.Name)); err != nil {
		return "", err
	}
	return meta.SHA256, nil
}
