//go:build windows

package clipboard

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// Exercise CF_UNICODETEXT allocations without opening the desktop clipboard.
func TestUnicodeMemory(t *testing.T) {
	for _, text := range []string{"中文 😀\n\n", strings.Repeat("\n", maxBytes)} {
		h, err := allocText(text)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := readMemory(h)
		globalFree.Call(h)
		if err != nil || raw != strings.ReplaceAll(text, "\n", "\r\n") {
			t.Fatalf("readMemory returned %d bytes, %v", len(raw), err)
		}
		if got, err := normalize(raw); err != nil || got != text {
			t.Fatalf("round trip returned %d bytes, %v", len(got), err)
		}
	}
}

func TestThreadDeadline(t *testing.T) {
	// Simulate a delayed renderer. A second request must also respect its
	// deadline while waiting for the first worker to leave USER32.
	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := onThread(ctx, func() (string, error) {
			close(started)
			<-release
			return "", nil
		})
		done <- err
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked by renderer after cancellation")
	}
	waiting, stop := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer stop()
	_, err := onThread(waiting, func() (string, error) { return "unexpected worker", nil })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting for worker: %v", err)
	}
}
