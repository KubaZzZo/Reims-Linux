package share

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func (c *Client) webdavArgs() []string {
	return []string{"--config", os.DevNull, "--webdav-vendor", "other", "--webdav-url", c.base,
		"--ca-cert", filepath.Join(c.keys, "host.crt"), "--client-cert", filepath.Join(c.keys, "guest.crt"), "--client-key", filepath.Join(c.keys, "guest.key")}
}

// CheckMountPoint validates a target before automatic login attempts contact a host.
func CheckMountPoint(target string) error {
	if !filepath.IsAbs(target) {
		return errors.New("absolute mount point required")
	}
	st, err := os.Lstat(target)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return errors.New("mount point must be a directory")
	}
	files, err := os.ReadDir(target)
	if err != nil {
		return err
	}
	if len(files) != 0 {
		return errors.New("mount point must be empty")
	}
	return nil
}

// Mount one grant at a time so FUSE can enforce read-only mode locally too.
func (c *Client) mountArgs(ctx context.Context, name, target string) ([]string, string, error) {
	if err := CheckMountPoint(target); err != nil {
		return nil, "", err
	}
	entries, err := c.List(ctx, "")
	if err != nil {
		return nil, "", err
	}
	for _, entry := range entries {
		if entry.Path != name || !entry.Directory {
			continue
		}
		// Some rclone FUSE backends ignore --option. Keep regular files
		// non-executable independently of the requested mount restriction.
		args := append(c.webdavArgs(), "mount", ":webdav:"+name, target, "--umask", "077",
			"--file-perms", "0600", "--dir-perms", "0700", "--dir-cache-time", "5s", "--option", "noexec")
		if !entry.Writable {
			return append(args, "--read-only"), "", nil
		}
		// Keep pending writes isolated across pairs, endpoints and folder names.
		cert, err := os.ReadFile(filepath.Join(c.keys, "host.crt"))
		if err != nil {
			return nil, "", err
		}
		id := sha256.Sum256(append(cert, c.base+name...))
		cache := filepath.Join(c.keys, fmt.Sprintf("vfs-%x", id[:16]))
		return append(args, "--contimeout", reconnectTimeout.String(),
			"--cache-dir", cache, "--vfs-cache-mode", "writes", "--vfs-write-back", "0s"), cache, nil
	}
	return nil, "", errors.New("unknown share name")
}

func mountEnv() []string {
	var env []string
	for _, v := range os.Environ() {
		key, _, _ := strings.Cut(v, "=")
		key = strings.ToUpper(key)
		if !strings.HasPrefix(key, "RCLONE_") && !strings.HasSuffix(key, "_PROXY") {
			env = append(env, v)
		}
	}
	return env
}
