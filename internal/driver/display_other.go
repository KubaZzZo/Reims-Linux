//go:build !windows

package driver

import "context"

func restoreSDLDisplay(context.Context, DisplayTarget) (string, error) {
	return "not supported on this platform; unchanged", nil
}
