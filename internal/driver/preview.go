package driver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Nwflower/reims-go/pkg/pluginsdk"
)

var frameName = regexp.MustCompile("^console-[0-9]+[.]frame$")

func (d *Driver) capture(ctx context.Context, name, path string) error {
	// The host reserves an empty file in <data root>/tmp for each request.
	tmp := filepath.Join(d.root, "..", "..", "..", "..", "tmp")
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Dir(path), tmp) || !frameName.MatchString(filepath.Base(path)) {
		return fmt.Errorf("invalid console frame path")
	}
	if err := plainFile(path); err != nil {
		return err
	}
	if st, err := os.Stat(path); err != nil || st.Size() != 0 {
		return fmt.Errorf("expected an empty console frame")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	d.mu.Lock()
	defer d.mu.Unlock()
	r, err := d.load(name)
	if err != nil {
		return err
	}
	live, err := d.running(ctx, &r)
	if err != nil {
		return err
	}
	if !live || r.Lease == nil || r.Lease.PID <= 0 {
		return fmt.Errorf("VM is not running")
	}
	id, alive, err := d.services.ProcessIdentity(r.Lease.PID)
	if err != nil || !alive || id == "" || id != r.Lease.ProcessIdentity {
		return fmt.Errorf("cannot confirm VM process identity")
	}
	if r.Lease.DisplayName != "" {
		target := DisplayTarget{PID: r.Lease.PID, ProcessIdentity: id, Title: displayTitle(r.Lease.DisplayName)}
		if frame, err := target.WindowFrame(); err == nil {
			return os.WriteFile(path, frame, 0600)
		}
	}
	ctl, err := d.services.Dial(ctx, r.Lease.Socket, r.Lease.PID)
	if err != nil {
		return err
	}
	defer ctl.Close()
	screen, ok := ctl.(interface {
		ScreenDump(context.Context, string) error
	})
	if !ok {
		return fmt.Errorf("screen capture unavailable")
	}
	return screen.ScreenDump(ctx, path)
}

var ubuntuMedia = regexp.MustCompile("(?i)^ubuntu-([0-9]{2}[.](?:04|10))(?:[.][0-9]+)*-(?:desktop|live-server|server)-amd64[.]iso$")

// Older records lose the ISO path when the installer is ejected. A verified
// installation media filename may be retained alongside the VM metadata.
func guestSystem(dir, iso string) pluginsdk.GuestOSInfo {
	info := pluginsdk.GuestOSInfo{Family: "linux", Arch: "x86_64"}
	path := filepath.Join(dir, "install-media.txt")
	if plainFile(path) == nil {
		if st, err := os.Stat(path); err == nil && st.Size() <= 256 {
			if b, err := os.ReadFile(path); err == nil {
				iso = strings.TrimSpace(string(b))
			}
		}
	}
	if m := ubuntuMedia.FindStringSubmatch(filepath.Base(iso)); m != nil {
		info.Distro = "Ubuntu"
		info.Version = m[1]
	}
	return info
}
