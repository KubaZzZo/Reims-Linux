//go:build linux || darwin

package driver

import (
	"fmt"
	"os"
)

func secureDirectory(path string) error { return os.Chmod(path, 0700) }
func InspectProcess(pid int) (string, bool, error) {
	return "", false, fmt.Errorf("runtime process identity requires Windows")
}
func HostAuthority() (string, error) {
	return "", fmt.Errorf("runtime driver is supported only on Windows x64 (parent pid %d)", os.Getppid())
}
