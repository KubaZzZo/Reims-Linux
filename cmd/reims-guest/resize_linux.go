package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var modeName = regexp.MustCompile("^([0-9]{3,4})x([0-9]{3,4})$")
var outputName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]*$")

// Only choose advertised modes on a single active output. Never add modelines
// or change the layout of a multi-monitor desktop.
func chooseMode(query string, width, height int) (output, mode, current string, err error) {
	active := false
	best := int64(1 << 62)
	for line := range strings.Lines(query) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			active = fields[1] == "connected"
			if active {
				if output != "" || !outputName.MatchString(fields[0]) {
					return "", "", "", errors.New("expected one X11 output")
				}
				output = fields[0]
			}
			continue
		}
		if !active {
			continue
		}
		if strings.Contains(line, "*") {
			current = fields[0]
		}
		m := modeName.FindStringSubmatch(fields[0])
		if m == nil {
			continue
		}
		w, _ := strconv.Atoi(m[1])
		h, _ := strconv.Atoi(m[2])
		if w < 640 || h < 480 || w > 3840 || h > 2160 {
			continue
		}
		dx, dy := int64(w-width), int64(h-height)
		if score := dx*dx + dy*dy; score < best {
			best = score
			mode = fields[0]
		}
	}
	if current == "" || mode == "" {
		err = errors.New("no usable active X11 mode")
	}
	return
}

func resize(ctx context.Context, width, height int) error {
	if width < 640 || width > 3840 || height < 480 || height > 2160 || os.Geteuid() == 0 {
		return errors.New("invalid display request")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	allowed := func() bool {
		return permitted(filepath.Join(home, ".local/lib/reims-guest/allow-resize")) && unlocked(ctx)
	}
	if sessionEnv(ctx) != nil || os.Getenv("XDG_SESSION_TYPE") != "x11" || os.Getenv("DISPLAY") == "" || !allowed() {
		return errors.New("requires an unlocked, authorized X11 session")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	query := func() (string, string, string, error) {
		cmd := exec.CommandContext(ctx, "/usr/bin/xrandr", "--query")
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		data, err := cmd.Output()
		if err != nil {
			return "", "", "", err
		}
		return chooseMode(string(data), width, height)
	}
	output, mode, current, err := query()
	if err != nil {
		return err
	}
	if current != mode {
		if !allowed() {
			return errors.New("desktop changed")
		}
		if err := run(ctx, "xrandr", "--output", output, "--mode", mode); err != nil {
			return err
		}
		check, _, actual, err := query()
		if err != nil || check != output || actual != mode {
			return errors.New("display mode was not applied")
		}
	}
	fmt.Println(mode)
	return nil
}
