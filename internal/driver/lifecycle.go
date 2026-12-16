package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Nwflower/reims-go/pkg/pluginsdk"
	"reims-linux/internal/poc"
)

func settings(base Settings, changes map[string]any) (Settings, error) {
	b, _ := json.Marshal(base)
	var fields map[string]any
	_ = json.Unmarshal(b, &fields)
	for k, v := range changes {
		// The host CLI sends these two generic size fields. Desktop schemas use
		// explicit MiB/GiB integer fields, with the same resulting settings.
		if k == "memory" || k == "disk_size" {
			text, ok := v.(string)
			if !ok {
				return base, fmt.Errorf("%s must be a size string", k)
			}
			n, err := parseSize(text, k == "memory")
			if err != nil {
				return base, err
			}
			if k == "memory" {
				k = "memory_mib"
			} else {
				k = "disk_gib"
			}
			if _, duplicate := changes[k]; duplicate {
				return base, fmt.Errorf("conflicting size aliases for %s", k)
			}
			v = n
		}
		if _, ok := fields[k]; !ok {
			return base, fmt.Errorf("unknown setting %q", k)
		}
		fields[k] = v
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return base, err
	}
	var s Settings
	if err := json.Unmarshal(b, &s); err != nil {
		return s, err
	}
	return s, nil
}

