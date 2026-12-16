package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"reims-linux/internal/guesttools"
)

func send(ctx context.Context, args []string, path string) error {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 1<<30 {
		return errors.New("select one regular file up to 1 GiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return errors.New("source changed")
	}
	hash := sha256.New()
	if _, err = io.CopyN(hash, f, st.Size()); err != nil {
		return err
	}
	meta := guesttools.Drop{Name: filepath.Base(path), Size: st.Size(), SHA256: fmt.Sprintf("%x", hash.Sum(nil))}
	if !meta.Valid() {
		return errors.New("invalid or hidden file name")
	}
	header, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", append(args, agent+" receive")...)
	cmd.Stdin = io.MultiReader(bytes.NewReader(append(header, '\n')), io.NewSectionReader(f, 0, meta.Size))
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil || string(out) != meta.SHA256+"\n" {
		return errors.New("transfer unconfirmed, check Guest Tools 0.3.0, allow-drop and ~/Reims-Inbox")
	}
	fmt.Printf("~/Reims-Inbox/%s (%d bytes)\n", meta.Name, meta.Size)
	return nil
}
