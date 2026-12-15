//go:build linux

// reims-guest is an unprivileged exec subsystem. No service port or daemon.
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"reims-linux/internal/clipboard"
	"reims-linux/internal/guesttools"
)

func field(path, key, sep string) string {
	b, _ := os.ReadFile(path)
	for line := range strings.Lines(string(b)) {
		k, v, ok := strings.Cut(line, sep)
		if ok && strings.TrimSpace(k) == key {
			return strings.Trim(strings.TrimSpace(v), `"`)
		}
	}
	return ""
}
func info() (*guesttools.System, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs("/", &fs); err != nil {
		return nil, err
	}
	mem := func(k string) uint64 {
		v, _ := strconv.ParseUint(strings.TrimSuffix(field("/proc/meminfo", k, ":"), " kB"), 10, 64)
		return v * 1024
	}
	kernel, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return nil, err
	}
	name, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	return &guesttools.System{OS: field("/etc/os-release", "PRETTY_NAME", "="), Kernel: strings.TrimSpace(string(kernel)), Hostname: name, CPUs: runtime.NumCPU(), CPUModel: field("/proc/cpuinfo", "model name", ":"), MemoryBytes: mem("MemTotal"), AvailableBytes: mem("MemAvailable"), RootBytes: fs.Blocks * uint64(fs.Bsize), RootFreeBytes: fs.Bavail * uint64(fs.Bsize)}, nil
}
func run(ctx context.Context, tool string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "/usr/bin/"+tool, args...).Run()
}
func permitted(path string) bool {
	f, err := os.Lstat(path)
	return err == nil && f.Mode().IsRegular() && f.Mode().Perm()&0077 == 0 && f.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

func serve() error {
	if os.Geteuid() == 0 {
		return fmt.Errorf("use a regular guest account")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	allowed := func(op string) bool {
		return permitted(filepath.Join(home, ".local/lib/reims-guest", "allow-"+op))
	}
	a := guesttools.Agent{Info: info}
	if len(os.Args) == 1 && allowed("poweroff") {
		a.PowerOff = func(ctx context.Context) error {
			return run(ctx, "systemctl", "--no-ask-password", "--no-block", "poweroff")
		}
	}
	if len(os.Args) == 1 && allowed("time") {
		a.SetTime = func(ctx context.Context, unix int64) error {
			return run(ctx, "timedatectl", "--no-ask-password", "set-time", "@"+strconv.FormatInt(unix, 10))
		}
	}
	if allowed("clipboard") && len(os.Args) == 2 && os.Args[1] == "desktop" {
		os.Setenv("PATH", "/usr/bin:/bin:"+filepath.Join(home, ".local/bin"))
		a.Clipboard = &guesttools.Clipboard{Read: func(ctx context.Context) (string, error) {
			if !allowed("clipboard") {
				return "", os.ErrPermission
			}
			return clipboard.Read(ctx)
		}, Write: func(ctx context.Context, s string) error {
			if !allowed("clipboard") {
				return os.ErrPermission
			}
			return clipboard.Write(ctx, s)
		}, NoText: clipboard.ErrNoText}
	}
	return a.Serve(context.Background(), os.Stdin, os.Stdout)
}
func main() {
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println(guesttools.Version)
		return
	}
	if err := serve(); err != nil {
		fmt.Fprintln(os.Stderr, "guest channel closed")
		os.Exit(1)
	}
}
