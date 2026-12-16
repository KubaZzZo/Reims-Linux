package share

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// Mount hands the foreground process and its signals to rclone.
func (c *Client) Mount(ctx context.Context, name, target string) error {
	bin, err := findRclone()
	if err != nil {
		return err
	}
	probe, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	args, cache, err := c.mountArgs(probe, name, target)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if cache != "" {
		fd, err := lockCache(cache)
		if err != nil {
			return err
		}
		defer syscall.Close(fd) // exec returns only on failure
	}
	return syscall.Exec(bin, append([]string{bin}, args...), mountEnv())
}

// Deliberately keep this descriptor open across exec so only one process can
// use a writable share's persistent VFS cache at a time.
func lockCache(cache string) (int, error) {
	if err := os.Mkdir(cache, 0700); err != nil && !os.IsExist(err) {
		return -1, err
	}
	fd, err := syscall.Open(cache, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return -1, fmt.Errorf("open write cache: %w", err)
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		syscall.Close(fd)
		return -1, fmt.Errorf("cannot exclusively lock write cache %q: %w", cache, err)
	}
	return fd, nil
}

// A user manager may start with a smaller PATH than the login shell.
func findRclone() (string, error) {
	bin, err := exec.LookPath("rclone")
	if !errors.Is(err, exec.ErrNotFound) {
		return bin, err
	}
	home, e := os.UserHomeDir()
	if e != nil || !filepath.IsAbs(home) || os.Geteuid() == 0 {
		return "", err
	}
	return exec.LookPath(filepath.Join(home, ".local", "bin", "rclone"))
}
