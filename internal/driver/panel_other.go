//go:build !windows

package driver

import "os/exec"

func hidePanelConsole(cmd *exec.Cmd) {}
