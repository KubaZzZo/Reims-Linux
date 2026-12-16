//go:build !windows

package main

import (
	"reims-linux/internal/clipboard"
	"reims-linux/internal/guesttools"
)

func localClipboard() guesttools.Clipboard {
	return guesttools.Clipboard{Read: clipboard.Read, Write: clipboard.Write, NoText: clipboard.ErrNoText, NonText: clipboard.ErrNonText}
}