func parseSize(s string, memory bool) (int, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	multiplier := 1
	if strings.HasSuffix(s, "G") {
		s = strings.TrimSuffix(s, "G")
		if memory {
			multiplier = 1024
		}
	} else if memory && strings.HasSuffix(s, "M") {
		s = strings.TrimSuffix(s, "M")
	} else {
		return 0, fmt.Errorf("size must use G (or M for memory)")
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 1048576 {
		return 0, fmt.Errorf("invalid size")
	}
	return n * multiplier, nil
}

// loadSettings parses the request's pinned configuration without reading media.
// Start leaves content and existing-disk validation to the locked PreparePlan.
// Validation-only requests still use checkSettings for full content validation.
func (d *Driver) loadSettings(r Record) (poc.Config, error) {
	s := r.Settings
	if !filepath.IsAbs(s.RuntimeConfig) {
		return poc.Config{}, fmt.Errorf("runtime_config must be an absolute pinned configuration path")
	}
	if err := plainFile(s.RuntimeConfig); err != nil {
		return poc.Config{}, err
	}
	c, err := poc.LoadConfig(s.RuntimeConfig)
	if err != nil {
		return c, err
	}
	if s.Display != "sdl" && s.Display != "none" {
		return c, fmt.Errorf("display must be sdl or none")
	}
	if s.GraphicsRecovery != "" && s.GraphicsRecovery != "manual" && s.GraphicsRecovery != "auto_2d" {
		return c, fmt.Errorf("graphics_recovery must be manual or auto_2d (empty preserves manual recovery)")
	}
	if s.SSHPort != 0 && (s.SSHPort < 1024 || s.SSHPort > 65535) {
		return c, fmt.Errorf("ssh_port must be 0 (disabled) or 1024–65535")
	}
	return c, nil
}
func (d *Driver) checkSettings(r Record) (poc.Config, error) {
	c, err := d.loadSettings(r)
	if err != nil {
		return c, err
	}
	if err := d.validateRuntime(&c); err != nil {
		return c, err
	}
	_, err = poc.BuildPlan(c, r.options(d.root))
	return c, err
}
func (d *Driver) createRecord(req CreateRequest) (Record, error) {
	var r Record
	if req.DriverID != "" && req.DriverID != ID {
		return r, fmt.Errorf("foreign driver_id")
	}
	dir, err := d.dir(req.Name)
	if err != nil {
		return r, err
	}
	if req.Dir != "" && !strings.EqualFold(filepath.Clean(req.Dir), dir) {
		return r, fmt.Errorf("dir must be the plugin-owned directory %s; arbitrary roots and PoC import are unsupported", dir)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		return r, fmt.Errorf("VM directory exists or cannot be inspected; refusing adoption")
	}
	s, err := settings(Settings{RuntimeConfig: filepath.Join(filepath.Dir(d.root), "runtime.json"), CPUs: 4, MemoryMiB: 4096, DiskGiB: 64, GPU: "auto", Display: "sdl", GraphicsRecovery: "manual"}, req.Options)
	if err != nil {
		return r, err
	}
	if s.RuntimeConfig == "" {
		s.RuntimeConfig = filepath.Join(filepath.Dir(d.root), "runtime.json")
	}
	r = Record{Version: 1, DriverID: ID, Name: req.Name, Settings: s}
	// Apply the responsive presentation profile only to newly created WINQ
	// Alpha10 VMs. Old records retain zero/empty settings and identical flags.
	if c, err := d.loadSettings(r); err == nil && c.Profile == "winq-emu-alpha10" && c.Version == "11.0.0" {
		_, widthSet := req.Options["display_width"]
		_, heightSet := req.Options["display_height"]
		if !widthSet && !heightSet {
			r.Settings.DisplayWidth, r.Settings.DisplayHeight = 1920, 1080
		}
		if _, set := req.Options["sdl_scaling"]; !set {
			r.Settings.SDLScaling = "linear"
		}
	}
	if _, err := d.checkSettings(r); err != nil {
		return r, err
	}
	if err := d.checkPortReservation(r); err != nil {
		return r, err
	}
	return r, nil
}
func issue(err error) []Issue {
	if err == nil {
		return []Issue{}
	}
	return []Issue{{Field: "driver", Message: err.Error()}}
}
func (d *Driver) ValidateCreate(ctx context.Context, req CreateRequest) []Issue {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.createRecord(req)
	return issue(err)
}
func (d *Driver) Create(ctx context.Context, req CreateRequest) (string, error) {
	d.mu.lockCreate(req.Name, safeName.MatchString(req.Name) && !reserved.MatchString(req.Name))
	defer d.mu.Unlock()
	r, err := d.createRecord(req)
	if err != nil {
		return "", err
	}
	r.Token, err = randomToken()
	if err != nil {
		return "", err
	}
	dir, _ := d.dir(r.Name)
	if err = d.createInventoryDir(dir, r); err != nil {
		return "", err
	}
	if err = writeExclusive(filepath.Join(dir, ".reims-linux-owner"), []byte(r.Token)); err != nil {
		return "", errors.Join(err, d.rollbackUnpublished(r))
	}
	if err = d.save(r); err != nil {
		return "", errors.Join(err, d.rollbackUnpublished(r))
	}
	if err = writeExclusive(filepath.Join(dir, ".reims-go-driver"), []byte(ID)); err != nil {
		return "", err
	}
	c, err := d.loadSettings(r)
	if err != nil {
		return "", err
	}
	logPath, err := poc.Prepare(ctx, c, d.graphicsOptions(ctx, c, &r), d.services.Runner, io.Discard)
	if err != nil {
		if r.Graphics != nil {
			r.Graphics.Health, r.Graphics.FailureClass, r.Graphics.FailureReason = "preflight-failed", graphicsFailure(err.Error()), diagnosticReason(err.Error())
		}
		if saveErr := d.save(r); saveErr != nil {
			return dir, errors.Join(err, saveErr)
		}
		if logPath != "" {
			return dir, fmt.Errorf("VM preparation failed (log %s): %w", logPath, err)
		}
		return dir, err
	}
	r.Prepared = true
	return dir, d.save(r)
}
func writeExclusive(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	e := f.Close()
	if err != nil {
		return errors.Join(err, os.Remove(path))
	}
	if e != nil {
		return errors.Join(e, os.Remove(path))
	}
	return e
}

// Before the registry exists, roll back only our matching owner token and the
// now-empty directory. Unknown entries block removal rather than being adopted.
func (d *Driver) rollbackUnpublished(r Record) error {
	dir, err := d.dir(r.Name)
	if err != nil {
		return err
	}
	if err := plainDir(dir); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(dir, "driver.json")); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("create rollback refused: registry exists or cannot be inspected")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != ".reims-linux-owner" {
			return fmt.Errorf("create rollback refused unknown entry %q", entry.Name())
		}
		path := filepath.Join(dir, entry.Name())
		if err := poc.CheckWritableFile(path); err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil || string(b) != r.Token {
			return fmt.Errorf("create rollback ownership mismatch")
		}
	}
	if len(entries) > 0 {
		if err := d.remove(filepath.Join(dir, ".reims-linux-owner")); err != nil {
			return err
		}
	}
	return d.remove(dir)
}

