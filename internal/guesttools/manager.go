package guesttools

import (
	"context"
	"os"
)

// Only the desktop manager holds the write end. EOF also handles a crash.
func CancelOnManagerExit(cancel context.CancelFunc) {
	if os.Getenv("REIMS_MANAGER_PIPE") == "1" {
		go func() { var b [1]byte; _, _ = os.Stdin.Read(b[:]); cancel() }()
	}
}
