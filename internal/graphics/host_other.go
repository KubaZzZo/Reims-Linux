//go:build !windows

package graphics

import "context"

func Detect(context.Context) Host {
	return Host{Source: "unsupported-platform", Error: "Windows display inventory unavailable"}
}