func (d *Driver) names() ([]string, error) {
	if err := plainDir(d.root); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(d.root)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			return nil, fmt.Errorf("unexpected file in VM registry: %s", e.Name())
		}
		r, err := d.load(e.Name())
		if err != nil {
			if errors.Is(err, errDetached) {
				continue
			}
			return nil, fmt.Errorf("registry %s: %w", e.Name(), err)
		}
		names = append(names, r.Name)
	}
	sort.Strings(names)
	return names, nil
}
func (d *Driver) checkPortReservation(r Record) error {
	if r.Settings.SSHPort == 0 {
		return nil
	}
	names, err := d.names()
	if err != nil {
		return err
	}
	for _, name := range names {
		if name == r.Name {
			continue
		}
		peer, err := d.load(name)
		if err != nil {
			return err
		}
		if peer.Settings.SSHPort == r.Settings.SSHPort {
			return fmt.Errorf("SSH port %d reserved by VM %s", r.Settings.SSHPort, name)
		}
	}
	return nil
}

// reconcile trusts only the current host's authority. A different host instance
// cannot prove an old process exited: keep the lease and refuse destructive work.
func (d *Driver) running(ctx context.Context, r *Record) (bool, error) {
	if r.Lease != nil && r.Lease.Authority != d.services.Authority {
		return false, fmt.Errorf("host authority changed with an outstanding VM lease; verify old process exit before offline recovery")
	}
	running, err := d.services.Host.IsVMProcessRunningByRef(ctx, ref(r.Name))
	if ctxErr := ctx.Err(); ctxErr != nil {
		return false, ctxErr
	}
	if err != nil {
		return false, err
	}
	if !running && r.Lease != nil {
		if r.Lease.PID == 0 {
			return false, fmt.Errorf("interrupted spawn has unknown outcome; verify host process authority before offline recovery")
		}
		if err := d.retireLease(r); err != nil {
			return false, err
		}
	}
	if running && r.Lease == nil {
		return false, fmt.Errorf("host owns a process without this registry's lease; refusing adoption")
	}
	return running, nil
}

