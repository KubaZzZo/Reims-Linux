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
	var prior, applied size
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		w, h, err := target.ClientSize()
		if err != nil {
			return err
		}
		if w <= 0 || h <= 0 {
			prior = size{}
			continue
		}
		next := size{min(max(640, w), 3840), min(max(480, h), 2160)}
		if prior != next || applied == next {
			prior = next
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
		if mode != fmt.Sprintf("%dx%d", w, h) {
			resultKind = "nearest available"
		}
		fmt.Fprintf(os.Stderr, "window %dx%d, guest mode %q (%s)\n", w, h, mode, resultKind)
		applied = next
	}
}
