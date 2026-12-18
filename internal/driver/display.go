package driver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// DisplayTarget identifies one display in one previously recorded process.
// The Windows implementation verifies process creation time independently.
type DisplayTarget struct {
	PID             int
	ProcessIdentity string
	Title           string
}

// DisplaySample describes a single physical client area. Window and Monitor
// are opaque identities for comparing consecutive samples, never persisted.
type DisplaySample struct {
	Window, Monitor    uintptr
	DPI, Width, Height int
}

func (target DisplayTarget) ClientSize() (int, int, error) {
	s, err := target.SampleDisplay()
	return s.Width, s.Height, err
}

func displayName(name string) string  { return "reims-linux-" + name }
func displayTitle(name string) string { return "QEMU (" + name + "-0)" }

type displayWindow struct {
	handle  uintptr
	pid     int
	class   string
	title   string
	visible bool
}

func primarySDLWindow(w displayWindow, target DisplayTarget) bool {
	if w.pid != target.PID || w.class != "SDL_app" {
		return false
	}
	if w.title == target.Title {
		return true
	}
	// A visible window can already be grabbed. These are the exact Windows
	// captions in the pinned SDL backend; hidden windows require the plain title.
	if w.visible {
		for _, suffix := range []string{" - Press Ctrl-Alt-G to exit grab", " - Press Ctrl-Alt-Shift-G to exit grab", " - Press Right-Ctrl-G to exit grab"} {
			if w.title == target.Title+suffix {
				return true
			}
		}
	}
	return false
}

// waitSDLDisplay uses only process-specific candidates. show must recheck the
// window and the held process identity immediately before submitting a change.
func waitSDLDisplay(ctx context.Context, target DisplayTarget, check func() error, windows func() ([]displayWindow, error), show func(uintptr) error) (string, error) {
	var requested uintptr
	for {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("waiting for primary SDL display %q: %w", target.Title, err)
		}
		if err := check(); err != nil {
			return "", err
		}
		entries, err := windows()
		if err != nil {
			return "", err
		}
		var matches []displayWindow
		for _, w := range entries {
			if primarySDLWindow(w, target) {
				matches = append(matches, w)
			}
		}
		if len(matches) > 1 {
			return "", fmt.Errorf("ambiguous primary SDL display %q; refusing to reveal windows", target.Title)
		}
		if len(matches) == 1 {
			w := matches[0]
			if w.visible {
				if requested != 0 {
					return "restored without activation", nil
				}
				return "already visible; unchanged", nil
			}
			if requested == 0 {
				if err := show(w.handle); err != nil {
					return "", err
				}
				requested = w.handle
			} else if requested != w.handle {
				return "", fmt.Errorf("primary SDL window changed during recovery; refusing another reveal")
			}
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (d *Driver) restoreDisplay(ctx context.Context, r Record) error {
	if r.Settings.Display != "sdl" || r.Lease == nil || r.Lease.DisplayName == "" {
		// Older leases were launched without -name. Never use the generic QEMU
		// caption to guess which hidden window belongs to their primary display.
		return nil
	}
	if r.Lease.Authority != d.services.Authority || r.Lease.PID <= 0 || r.Lease.ProcessIdentity == "" || r.Lease.DisplayName != displayName(r.Name) {
		return fmt.Errorf("SDL recovery requires a named lease with confirmed process identity")
	}
	dir, err := d.dir(r.Name)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "run-*.log")
	if err != nil {
		return err
	}
	defer f.Close()
	target := DisplayTarget{PID: r.Lease.PID, ProcessIdentity: r.Lease.ProcessIdentity, Title: displayTitle(r.Lease.DisplayName)}
	fmt.Fprintf(f, "SDL display recovery after QMP ready: pid=%d title=%q; no activation requested\n", target.PID, target.Title)
	wctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	running, err := d.services.Host.IsVMProcessRunningByRef(wctx, ref(r.Name))
	if err == nil && !running {
		err = fmt.Errorf("host no longer owns a running process for this VM")
	}
	var result string
	if err == nil {
		result, err = d.services.RestoreDisplay(wctx, target)
	}
	if err != nil {
		fmt.Fprintln(f, "SDL display recovery failed; process and lease retained:", err)
		return fmt.Errorf("SDL display recovery failed (log %s): %w", filepath.Clean(f.Name()), err)
	}
	fmt.Fprintln(f, "SDL display recovery:", result)
	return nil
}
