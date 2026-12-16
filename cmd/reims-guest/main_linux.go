//go:build linux

// reims-guest is an unprivileged exec subsystem. No service port or daemon.
package main

import (
	"context"
	"encoding/json"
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

// Read only display variables from the user manager. Keep the selection
// helper outside a transient agent service which would reap it on disconnect.
func sessionEnv(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "--user", "show-environment", "--output=json").Output()
	if err != nil {
		return err
	}
	var env map[string]string
	if err = json.Unmarshal(data, &env); err != nil {
		return err
	}
	for _, k := range []string{"XDG_SESSION_ID", "XDG_SESSION_TYPE", "WAYLAND_DISPLAY", "DISPLAY", "XAUTHORITY"} {
		if err = os.Setenv(k, env[k]); err != nil {
			return err
		}
	}
	return nil
}
func unlocked(ctx context.Context) bool {
	id := os.Getenv("XDG_SESSION_ID")
	if id == "" || strings.HasPrefix(id, "-") {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "/usr/bin/loginctl", "show-session", id, "-p", "Active", "-p", "LockedHint", "-p", "User", "-p", "Type").Output()
	return err == nil && activeDesktop(string(b), os.Getenv("XDG_SESSION_TYPE"), strconv.Itoa(os.Geteuid()))
}
func activeDesktop(data, kind, user string) bool {
	props := "\n" + data
	return (kind == "x11" || kind == "wayland") && strings.Contains(props, "\nUser="+user+"\n") && strings.Contains(props, "\nActive=yes\n") && strings.Contains(props, "\nLockedHint=no\n") && strings.Contains(props, "\nType="+kind+"\n")
}
func serve(desktopTest bool) error {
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
			if !allowed("poweroff") {
				return os.ErrPermission
			}
			return run(ctx, "systemctl", "--no-ask-password", "--no-block", "poweroff")
		}
	}
	if len(os.Args) == 1 && allowed("time") {
		a.SetTime = func(ctx context.Context, unix int64) error {
			if !allowed("time") {
				return os.ErrPermission
			}
			return run(ctx, "timedatectl", "--no-ask-password", "set-time", "@"+strconv.FormatInt(unix, 10))
		}
	}
	if allowed("clipboard") && (desktopTest || (len(os.Args) == 2 && os.Args[1] == "session")) {
		managed := !desktopTest
		if managed {
			if err := sessionEnv(context.Background()); err != nil {
				return err
			}
		}

		os.Setenv("PATH", "/usr/bin:/bin:"+filepath.Join(home, ".local/bin"))
		a.Clipboard = &guesttools.Clipboard{Read: func(ctx context.Context) (string, error) {
			if !allowed("clipboard") || (managed && !unlocked(ctx)) {
				return "", guesttools.ErrDesktop
			}
			return clipboard.Read(ctx)
		}, Write: func(ctx context.Context, s string) error {
			if !allowed("clipboard") || (managed && !unlocked(ctx)) {
				return guesttools.ErrDesktop
			}
			return clipboard.Write(ctx, s)
		}, NoText: clipboard.ErrNoText, NonText: clipboard.ErrNonText}
	}
	return a.Serve(context.Background(), os.Stdin, os.Stdout)
}
func main() {
	if len(os.Args) == 2 && os.Args[1] == "receive" {
		if err := receive(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "resize" {
		w, _ := strconv.Atoi(os.Args[2])
		h, _ := strconv.Atoi(os.Args[3])
		if err := resize(context.Background(), w, h); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println(guesttools.Version)
		return
	}
	if err := serve(false); err != nil {
		fmt.Fprintln(os.Stderr, "guest channel closed")
		os.Exit(1)
	}
}
