//go:build !windows && !linux

package clipboard

import (
	"context"
	"errors"
)

var errUnsupported = errors.New("clipboard: unsupported platform")

func readText(context.Context) (string, error) { return "", errUnsupported }
func writeText(context.Context, string) error  { return errUnsupported }
