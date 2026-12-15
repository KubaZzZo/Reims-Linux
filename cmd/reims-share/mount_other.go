//go:build !linux

package main

import (
	"context"
	"errors"
	"reims-linux/internal/share"
)

func mount(context.Context, *share.Client, string, string) error {
	return errors.New("mount 仅支持 Linux 客体")
}
