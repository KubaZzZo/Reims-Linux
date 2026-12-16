package main

import (
	"context"
	"encoding/json"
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
var geometry = regexp.MustCompile("^([0-9]{3,4}x[0-9]{3,4})[+-][0-9]+[+-][0-9]+$")
var outputName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]*$")

// Parse the advertised modes without changing the desktop layout.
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
				// During VirtIO hotplug the active mode may disappear from the advertised
				// list. The connector geometry still describes the running desktop.
				for _, field := range fields[2:] {
					if match := geometry.FindStringSubmatch(field); match != nil {
						current = match[1]
						break
					}
				}
			}
			continue
		}
		if !active {
			continue
		}
		if strings.HasPrefix(fields[1], "(0x") {
			continue
		}
		if current == "" && strings.Contains(line, "*") {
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

func kscreenCommand(ctx context.Context, arg string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/usr/bin/kscreen-doctor", arg)
	// Plasma 5's in-process Wayland backend can crash on exit before the
	// JSON reply is flushed. Use KScreen's session backend for reads and writes.
	cmd.Env = append(os.Environ(), "LC_ALL=C", "QT_QPA_PLATFORM=wayland", "KSCREEN_BACKEND_INPROCESS=0")
	return cmd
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
	if sessionEnv(ctx) != nil || !allowed() {
		return errors.New("requires an unlocked, authorized desktop session")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	wayland := os.Getenv("XDG_SESSION_TYPE") == "wayland"
	if wayland && os.Getenv("WAYLAND_DISPLAY") == "" || !wayland && os.Getenv("DISPLAY") == "" {
		return errors.New("missing display")
	}
	query := func() (selection, error) {
		var cmd *exec.Cmd
		if wayland {
			cmd = kscreenCommand(ctx, "-j")
		} else {
			cmd = exec.CommandContext(ctx, "/usr/bin/xrandr", "--query")
			cmd.Env = append(os.Environ(), "LC_ALL=C")
		}
		data, err := cmd.Output()
		if err != nil {
			return selection{}, err
		}
		if wayland {
			return chooseKScreen(data, width, height)
		}
		output, mode, current, err := chooseMode(string(data), width, height)
		return selection{output, mode, current, mode}, err
	}
	wanted := fmt.Sprintf("%dx%d", width, height)
	s, err := query()
	if err != nil {
		return err
	}
	// VirtIO updates the preferred output asynchronously after SDL changes size.
	// Re-probe before committing to a nearby mode that would resize SDL again.
	for i := 0; i < 4 && s.mode != wanted; i++ {
		time.Sleep(200 * time.Millisecond)
		next, err := query()
		if err != nil {
			return err
		}
		if next.output != s.output {
			return errors.New("display changed")
		}
		s = next
	}
	if !allowed() {
		return errors.New("desktop changed")
	}
	if s.current != s.mode {
		if wayland {
			err = kscreenCommand(ctx, "output."+s.output+".mode."+s.id).Run()
		} else {
			err = run(ctx, "xrandr", "--output", s.output, "--mode", s.mode)
		}
		if err != nil {
			return err
		}
		for {
			if ctx.Err() != nil {
				return errors.New("display mode was not applied")
			}
			time.Sleep(120 * time.Millisecond)
			check, err := query()
			if err != nil {
				return err
			}
			if check.output != s.output {
				return errors.New("display changed")
			}
			if check.current == s.mode {
				break
			}
		}
	}
	fmt.Println(s.mode)
	return nil
}

type selection struct{ output, mode, current, id string }

// KScreen modes describe physical pixels. Leave scaling and layout untouched.
func chooseKScreen(data []byte, width, height int) (selection, error) {
	var config struct {
		Outputs []struct {
			ID                 int
			Connected, Enabled bool
			Rotation           int
			CurrentModeID      string
			Modes              []struct {
				ID   string
				Size struct{ Width, Height int }
			}
		}
	}
	var s selection
	if err := json.Unmarshal(data, &config); err != nil {
		return s, err
	}
	best := int64(1 << 62)
	for _, o := range config.Outputs {
		if !o.Connected {
			continue
		}
		if s.output != "" || !o.Enabled || o.ID <= 0 || o.Rotation != 1 {
			return selection{}, errors.New("expected one unrotated KDE output")
		}
		s.output = strconv.Itoa(o.ID)
		for _, m := range o.Modes {
			w, h := m.Size.Width, m.Size.Height
			if !outputName.MatchString(m.ID) || strings.Contains(m.ID, ".") {
				return selection{}, errors.New("invalid KScreen mode ID")
			}
			name := fmt.Sprintf("%dx%d", w, h)
			if m.ID == o.CurrentModeID {
				s.current = name
			}
			if w < 640 || h < 480 || w > 3840 || h > 2160 {
				continue
			}
			dx, dy := int64(w-width), int64(h-height)
			if score := dx*dx + dy*dy; score < best {
				best = score
				s.mode = name
				s.id = m.ID
			}
		}
	}
	if s.current == "" || s.mode == "" {
		return selection{}, errors.New("no usable active KDE mode")
	}
	return s, nil
}
