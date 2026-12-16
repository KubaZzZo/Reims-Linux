//go:build linux

package clipboard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const plainUTF8 = "text/plain;charset=utf-8"

// Use the caller's desktop environment and permissions. XWayland sessions
// can advertise both displays, in which case prefer the native clipboard.
func display() (wayland bool, err error) {
	switch {
	case os.Getenv("WAYLAND_DISPLAY") != "":
		return true, nil
	case os.Getenv("DISPLAY") != "":
		return false, nil
	default:
		return false, errors.New("clipboard: no WAYLAND_DISPLAY or DISPLAY")
	}
}

func readText(ctx context.Context) (string, error) {
	wayland, err := display()
	if err != nil {
		return "", err
	}
	var offers string
	if wayland {
		offers, err = query(ctx, "wl-paste", "--list-types")
	} else {
		offers, err = query(ctx, "xclip", "-selection", "clipboard", "-out", "-target", "TARGETS")
	}
	if err != nil {
		return "", err
	}
	// Request an advertised plain-text target explicitly. In particular,
	// never let the helper infer a MIME type from a pipe or paste an image.
	target := textTarget(offers)
	if target == "" {
		if strings.TrimSpace(offers) != "" {
			return "", ErrNonText
		}
		return "", ErrNoText
	}
	if wayland {
		return query(ctx, "wl-paste", "--no-newline", "--type", target)
	}
	return query(ctx, "xclip", "-selection", "clipboard", "-out", "-target", target)
}

func textTarget(offers string) string {
	var fallback string
	for line := range strings.Lines(offers) {
		target := strings.TrimSpace(line)
		switch strings.ToLower(target) {
		case plainUTF8, "text/plain; charset=utf-8", "utf8_string":
			return target
		case "text/plain":
			fallback = target
		case "string", "text":
			if fallback == "" {
				fallback = target
			}
		}
	}
	return fallback
}

// Bound both output streams while os/exec drains them. CRLF can take twice
// as many bytes as the normalized text. Never return a truncated prefix.
type limitedOutput struct {
	buf   strings.Builder
	limit int
}

func (b *limitedOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		return 0, errTooLarge
	}
	return b.buf.Write(p)
}

func query(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// wl-paste may run cat to consume the transfer. Cancel the entire
	// private reader group so a stalled producer cannot strand that child.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	out := limitedOutput{limit: 2 * maxBytes}
	diagnostic := limitedOutput{limit: 4096}
	cmd.Stdout, cmd.Stderr = &out, &diagnostic
	cmd.WaitDelay = 50 * time.Millisecond
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		// Both helpers report an empty selection with a nonzero exit.
		// Keep display/permission failures distinct and diagnostics private.
		msg := diagnostic.buf.String()
		if strings.Contains(msg, "Nothing is copied") || strings.Contains(msg, "No selection") ||
			strings.Contains(msg, "target TARGETS not available") || strings.Contains(msg, "no owner for the CLIPBOARD") {
			return "", ErrNoText
		}
		return "", fmt.Errorf("clipboard: %s: %w", name, err)
	}
	return out.buf.String(), nil
}

func writeText(ctx context.Context, text string) error {
	wayland, err := display()
	if err != nil {
		return err
	}
	var cmd *exec.Cmd
	if wayland {
		cmd = exec.CommandContext(ctx, "wl-copy", "--type", plainUTF8)
	} else {
		cmd = exec.CommandContext(ctx, "xclip", "-selection", "clipboard", "-in", "-target", "UTF8_STRING", "-silent")
	}
	// Both tools fork a selection owner after reading stdin. Start a new
	// session and leave stdout/stderr nil (/dev/null) so that owner can
	// survive SSH disconnects without keeping SSH or Cmd.Wait pipes open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdin = strings.NewReader(text)
	cmd.WaitDelay = 50 * time.Millisecond
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("clipboard: %s: %w", cmd.Args[0], err)
	}
	return nil
}
