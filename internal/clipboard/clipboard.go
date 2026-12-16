// Package clipboard transfers plain text through the current desktop session.
// It does not poll the clipboard or synchronize it with another process.
package clipboard

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxBytes = 256 << 10
	timeout  = 2 * time.Second
)

// ErrNoText means there is no non-empty plain text to transfer.
var ErrNoText = errors.New("clipboard: no text")

// ErrNonText is a selection owned by another format. Unlike an empty
// clipboard, it must not be overwritten by text synchronization.
var ErrNonText = fmt.Errorf("non-text selection: %w", ErrNoText)

var errTooLarge = errors.New("clipboard: text exceeds 256 KiB")

// Read returns valid UTF-8 with LF line endings, preserving trailing newlines.
// An empty selection or a selection without plain text returns ErrNoText.
// Both Read and Write use a two-second timeout or ctx's earlier deadline.
func Read(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	text, err := readText(ctx)
	if err != nil {
		return "", err
	}
	return normalize(text)
}

// Write replaces the clipboard with text. Empty text returns ErrNoText without
// clearing the clipboard. NUL, invalid UTF-8 and more than 256 KiB after LF
// normalization are rejected before accessing the desktop.
func Write(ctx context.Context, text string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	text, err := normalize(text)
	if err != nil {
		return err
	}
	return writeText(ctx, text)
}

func normalize(text string) (string, error) {
	switch {
	case text == "":
		return "", ErrNoText
	case len(text) > 2*maxBytes: // Even if every line ending is CRLF.
		return "", errTooLarge
	case strings.IndexByte(text, 0) >= 0:
		return "", errors.New("clipboard: NUL in text")
	case !utf8.ValidString(text):
		return "", errors.New("clipboard: invalid UTF-8")
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if len(text) > maxBytes {
		return "", errTooLarge
	}
	return text, nil
}
