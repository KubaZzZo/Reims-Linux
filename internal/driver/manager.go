package driver

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Keep VM operations in the owning sidecar. The manager has only two requests
// over inherited pipes, with no network listener or registry write access.
type managerRequest struct {
	Action, Name, Ports string
	SSH                 int
}
type managerVM struct {
	Name, State, Directory, Ports string
	SSH                           int
}
type managerReply struct {
	VMs   []managerVM
	Error string
}

func (d *Driver) managerCall(q managerRequest) (managerReply, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var r managerReply
	switch q.Action {
	case "list":
	case "ports":
		err := d.Set(ctx, SetRequest{Name: q.Name, Changes: map[string]any{"port_forwards": q.Ports, "ssh_port": q.SSH}})
		if err != nil {
			return r, err
		}
	default:
		return r, errors.New("unknown manager request")
	}
	vms, err := d.List(ctx)
	if err != nil {
		return r, err
	}
	for _, vm := range vms {
		settings, ok := vm.DriverData["settings"].(Settings)
		if !ok {
			return r, errors.New("missing VM settings")
		}
		r.VMs = append(r.VMs, managerVM{vm.Name, vm.State, vm.Directory, settings.PortForwards, vm.SSHPort})
	}
	return r, nil
}

func (d *Driver) serveManager(in io.Reader, out io.Writer) {
	scan := bufio.NewScanner(in)
	enc := json.NewEncoder(out)
	for scan.Scan() {
		var q managerRequest
		if json.Unmarshal(scan.Bytes(), &q) != nil {
			return
		}
		r, err := d.managerCall(q)
		if err != nil {
			r.Error = err.Error()
		}
		if enc.Encode(r) != nil {
			return
		}
	}
}

// Bound to the matching companion build by scripts/stage1.ps1 package.
var desktopHashes string

func checkDesktop(dir, hashes string) error {
	files := []string{"reims-manager.exe", "reims-share.exe", "reims-tools.exe", "reims-guest", "reims-share"}
	sums := strings.Split(hashes, ",")
	if len(sums) != len(files) {
		return errors.New("use stage1.ps1 package to build the desktop integration")
	}
	if err := plainDir(dir); err != nil {
		return fmt.Errorf("install matching desktop tools in %s: %w", dir, err)
	}
	for i, name := range files {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return err
		}
		if fmt.Sprintf("%X", h.Sum(nil)) != sums[i] {
			return fmt.Errorf("desktop tool version mismatch: %s", name)
		}
	}
	return nil
}

func (d *Driver) openManager(name string) (any, error) {
	dir := filepath.Join(filepath.Dir(d.root), "desktop")
	if err := checkDesktop(dir, desktopHashes); err != nil {
		return nil, err
	}
	cmd := exec.Command(filepath.Join(dir, "reims-manager.exe"), name)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("launch Linux manager from full plugin package: %w", err)
	}
	go func() {
		d.serveManager(out, in)
		in.Close()
		out.Close()
		_ = cmd.Wait()
	}()
	return map[string]any{"pid": cmd.Process.Pid}, nil
}
