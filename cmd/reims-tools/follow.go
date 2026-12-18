package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"reims-linux/internal/driver"
)

type size struct{ w, h int }

type followState struct {
	prior   driver.DisplaySample
	applied size
}

// Compare physical samples before clamping. A move across monitors can
// change the DPI before Windows finishes resizing the SDL client area.
func (f *followState) observe(s driver.DisplaySample) (size, bool) {
	if s.Width <= 0 || s.Height <= 0 {
		f.prior = driver.DisplaySample{}
		return size{}, false
	}
	next := size{min(max(640, s.Width), 3840), min(max(480, s.Height), 2160)}
	ready := f.prior == s && f.applied != next
	f.prior = s
	return next, ready
}

func validMode(s string) bool {
	left, right, ok := strings.Cut(s, "x")
	w, _ := strconv.Atoi(left)
	h, _ := strconv.Atoi(right)
	return ok && w >= 640 && w <= 3840 && h >= 480 && h <= 2160 && s == fmt.Sprintf("%dx%d", w, h)
}

// Wait for a stable client rectangle before calling the guest. Keep only
// successful requests so a failed transition can be retried by restarting.
func follow(ctx context.Context, target driver.DisplayTarget, args []string) error {
	if target.PID == 0 {
		return errors.New("follow requires -vm-dir and a running named SDL display")
	}
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	var state followState
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		sample, err := target.SampleDisplay()
		if err != nil {
			return err
		}
		next, ready := state.observe(sample)
		if !ready {
			continue
		}
		req, cancel := context.WithTimeout(ctx, 15*time.Second)
		command := fmt.Sprintf("%s resize %d %d", agent, next.w, next.h)
		result, err := exec.CommandContext(req, "ssh", append(args, command)...).Output()
		cancel()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return fmt.Errorf("resize failed (check Guest Tools, allow-resize, unlocked single-output X11/xrandr or KDE Wayland/kscreen-doctor): %w", err)
		}
		mode := strings.TrimSpace(string(result))
		if !validMode(mode) {
			return errors.New("guest did not confirm a display mode, check the installed Guest Tools version")
		}
		resultKind := "exact"
		if mode != fmt.Sprintf("%dx%d", sample.Width, sample.Height) {
			resultKind = "nearest available"
		}
		fmt.Fprintf(os.Stderr, "window %dx%d, guest mode %q (%s), window DPI %d\n", sample.Width, sample.Height, mode, resultKind, sample.DPI)
		state.applied = next
	}
}
