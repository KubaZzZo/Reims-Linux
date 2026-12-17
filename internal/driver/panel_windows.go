package driver

import (
	"os/exec"
	"syscall"
)

func hidePanelConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}
