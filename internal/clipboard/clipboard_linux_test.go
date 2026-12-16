//go:build linux

package clipboard

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An isolated PATH prevents any call to real desktop utilities.
func fakeDesktop(t *testing.T, wayland bool, script string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("DISPLAY", ":fake")
	t.Setenv("WAYLAND_DISPLAY", "")
	names := []string{"xclip"}
	if wayland {
		t.Setenv("WAYLAND_DISPLAY", "fake")
		names = []string{"wl-copy", "wl-paste"}
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nset -eu\n"+script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestReadSelection(t *testing.T) {
	for _, wayland := range []bool{false, true} {
		fakeDesktop(t, wayland, `
case "${0##*/} $*" in
  'xclip -selection clipboard -out -target TARGETS') printf 'STRING\nUTF8_STRING\n' ;;
  'wl-paste --list-types') printf 'image/png\ntext/plain;charset=UTF-8\n' ;;
  'xclip -selection clipboard -out -target UTF8_STRING'|'wl-paste --no-newline --type text/plain;charset=UTF-8') printf '你好\r\n\r' ;;
  *) exit 2 ;;
esac`)
		if got, err := Read(t.Context()); err != nil || got != "你好\n\n" {
			t.Fatalf("wayland=%v: Read = %q, %v", wayland, got, err)
		}
	}
}

func TestNoSelectionText(t *testing.T) {
	for _, script := range []string{
		`[ "$*" = --list-types ] || exit 2; printf 'image/png\ntext/html\ntext/uri-list\n'`,
		`printf 'Nothing is copied' >&2; exit 1`,
		`if [ "$*" = --list-types ]; then printf 'text/plain\n'; fi`,
	} {
		fakeDesktop(t, true, script)
		if got, err := Read(t.Context()); got != "" || !errors.Is(err, ErrNoText) {
			t.Fatalf("Read = %q, %v", got, err)
		}
	}
	fakeDesktop(t, false, `printf 'Error: target TARGETS not available' >&2; exit 1`)
	if _, err := Read(t.Context()); !errors.Is(err, ErrNoText) {
		t.Fatal(err)
	}
	fakeDesktop(t, false, `printf 'private diagnostic' >&2; exit 1`)
	if _, err := Read(t.Context()); err == nil || errors.Is(err, ErrNoText) || strings.Contains(err.Error(), "private") {
		t.Fatalf("unexpected display error: %v", err)
	}
}

func TestWriteSelection(t *testing.T) {
	for _, wayland := range []bool{false, true} {
		dir := fakeDesktop(t, wayland, `
case "${0##*/} $*" in
  'xclip -selection clipboard -in -target UTF8_STRING -silent'|'wl-copy --type text/plain;charset=utf-8') ;;
  *) exit 2 ;;
esac
[ /proc/self/fd/1 -ef /dev/null ] && [ /proc/self/fd/2 -ef /dev/null ] || exit 3
read -r pid comm state ppid pgid sid rest < /proc/self/stat
[ "$sid" = "$$" ] || exit 4
/bin/cat > "$PATH/input"
/bin/sleep 1 &`)
		file := filepath.Join(dir, "input")
		for _, invalid := range []string{"", "x\x00y", "\xff", strings.Repeat("a", maxBytes+1)} {
			if err := Write(t.Context(), invalid); err == nil {
				t.Fatal("invalid write succeeded")
			}
		}
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("invalid text reached helper")
		}
		if err := Write(t.Context(), "你好\r\n\r"); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(file); err != nil || string(got) != "你好\n\n" {
			t.Fatalf("written = %q, %v", got, err)
		}
	}
}

func TestHelperTimeout(t *testing.T) {
	fakeDesktop(t, true, `exec /bin/sleep 5`)
	for _, write := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		start := time.Now()
		var err error
		if write {
			err = Write(ctx, strings.Repeat("a", maxBytes))
		} else {
			_, err = Read(ctx)
		}
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
			t.Fatalf("write=%v after %v: %v", write, time.Since(start), err)
		}
	}
}

func TestCancelReadStopsChild(t *testing.T) {
	dir := fakeDesktop(t, true, `
/bin/sleep 5 &
printf '%s' "$!" > "$PATH/child"
wait`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Read(ctx)
		done <- err
	}()
	var pid []byte
	for deadline := time.Now().Add(time.Second); len(pid) == 0; {
		if time.Now().After(deadline) {
			t.Fatal("reader did not launch a child")
		}
		time.Sleep(5 * time.Millisecond)
		pid, _ = os.ReadFile(filepath.Join(dir, "child"))
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Read = %v", err)
	}
	// An orphan can remain a zombie until the system reaps it.
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		stat, err := os.ReadFile(filepath.Join("/proc", string(pid), "stat"))
		if errors.Is(err, os.ErrNotExist) || strings.Contains(string(stat), ") Z ") {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("reader child survived cancellation")
}

func TestRejectInvalidRead(t *testing.T) {
	for _, output := range []string{`printf 'a\000b'`, `printf '\377'`, `printf '%0524289d' 0`} {
		fakeDesktop(t, true, `if [ "$*" = --list-types ]; then printf 'text/plain\n'; else `+output+`; fi`)
		if got, err := Read(t.Context()); got != "" || err == nil || errors.Is(err, ErrNoText) {
			t.Fatalf("invalid input returned %d bytes, %v", len(got), err)
		}
	}
}