// retireLease is called only after this same host authority confirms the
// whole VM job is gone. It may then remove that lease's orphan socket; a socket
// with no trusted lease is never removed automatically.
func (d *Driver) retireLease(r *Record) error {
	if r.Lease == nil {
		return nil
	}
	if r.Lease.Authority != d.services.Authority {
		return fmt.Errorf("cannot retire a foreign host lease")
	}
	identity, alive, err := d.services.ProcessIdentity(r.Lease.PID)
	if err != nil {
		return fmt.Errorf("cannot confirm recorded process exit: %w", err)
	}
	if alive && (r.Lease.ProcessIdentity == "" || identity == r.Lease.ProcessIdentity) {
		return fmt.Errorf("broker no longer tracks the recorded live process; refusing orphan cleanup")
	}
	if st, err := os.Lstat(r.Lease.Socket); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("owned QMP path was replaced by a non-socket; refusing cleanup")
		}
		if err := os.Remove(r.Lease.Socket); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	r.Lease = nil
	return d.save(*r)
}
func (d *Driver) show(ctx context.Context, name string) (VMInfo, error) {
	r, err := d.load(name)
	if err != nil {
		return VMInfo{}, err
	}
	dir, _ := d.dir(name)
	v := VMInfo{Name: name, DriverID: ID, State: "stopped", CPUs: r.Settings.CPUs, Memory: fmt.Sprintf("%dM", r.Settings.MemoryMiB), DiskSummary: fmt.Sprintf("%dG QCOW2", r.Settings.DiskGiB), Directory: dir, DiskPath: filepath.Join(dir, "disk.qcow2"), Network: true, SSHPort: r.Settings.SSHPort, Capabilities: append([]string(nil), Capabilities...), GuestOS: pluginsdk.GuestOSInfo{Family: "linux", Arch: "x86_64"}, Phase: phase(r), DriverData: map[string]any{"settings": r.Settings}}
	v.DriverData["graphics"] = graphicsData(r)
	if r.Settings.SSHPort > 0 {
		v.Endpoints = []pluginsdk.VMEndpoint{{Kind: "ssh", Host: "127.0.0.1", Port: r.Settings.SSHPort, Ready: false}}
	}
	run, err := d.running(ctx, &r)
	if err != nil {
		v.State = "broken"
		v.DriverData["error"] = err.Error()
		return v, nil
	}
	if run {
		v.State = "running"
		if r.Lease.PID <= 0 {
			v.DriverData["qmp_error"] = "running VM job has no confirmed process identity; preserving pending lease"
			return v, nil
		}
		identity, alive, identityErr := d.services.ProcessIdentity(r.Lease.PID)
		if identityErr != nil || !alive || r.Lease.ProcessIdentity == "" || identity != r.Lease.ProcessIdentity {
			// The broker may still own children after QEMU exits, or the
			// parent PID may already identify an unrelated process. Keep
			// the job busy but never publish that PID or probe its QMP.
			v.DriverData["qmp_error"] = "recorded process identity unavailable or exited; broker may still own VM job children"
			if identityErr != nil {
				v.DriverData["qmp_error"] = fmt.Sprintf("recorded process identity unavailable: %v", identityErr)
			}
			return v, nil
		}
		pid := r.Lease.PID
		v.PID = &pid
		qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		ctl, err := d.services.Dial(qctx, r.Lease.Socket, r.Lease.PID)
		if err == nil {
			var status string
			status, err = ctl.Status(qctx)
			_ = ctl.Close()
			v.DriverData["qmp_status"] = status
		}
		cancel()
		if err != nil {
			v.DriverData["qmp_error"] = err.Error()
		}
	} else if err := plainFile(v.DiskPath); err != nil {
		v.State = "broken"
		v.DriverData["error"] = err.Error()
	}
	return v, nil
}
func (d *Driver) Show(ctx context.Context, name string) (VMInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.show(ctx, name)
}
func (d *Driver) setRecord(ctx context.Context, req SetRequest) (Record, error) {
	r, err := d.load(req.Name)
	if err != nil {
		return r, err
	}
	run, err := d.running(ctx, &r)
	if err != nil {
		return r, err
	}
	if run {
		return r, fmt.Errorf("settings require a stopped VM")
	}
	next, err := settings(r.Settings, req.Changes)
	if err != nil {
		return r, err
	}
	if next.DiskGiB != r.Settings.DiskGiB {
		return r, fmt.Errorf("disk_gib is creation-only; disk resize is not implemented")
	}
	if next.RuntimeConfig != r.Settings.RuntimeConfig {
		return r, fmt.Errorf("runtime_config is creation-only; firmware migration is not implemented")
	}
	r.Settings = next
	if _, err := d.checkSettings(r); err != nil {
		return r, err
	}
	if err := d.checkPortReservation(r); err != nil {
		return r, err
	}
	return r, nil
}
func (d *Driver) ValidateSet(ctx context.Context, req SetRequest) []Issue {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.setRecord(ctx, req)
	return issue(err)
}
func (d *Driver) Set(ctx context.Context, req SetRequest) error {
	d.mu.lockFor(req.Name)
	defer d.mu.Unlock()
	r, err := d.setRecord(ctx, req)
	if err != nil {
		return err
	}
	return d.save(r)
}

