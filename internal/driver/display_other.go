//go:build !windows

package driver

import (
	"context"
	"errors"
)

func (DisplayTarget) WindowFrame() ([]byte, error) {
	return nil, errors.New("SDL capture requires Windows")
}

func (DisplayTarget) SampleDisplay() (DisplaySample, error) {
	return DisplaySample{}, errors.New("SDL window tracking requires Windows")
}

func restoreSDLDisplay(context.Context, DisplayTarget) (string, error) {
	return "not supported on this platform; unchanged", nil
}
