package driver

import (
	"fmt"
	"path/filepath"
)

// GuestConnection reads just the connection details of a live L3 VM. It does
// not open the driver's instance lock, reconcile leases or write the registry.
func GuestConnection(dir string) (int, DisplayTarget, error) {
	var target DisplayTarget
	if !filepath.IsAbs(dir) {
		return 0, target, fmt.Errorf("-vm-dir requires an absolute VM directory")
	}
	dir = filepath.Clean(dir)
	d := Driver{root: filepath.Dir(dir)}
	r, err := d.load(filepath.Base(dir))
	if err != nil {
		return 0, target, err
	}
	if r.Settings.SSHPort < 1024 || r.Settings.SSHPort > 65535 {
		return 0, target, fmt.Errorf("VM requires ssh_port for Guest Tools")
	}
	l := r.Lease
	if l == nil || l.PID <= 0 || uint64(l.PID) > uint64(^uint32(0)) || l.ProcessIdentity == "" {
		return 0, target, fmt.Errorf("VM has no active process identity")
	}
	id, alive, err := InspectProcess(l.PID)
	if err != nil || !alive || id != l.ProcessIdentity {
		return 0, target, fmt.Errorf("VM process no longer matches its lease")
	}
	if r.Settings.Display == "sdl" && l.DisplayName != "" {
		target = DisplayTarget{PID: l.PID, ProcessIdentity: id, Title: displayTitle(l.DisplayName)}
	}
	return r.Settings.SSHPort, target, nil
}