func (d *Driver) Start(ctx context.Context, name string) error {
	d.mu.lockFor(name)
	defer d.mu.Unlock()
	return d.start(ctx, name)
}
func (d *Driver) start(ctx context.Context, name string) error {
	r, err := d.load(name)
	if err != nil {
		return err
	}
	run, err := d.running(ctx, &r)
	if err != nil {
		return err
	}
	if run {
		// A broker-owned process may still be initializing or have failed QMP.
		// Retry readiness against that same lease, never spawn a replacement.
		err := d.ready(ctx, r)
		if err != nil {
			return errors.Join(err, d.graphicsFailed(ctx, &r, err, r.Lease == nil || r.Lease.PID <= 0))
		}
		return d.graphicsReady(r)
	}
	if err := d.checkPortReservation(r); err != nil {
		return err
	}
	c, err := d.loadSettings(r)
	if err != nil {
		return err
	}
	p, logPath, err := poc.PreparePlan(ctx, c, d.graphicsOptions(ctx, c, &r), d.services.Runner, io.Discard)
	if err != nil {
		if r.Graphics != nil {
			r.Graphics.Health, r.Graphics.FailureClass, r.Graphics.FailureReason = "preflight-failed", graphicsFailure(err.Error()), diagnosticReason(err.Error())
			if saveErr := d.save(r); saveErr != nil {
				return errors.Join(err, saveErr)
			}
		}
		if logPath != "" {
			return fmt.Errorf("VM preparation failed (log %s): %w", logPath, err)
		}
		return err
	}
	if !r.Prepared {
		r.Prepared = true
		if err := d.save(r); err != nil {
			return err
		}
	}
	if r.Settings.SSHPort != 0 {
		listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", r.Settings.SSHPort))
		if err != nil {
			return fmt.Errorf("SSH port conflict: %w", err)
		}
		_ = listener.Close()
	}
	socket := filepath.Join(p.VMDir, "qmp.sock")
	socketAddress, err := localSocketAddress(filepath.Dir(p.QEMU.Executable), socket)
	if err != nil {
		return err
	}
	if st, err := os.Lstat(socket); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("refusing to replace non-socket QMP path")
		}
		return fmt.Errorf("stale or unowned QMP socket exists; verify old process exit before offline socket recovery")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, name := range []string{"qemu.log", "serial.log"} {
		if err := poc.CheckWritableFile(filepath.Join(p.VMDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	r.Lease = &Lease{Authority: d.services.Authority, Socket: socket}
	if r.Graphics != nil {
		r.Graphics.ProcessLogs = nil
	}
	if r.Settings.Display == "sdl" {
		r.Lease.DisplayName = displayName(r.Name)
	}
	if err := d.save(r); err != nil {
		return err
	}
	args := append([]string(nil), p.QEMU.Args...)
	if r.Settings.Display == "sdl" {
		args = append(args, "-name", r.Lease.DisplayName)
	}
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-netdev" && r.Settings.SSHPort != 0 {
			args[i+1] += fmt.Sprintf(",hostfwd=tcp:127.0.0.1:%d-:22", r.Settings.SSHPort)
		}
	}
	// The socket inherits the private data directory's user/SYSTEM-only ACL.
	// Unix-domain QMP permits reconnecting after a sidecar crash, unlike QEMU's
	// Windows pipe backend which accepts just one connection.
	args = append(args, "-qmp", "unix:"+qemuEscape(socketAddress)+",server=on,wait=off", "-D", filepath.Join(p.VMDir, "qemu.log"), "-chardev", "file,id=serial,path="+qemuEscape(filepath.Join(p.VMDir, "serial.log")), "-serial", "chardev:serial")
	// The base plan disables serial; replace that option instead of adding two.
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-serial" && args[i+1] == "none" {
			args = append(args[:i], args[i+2:]...)
			break
		}
	}
	if command, err := json.Marshal(poc.Command{Executable: p.QEMU.Executable, Args: args}); err == nil {
		d.appendLog(logPath, "host launch arguments: %s", command)
	}
	if graphics, err := json.Marshal(r.Graphics); err == nil {
		d.appendLog(logPath, "graphics selection: %s; environment: %v", graphics, p.QEMUEnv)
	}
	d.appendLog(logPath, "requesting host/vm.spawn for VMRef %s/%s", ID, name)
	spawnCtx, spawnCancel := context.WithTimeout(ctx, 15*time.Second)
	pid, err := d.services.Host.SpawnVMProcessWithRef(spawnCtx, ref(name), p.QEMU.Executable, args, filepath.Dir(p.QEMU.Executable), p.QEMUEnv)
	spawnCancel()
	if err != nil {
		d.appendLog(logPath, "host/vm.spawn failed: %v", err)
		// These SDK errors are responses that reject dispatch/decoding before
		// the broker executes spawn. Generic -32000, timeouts and I/O errors do
		// not carry that guarantee. Even definite rejection needs a fresh host
		// no-process answer and no socket before the pending lease is retired.
		var rpcErr *pluginsdk.Error
		if errors.As(err, &rpcErr) && (rpcErr.Code == pluginsdk.InvalidParams || rpcErr.Code == pluginsdk.MethodNotFound) {
			checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			running, checkErr := d.services.Host.IsVMProcessRunningByRef(checkCtx, ref(name))
			cancel()
			if _, socketErr := os.Lstat(socket); checkErr == nil && !running && errors.Is(socketErr, os.ErrNotExist) {
				r.Lease = nil
				if saveErr := d.save(r); saveErr != nil {
					return errors.Join(err, fmt.Errorf("cannot retire rejected spawn lease: %w", saveErr))
				}
			}
		}
		return errors.Join(fmt.Errorf("host VM launch failed (log %s): %w", logPath, err), d.graphicsFailed(ctx, &r, err, true))
	}
	r.Lease.PID = pid
	if output, ok := d.services.Host.(interface{ VMProcessOutputDir(int) string }); ok && r.Graphics != nil {
		if dir := output.VMProcessOutputDir(pid); dir != "" {
			r.Graphics.ProcessLogs = &ProcessLogs{Dir: dir, PID: pid}
		}
	}
	// The broker may have spent time launching before replying. Starting the
	// grace here conservatively underestimates the guest's actual boot age.
	r.Lease.LaunchedAt = time.Now()
	identity, _, identityErr := d.services.ProcessIdentity(pid)
	r.Lease.ProcessIdentity = identity
	if err := d.save(r); err != nil {
		return err
	}
	if identityErr != nil {
		failure := fmt.Errorf("spawned process retained but identity unavailable: %w", identityErr)
		return errors.Join(failure, d.graphicsFailed(ctx, &r, failure, false))
	}
	d.appendLog(logPath, "host owns VMRef %s/%s pid=%d", ID, name, pid)
	if err := d.ready(ctx, r); err != nil {
		d.appendLog(logPath, "VM startup readiness failed; VM kept under host authority: %v", err)
		return errors.Join(fmt.Errorf("VM startup readiness failed (pid %d; log %s): %w", pid, logPath, err), d.graphicsFailed(ctx, &r, err, false))
	}
	return d.graphicsReady(r)
}

