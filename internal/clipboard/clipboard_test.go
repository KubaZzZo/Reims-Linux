package clipboard

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	limit := strings.Repeat("中", maxBytes/3) + "!"
	for _, tc := range []struct{ in, want string }{
		{" 中文\r\n第二行\r第三行\n\n", " 中文\n第二行\n第三行\n\n"},
		{"\r\r\n", "\n\n"},
		{"\t😀 ", "\t😀 "},
		{limit, limit},
		{strings.Repeat("\r\n", maxBytes), strings.Repeat("\n", maxBytes)},
	} {
		if got, err := normalize(tc.in); err != nil || got != tc.want {
			t.Errorf("normalize(%d bytes) = %d bytes, %v", len(tc.in), len(got), err)
		}
	}
	for _, in := range []string{limit + "!", strings.Repeat("\r\n", maxBytes+1)} {
		if got, err := normalize(in); got != "" || !errors.Is(err, errTooLarge) {
			t.Errorf("oversize: got %d bytes, %v", len(got), err)
		}
	}
}

// Only call the public API on paths that stop before platform access.
func TestCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := Read(ctx); got != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("Read = %q, %v", got, err)
	}
	if err := Write(ctx, "test"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Write = %v", err)
	}
}

func TestRejectInvalidText(t *testing.T) {
	if got, err := normalize(""); got != "" || !errors.Is(err, ErrNoText) {
		t.Fatalf("empty: %q, %v", got, err)
	}
	for _, in := range []string{"a\x00b", "\x00", "\xc0\x80", "\xff"} {
		if got, err := normalize(in); got != "" || err == nil || errors.Is(err, ErrNoText) {
			t.Errorf("normalize(%q) = %q, %v", in, got, err)
		}
	}
}
