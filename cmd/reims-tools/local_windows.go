package main

import (
	"context"
	"errors"
	"fmt"

	"reims-linux/internal/clipboard"
	"reims-linux/internal/guesttools"
)

func localClipboard() guesttools.Clipboard {
	return guesttools.Clipboard{
		Read: clipboard.Read, Write: clipboard.Write, NoText: clipboard.ErrNoText, NonText: clipboard.ErrNonText,
		WriteIfUnchanged: func(ctx context.Context, expected, text string) error {
			return localWriteError(clipboard.WriteIfUnchanged(ctx, expected, text))
		},
	}
}

func localWriteError(err error) error {
	if err == nil || errors.Is(err, clipboard.ErrAfterClear) || errors.Is(err, clipboard.ErrCommitUnknown) {
		return err
	}
	return fmt.Errorf("%w: %w", guesttools.ErrSelection, err)
}
