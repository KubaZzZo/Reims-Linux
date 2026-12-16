//go:build !windows

package main

import (
	"context"
	"errors"
	"flag"
)

func serve(context.Context, *flag.FlagSet, *string, []string) error {
	return errors.New("serve 仅支持 Windows 宿主")
}
