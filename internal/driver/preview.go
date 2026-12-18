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
	reserved, err := os.Stat(path)
	if err != nil || reserved.Size() != 0 {
		return fmt.Errorf("expected an empty console frame")
	}
	return d.captureReserved(ctx, name, path, reserved)
}

func (d *Driver) captureReserved(ctx context.Context, name, path string, reserved os.FileInfo) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if !d.mu.TryLock() {
		return fmt.Errorf("VM lifecycle busy")
	}
	r, err := d.load(name)
	d.mu.Unlock()
	if err != nil {
		return err
	}
	l := r.Lease
	if l == nil || l.Authority != d.services.Authority || l.PID <= 0 || l.ProcessIdentity == "" {
		return fmt.Errorf("VM has no owned display process")
	}
	live, err := d.services.Host.IsVMProcessRunningByRef(ctx, ref(name))
	if err != nil {
		return err
	}
	id, alive, err := d.services.ProcessIdentity(l.PID)
	if err != nil || !live || !alive || id != l.ProcessIdentity {
		return fmt.Errorf("cannot confirm VM process identity")
	}
	// Stage both backends privately. A stop, restart or expired request must
	// never publish a late frame into the host's reserved destination.
	f, err := os.CreateTemp(filepath.Dir(path), "linux-preview-*.ppm")
	if err != nil {
		return err
	}
	stage := f.Name()
	defer os.Remove(stage)
	if err := f.Close(); err != nil {
		return err
	}
	if err := d.collectFrame(ctx, *l, stage); err != nil {
		return err
	}
	if !d.mu.TryLock() {
		return fmt.Errorf("VM lifecycle busy")
	}
	defer d.mu.Unlock()
	current, err := d.load(name)
	if err != nil || current.Token != r.Token || current.Lease == nil || *current.Lease != *l {
		return fmt.Errorf("VM changed during capture")
	}
	id, alive, err = d.services.ProcessIdentity(l.PID)
	if err != nil || !alive || id != l.ProcessIdentity {
		return fmt.Errorf("VM process changed during capture")
	}
	if st, err := os.Lstat(path); err != nil || !os.SameFile(st, reserved) || st.Size() != 0 {
		return fmt.Errorf("console destination changed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(stage, path)
}

func (d *Driver) collectFrame(ctx context.Context, lease Lease, stage string) error {
	// PrintWindow is synchronous and cannot be cancelled. Allow one outstanding
	// call per driver, leaving time for QMP if the SDL thread is unresponsive.
	if lease.DisplayName != "" && d.windowCapture.TryLock() {
		frames := make(chan []byte, 1)
		go func() {
			defer d.windowCapture.Unlock()
			target := DisplayTarget{PID: lease.PID, ProcessIdentity: lease.ProcessIdentity, Title: displayTitle(lease.DisplayName)}
			frame, err := d.services.WindowFrame(target)
			if err == nil {
				frames <- frame
			}
			close(frames)
		}()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case frame := <-frames:
			if len(frame) > 0 {
				return os.WriteFile(stage, frame, 0600)
			}
		case <-time.After(time.Second):
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ctl, err := d.services.Dial(ctx, lease.Socket, lease.PID)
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
	return screen.ScreenDump(ctx, stage)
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