func (d *Driver) ready(ctx context.Context, r Record) error {
	if r.Lease == nil || r.Lease.PID <= 0 {
		return fmt.Errorf("running VM has no confirmed process identity; preserving pending lease")
	}
	qctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ctl, err := d.services.Dial(qctx, r.Lease.Socket, r.Lease.PID)
	if err != nil {
		return err
	}
	defer ctl.Close()
	status, err := ctl.Status(qctx)
	if err != nil {
		return err
	}
	if status != "running" {
		return fmt.Errorf("QMP startup state %q; VM retained, use explicit force stop if needed", status)
	}
	return d.restoreDisplay(ctx, r)
}
func qemuEscape(s string) string { return strings.ReplaceAll(s, ",", ",,") }
func (d *Driver) appendLog(path, format string, args ...any) {
	if err := plainFile(path); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err == nil {
		defer f.Close()
		copyOutput(f, format+"\n", args...)
	}
}

func (d *Driver) Stop(ctx context.Context, name string, force bool) error {
	d.mu.lockFor(name, "stopping")
	defer d.mu.Unlock()
	return d.stop(ctx, name, force)
}
func (d *Driver) stop(ctx context.Context, name string, force bool) error {
	started := time.Now()
	grace := max(d.services.BootGrace, 0)
	if force {
		grace = 0
	}
	// Reserve a separate shutdown budget after boot grace, including QMP
	// connect/negotiation. Every host call also has a bounded individual wait.
	ctx, cancel := context.WithTimeout(ctx, grace+5*time.Second+d.services.ShutdownTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	r, err := d.load(name)
	if err != nil {
		return err
	}
	checkRunning := func() (bool, error) {
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return d.running(check, &r)
	}
	run, err := checkRunning()
	if err != nil {
		return err
	}
	if !run {
		return nil
	}
	if !force && grace > 0 && !r.Lease.LaunchedAt.IsZero() {
		until := r.Lease.LaunchedAt.Add(grace)
		// Persisted wall time may be in the future after a clock adjustment.
		// Never wait longer than one grace interval in this operation.
		if limit := started.Add(grace); until.After(limit) {
			until = limit
		}
		if remaining := time.Until(until); remaining > 0 {
			// Convert persisted wall-clock age to a monotonic wait. Clock
			// changes during this operation must not extend boot grace.
			until = time.Now().Add(remaining)
			timer := time.NewTimer(remaining)
			defer timer.Stop()
			poll := time.NewTicker(100 * time.Millisecond)
			defer poll.Stop()
			for {
				select {
				case <-ctx.Done():
					return fmt.Errorf("boot grace interrupted; VM retained, no force fallback: %w", ctx.Err())
				case <-timer.C:
				case <-poll.C:
				}
				// Check even at the grace boundary, but a query that crosses
				// that boundary already provides this confirmation. Do not
				// make a redundant final query before the single ACPI press.
				run, err = checkRunning()
				if err != nil || !run {
					return err
				}
				if !time.Now().Before(until) {
					break
				}
			}
		}
	}
	// Legacy leases have unknown launch age and retain their single-request
	// behavior. This fixed grace is a mitigation, not guest readiness or an
	// acknowledgement: neither POWERDOWN nor query-status proves that.
	wait, waitCancel := context.WithTimeout(ctx, d.services.ShutdownTimeout)
	defer waitCancel()
	if err := wait.Err(); err != nil {
		return err
	}
	if force {
		if err := d.services.Host.StopVMProcessByRef(wait, ref(name)); err != nil {
			return err
		}
	} else {
		qctx, cancel := context.WithTimeout(wait, 5*time.Second)
		ctl, err := d.services.Dial(qctx, r.Lease.Socket, r.Lease.PID)
		if err == nil {
			err = qctx.Err()
			if err == nil {
				// Exactly one press. A long ordered guest shutdown must never
				// trigger another press or an automatic force fallback.
				err = ctl.Powerdown(qctx)
			}
			_ = ctl.Close()
		}
		cancel()
		if err != nil {
			return err
		}
	}
	for {
		check, cancel := context.WithTimeout(wait, 5*time.Second)
		run, err := d.services.Host.IsVMProcessRunningByRef(check, ref(name))
		checkErr := check.Err()
		cancel()
		if wait.Err() != nil {
			return fmt.Errorf("shutdown timed out; VM retained, no force fallback: %w", wait.Err())
		}
		if checkErr != nil {
			return fmt.Errorf("cannot confirm VM exit; VM retained, no force fallback: %w", checkErr)
		}
		if err != nil {
			return err
		}
		if !run {
			return d.retireLease(&r)
		}
		select {
		case <-wait.Done():
			return fmt.Errorf("shutdown timed out; VM retained, no force fallback: %w", wait.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Restart follows the host lifecycle contract: graceful Stop then Start. It does
// not issue a recursive host/vm.restart request while holding the VM lock.
func (d *Driver) Restart(ctx context.Context, name string) error {
	d.mu.lockFor(name, "stopping")
	defer d.mu.Unlock()
	if err := d.stop(ctx, name, false); err != nil {
		return err
	}
	return d.start(ctx, name)
}

func (d *Driver) Delete(ctx context.Context, name string, keepFiles bool) error {
	d.mu.lockFor(name, "stopping")
	defer d.mu.Unlock()
	r, err := d.load(name)
	if err != nil {
		return err
	}
	run, err := d.running(ctx, &r)
	if err != nil {
		return err
	}
	if run {
		return fmt.Errorf("cannot delete a running VM; stop it first")
	}
	if keepFiles {
		d.deletingInventory(r)
		r.Detached = true
		return d.save(r)
	}
	dir, err := d.dir(name)
	if err != nil {
		return err
	}
	if err := plainDir(dir); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	// Validate every entry first. No recursion and no arbitrary extension rule:
	// an unknown file or unfinished PoC lock blocks removal and preserves data.
	allowed := map[string]bool{"driver.json": true, ".reims-linux-owner": true, ".reims-go-driver": true, "vm.json": true, "disk.qcow2": true, "firmware.fd": true, "vars.fd": true, "qemu.log": true, "serial.log": true}
	for _, e := range entries {
		n := e.Name()
		if n == "qmp.sock" {
			st, err := os.Lstat(filepath.Join(dir, n))
			if err != nil || st.Mode()&os.ModeSocket == 0 {
				return fmt.Errorf("invalid QMP socket during deletion")
			}
			continue
		}
		if !allowed[n] && !(strings.HasPrefix(n, "run-") && strings.HasSuffix(n, ".log")) {
			return fmt.Errorf("refusing deletion: unrecognized owned-directory entry %q", n)
		}
		if err := poc.CheckWritableFile(filepath.Join(dir, n)); err != nil {
			return err
		}
	}
	identity, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	// Ownership metadata is removed last so an interrupted delete can be retried.
	d.deletingInventory(r)
	for _, e := range entries {
		if e.Name() == "driver.json" || e.Name() == ".reims-linux-owner" {
			continue
		}
		if err := d.remove(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	if err := d.remove(filepath.Join(dir, "driver.json")); err != nil {
		return err
	}
	if err := d.remove(filepath.Join(dir, ".reims-linux-owner")); err != nil {
		return errors.Join(err, d.restoreDeleteRegistration(r))
	}
	if err := d.removeVMDir(ctx, dir, identity); err != nil {
		if current, statErr := os.Lstat(dir); statErr != nil || !os.SameFile(identity, current) {
			return errors.Join(err, fmt.Errorf("delete rollback refused changed VM directory"), statErr)
		}
		return errors.Join(err, d.restoreDeleteRegistration(r))
	}
	return nil
}

// Windows can report ERROR_DIR_NOT_EMPTY while a previously removed name
// is still pending deletion. Retry only the original directory, never its
// contents. A persistent foreign entry must still block finalization.
func (d *Driver) removeVMDir(ctx context.Context, dir string, identity os.FileInfo) error {
	for attempt := 0; ; attempt++ {
		if err := plainDir(dir); err != nil {
			return err
		}
		current, err := os.Lstat(dir)
		if err != nil || !os.SameFile(identity, current) {
			return errors.Join(fmt.Errorf("VM directory changed during deletion"), err)
		}
		err = d.remove(dir)
		if runtime.GOOS != "windows" || attempt >= 5 || !errors.Is(err, syscall.Errno(145)) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), err)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// A returned finalization error restores a loadable registration so Delete can
// be retried. This does not recreate disks or erase entries that raced removal.
func (d *Driver) restoreDeleteRegistration(r Record) error {
	dir, err := d.dir(r.Name)
	if err != nil {
		return err
	}
	if err := plainDir(dir); err != nil {
		return err
	}
	registry := filepath.Join(dir, "driver.json")
	if _, err := os.Lstat(registry); err == nil {
		return fmt.Errorf("delete rollback refuses a newly appeared registry")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	owner := filepath.Join(dir, ".reims-linux-owner")
	if err := poc.CheckWritableFile(owner); errors.Is(err, os.ErrNotExist) {
		if err := writeExclusive(owner, []byte(r.Token)); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		b, err := os.ReadFile(owner)
		if err != nil || string(b) != r.Token {
			return fmt.Errorf("delete rollback ownership mismatch")
		}
	}
	return d.save(r)
}
func (d *Driver) Phase(ctx context.Context, name string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r, err := d.load(name)
	return phase(r), err
}
func (d *Driver) Logs(ctx context.Context, name string, serial bool) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, err := d.load(name); err != nil {
		return "", err
	}
	dir, _ := d.dir(name)
	paths := []string{filepath.Join(dir, "qemu.log")}
	if serial {
		paths = []string{filepath.Join(dir, "serial.log")}
	} else {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return "", err
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "run-") && strings.HasSuffix(e.Name(), ".log") {
				paths = append(paths, filepath.Join(dir, e.Name()))
			}
		}
	}
	var result strings.Builder
	for _, path := range paths {
		if err := plainFile(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return "", err
		}
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		st, err := f.Stat()
		if err != nil {
			f.Close()
			return "", err
		}
		if st.Size() > 256<<10 {
			_, _ = f.Seek(st.Size()-(256<<10), io.SeekStart)
		}
		b, err := io.ReadAll(io.LimitReader(f, 256<<10))
		f.Close()
		if err != nil {
			return "", err
		}
		result.WriteString(filepath.Base(path) + "\n")
		result.Write(b)
		if result.Len() > 1<<20 {
			break
		}
	}
	return result.String(), nil
}
