package clipboard

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Only HGLOBAL allocations are real. No USER32 desktop calls are made.
func TestConditionalWrite(t *testing.T) {
	fault := errors.New("fixture failure")
	for _, tc := range []struct {
		name, expected, actual          string
		readErr, clearErr, setErr, want error
		order                           string
	}{
		{"changed", "old", "新复制", nil, nil, nil, ErrChanged, "ORX"},
		{"image", "", "", ErrNonText, nil, nil, ErrNonText, "ORX"},
		{"read failed", "", "", fault, nil, nil, fault, "ORX"},
		{"empty", "", "", ErrNoText, nil, nil, nil, "ORCSX"},
		{"normalized", "旧\n", "旧\r\n", nil, nil, nil, nil, "ORCSX"},
		{"clear failed", "old", "old", nil, fault, nil, ErrClear, "ORCX"},
		{"set failed", "old", "old", nil, nil, fault, ErrAfterClear, "ORCSX"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var order string
			w := clipboardWriter{
				open: func(context.Context) (func(), error) {
					order += "O"
					return func() { order += "X" }, nil
				},
				read:  func() (string, error) { order += "R"; return tc.actual, tc.readErr },
				clear: func() error { order += "C"; return tc.clearErr },
				set: func(h uintptr) error {
					order += "S"
					if tc.setErr != nil {
						return tc.setErr
					}
					raw, err := readMemory(h)
					if err != nil || raw != "新\r\n" {
						t.Errorf("unexpected buffer: %q, %v", raw, err)
					}
					globalFree.Call(h) // Successful transfer moves ownership to the fake.
					return nil
				},
			}
			err := replaceText(t.Context(), &tc.expected, "新\n", w)
			if !errors.Is(err, tc.want) || order != tc.order {
				t.Fatalf("order=%s err=%v", order, err)
			}
			if (tc.clearErr != nil || tc.setErr != nil) && !errors.Is(err, fault) {
				t.Fatal("lost original error")
			}
		})
	}
}

func TestCancelDuringCommit(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	unblock, released := make(chan struct{}), make(chan struct{})
	w := clipboardWriter{
		open:  func(context.Context) (func(), error) { return func() { close(released) }, nil },
		clear: func() error { cancel(); return nil },
		set:   func(h uintptr) error { <-unblock; globalFree.Call(h); return nil },
	}
	err := replaceText(ctx, nil, "new", w)
	close(unblock)
	if !errors.Is(err, ErrCommitUnknown) || !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("writer failed to release clipboard")
	}
}
