//go:build windows

package driver

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

var advapi = syscall.NewLazyDLL("advapi32.dll")
var convertSDDL = advapi.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
var getDACL = advapi.NewProc("GetSecurityDescriptorDacl")
var setNamedSecurity = advapi.NewProc("SetNamedSecurityInfoW")
var localFree = syscall.NewLazyDLL("kernel32.dll").NewProc("LocalFree")

// secureDirectory replaces the private plugin data directory's DACL. Both new
// VM folders and their AF_UNIX socket files inherit access for this account and
// SYSTEM only. It never changes a caller-selected VM or PoC directory.
func secureDirectory(path string) error {
	var token syscall.Token
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		return err
	}
	if err := syscall.OpenProcessToken(process, syscall.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return err
	}
	sddl, err := syscall.UTF16PtrFromString("D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)")
	if err != nil {
		return err
	}
	var descriptor uintptr
	ok, _, e := convertSDDL.Call(uintptr(unsafe.Pointer(sddl)), 1, uintptr(unsafe.Pointer(&descriptor)), 0)
	if ok == 0 {
		return fmt.Errorf("private data ACL: %w", e)
	}
	defer localFree.Call(descriptor)
	var present, defaulted uint32
	var acl uintptr
	ok, _, e = getDACL.Call(descriptor, uintptr(unsafe.Pointer(&present)), uintptr(unsafe.Pointer(&acl)), uintptr(unsafe.Pointer(&defaulted)))
	if ok == 0 || present == 0 {
		return fmt.Errorf("private data DACL unavailable: %v", e)
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	code, _, _ := setNamedSecurity.Call(uintptr(unsafe.Pointer(name)), 1, 0x80000004, 0, 0, acl, 0)
	if code != 0 {
		return syscall.Errno(code)
	}
	return nil
}

// HostAuthority distinguishes PID reuse using the host parent's creation time.
// The SDK sidecar is launched directly by the host supervisor.
func HostAuthority() (string, error) {
	pid := os.Getppid()
	h, err := syscall.OpenProcess(0x1000, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(h)
	var created, exited, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d:%08x%08x", pid, created.HighDateTime, created.LowDateTime), nil
}

// InspectProcess identifies a live process by creation time, protecting against
// PID reuse and a broker registry being rebuilt inside the same host process.
// It never terminates or adopts that process.
func InspectProcess(pid int) (string, bool, error) {
	if pid <= 0 {
		return "", false, fmt.Errorf("invalid recorded process PID")
	}
	h, err := syscall.OpenProcess(0x1000, false, uint32(pid))
	if err != nil {
		if err == syscall.Errno(87) {
			return "", false, nil
		}
		return "", false, err
	}
	defer syscall.CloseHandle(h)
	return inspectProcessHandle(pid, h)
}

func inspectProcessHandle(pid int, h syscall.Handle) (string, bool, error) {
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return "", false, err
	}
	if code != 259 {
		return "", false, nil
	}
	var created, exited, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return "", false, err
	}
	return fmt.Sprintf("%d:%08x%08x", pid, created.HighDateTime, created.LowDateTime), true, nil
}
