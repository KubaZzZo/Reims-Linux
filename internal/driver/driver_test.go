package driver

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Nwflower/reims-go/pkg/drivertest"
	"github.com/Nwflower/reims-go/pkg/pluginsdk"
	"reims-linux/internal/poc"
	"reims-linux/internal/testutil"
)

// All dependencies below are synthetic; public drivertest is the real upstream
// suite, but this in-process test is not acceptance by a running Reims-Go host.
type testHost struct {
	mu       sync.Mutex
	running  map[string]bool
	args     []string
	env      []string
	refs     []pluginsdk.VMRef
	stops    int
	spawnErr error
	spawns   int
}

func (h *testHost) SpawnVMProcessWithRef(_ context.Context, r pluginsdk.VMRef, _ string, args []string, _ string, env []string) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.args = append([]string(nil), args...)
	h.env = append([]string(nil), env...)
	h.spawns++
	h.refs = append(h.refs, r)
	if h.spawnErr != nil {
		return 0, h.spawnErr
	}
	h.running[r.Name] = true
	return 41000 + len(h.refs), nil
}

type readinessControl struct {
	status string
	err    error
}

func (c readinessControl) Status(context.Context) (string, error) { return c.status, c.err }
func (c readinessControl) Powerdown(context.Context) error        { return nil }
func (c readinessControl) Close() error                           { return nil }

func TestStartRetriesReadinessWithoutRespawn(t *testing.T) {
	for _, initial := range []string{"dial", "status", "paused"} {
		t.Run(initial, func(t *testing.T) {
			d, h, req := fixture(t)
			ctx := context.Background()
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			attempt := 0
			d.services.Dial = func(context.Context, string, int) (Control, error) {
				attempt++
				if initial == "dial" {
					return nil, errors.New("QMP greeting unavailable")
				}
				if initial == "status" {
					return readinessControl{err: errors.New("QMP status failed")}, nil
				}
				return readinessControl{status: "paused"}, nil
			}
			for i := 0; i < 2; i++ {
				if err := d.Start(ctx, req.Name); err == nil {
					t.Fatalf("readiness failure %d returned success", i)
				}
				r, err := d.load(req.Name)
				if err != nil || r.Lease == nil || r.Lease.PID <= 0 || !h.running[req.Name] {
					t.Fatalf("lost running lease: %+v %v", r, err)
				}
			}
			if h.spawns != 1 || attempt != 2 {
				t.Fatalf("spawns=%d readiness=%d", h.spawns, attempt)
			}
			d.services.Dial = func(context.Context, string, int) (Control, error) {
				attempt++
				return readinessControl{status: "running"}, nil
			}
			if err := d.Start(ctx, req.Name); err != nil {
				t.Fatal(err)
			}
			if h.spawns != 1 || attempt != 3 {
				t.Fatalf("ready retry spawns=%d readiness=%d", h.spawns, attempt)
			}
		})
	}
}

func TestSpawnRejectionVersusUnknownDelivery(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		clear bool
	}{
		{"invalid-params", &pluginsdk.Error{Code: pluginsdk.InvalidParams, Message: "unknown fields"}, true},
		{"method-not-found", &pluginsdk.Error{Code: pluginsdk.MethodNotFound, Message: "unsupported"}, true},
		{"broker-failure", &pluginsdk.Error{Code: -32000, Message: "spawn failed"}, false},
		{"deadline", context.DeadlineExceeded, false},
		{"io", io.ErrUnexpectedEOF, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, h, req := fixture(t)
			ctx := context.Background()
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			h.spawnErr = tc.err
			if err := d.Start(ctx, req.Name); !errors.Is(err, tc.err) || !strings.Contains(err.Error(), "run-") {
				t.Fatalf("spawn error identity or diagnostic path lost: %v", err)
			}
			r, err := d.load(req.Name)
			if err != nil {
				t.Fatal(err)
			}
			if (r.Lease == nil) != tc.clear {
				t.Fatalf("lease=%+v clear=%v", r.Lease, tc.clear)
			}
			if tc.clear {
				h.spawnErr = nil
				if err := d.Start(ctx, req.Name); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := d.Start(ctx, req.Name); err == nil {
					t.Fatal("unknown delivery retried spawn")
				}
				if h.spawns != 1 {
					t.Fatal("unknown delivery spawned twice")
				}
			}
		})
	}
}

func TestCreatePublicationFailureRollsBackOnlyOwnedEntries(t *testing.T) {
	d, _, req := fixture(t)
	ctx := context.Background()
	d.rename = func(string, string) error { return errors.New("injected registry publication failure") }
	if _, err := d.Create(ctx, req); err == nil {
		t.Fatal("publication failure hidden")
	}
	dir, _ := d.dir(req.Name)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("unpublished create directory remained: %v", err)
	}
	d.rename = os.Rename
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatalf("create could not retry: %v", err)
	}
	r := Record{Name: "incomplete", Token: "synthetic-owner"}
	incomplete, _ := d.dir(r.Name)
	if err := os.Mkdir(incomplete, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeExclusive(filepath.Join(incomplete, ".reims-linux-owner"), []byte(r.Token)); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(incomplete, "foreign.txt")
	if err := os.WriteFile(foreign, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := d.rollbackUnpublished(r); err == nil {
		t.Fatal("rollback removed unknown contents")
	}
	if b, err := os.ReadFile(foreign); err != nil || string(b) != "preserve" {
		t.Fatal("foreign file lost")
	}
}

func TestDeleteFinalizationFailureRestoresRetryableRegistration(t *testing.T) {
	for _, stage := range []string{"owner", "directory"} {
		t.Run(stage, func(t *testing.T) {
			d, _, req := fixture(t)
			ctx := context.Background()
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			dir, _ := d.dir(req.Name)
			failPath := dir
			if stage == "owner" {
				failPath = filepath.Join(dir, ".reims-linux-owner")
			}
			d.remove = func(path string) error {
				if path == failPath {
					return errors.New("injected finalization failure")
				}
				return os.Remove(path)
			}
			if err := d.Delete(ctx, req.Name, false); err == nil {
				t.Fatal("delete failure hidden")
			}
			if _, err := d.load(req.Name); err != nil {
				t.Fatalf("delete is not retryable: %v", err)
			}
			d.remove = os.Remove
			if err := d.Delete(ctx, req.Name, false); err != nil {
				t.Fatalf("delete retry: %v", err)
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatalf("directory retained: %v", err)
			}
		})
	}
}

func TestEjectActionRequiresStoppedVMAndClearsBothFields(t *testing.T) {
	d, _, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	a := &Adapter{driver: d}
	raw := json.RawMessage(`{"vm_name":"ubuntu","action":"eject"}`)
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := a.handle(ctx, "invokeAction", raw); err == nil {
		t.Fatal("running ISO eject accepted")
	}
	r, err := d.load(req.Name)
	if err != nil || r.Settings.ISO == "" || r.Settings.ISOSHA256 == "" {
		t.Fatal("failed running eject changed media")
	}
	if err := d.Stop(ctx, req.Name, true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.handle(ctx, "invokeAction", raw); err != nil {
		t.Fatal(err)
	}
	r, err = d.load(req.Name)
	if err != nil || r.Settings.ISO != "" || r.Settings.ISOSHA256 != "" || phase(r) != "normal" {
		t.Fatalf("eject left media: %+v %v", r, err)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatalf("disk boot after eject: %v", err)
	}
}

func TestWizardOmittedDefaultsAndExplicitBlankMedia(t *testing.T) {
	d, _, req := fixture(t)
	b, err := os.ReadFile(req.Options["runtime_config"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(d.root), "runtime.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	for _, options := range []map[string]any{nil, {"runtime_config": "", "iso": "", "iso_sha256": ""}} {
		r, err := d.createRecord(CreateRequest{DriverID: ID, Name: "wizard", Options: options})
		if err != nil {
			t.Fatal(err)
		}
		if r.Settings.CPUs != 4 || r.Settings.MemoryMiB != 4096 || r.Settings.DiskGiB != 64 || r.Settings.GPU != "auto" || r.Settings.Display != "sdl" || r.Settings.SSHPort != 0 || phase(r) != "normal" {
			t.Fatalf("wizard defaults: %+v", r.Settings)
		}
	}
}

func TestDeleteRollbackPreservesNewUnknownEntries(t *testing.T) {
	d, _, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	dir, _ := d.dir(req.Name)
	d.remove = func(path string) error {
		if path == dir {
			if err := os.WriteFile(filepath.Join(dir, "foreign.txt"), []byte("preserve"), 0600); err != nil {
				return err
			}
			return errors.New("directory gained foreign contents")
		}
		return os.Remove(path)
	}
	if err := d.Delete(ctx, req.Name, false); err == nil {
		t.Fatal("unexpected delete success")
	}
	if _, err := d.load(req.Name); err != nil {
		t.Fatalf("registration not restored: %v", err)
	}
	d.remove = os.Remove
	if err := d.Delete(ctx, req.Name, false); err == nil {
		t.Fatal("retry deleted unknown contents")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "foreign.txt")); err != nil || string(b) != "preserve" {
		t.Fatal("foreign data modified")
	}
}
func (h *testHost) StopVMProcessByRef(_ context.Context, r pluginsdk.VMRef) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stops++
	h.running[r.Name] = false
	h.refs = append(h.refs, r)
	return nil
}
func (h *testHost) IsVMProcessRunningByRef(_ context.Context, r pluginsdk.VMRef) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refs = append(h.refs, r)
	return h.running[r.Name], nil
}

type testControl struct {
	host *testHost
	name string
	hang bool
}

func (c testControl) Status(context.Context) (string, error) { return "running", nil }
func (c testControl) Close() error                           { return nil }
func (c testControl) Powerdown(context.Context) error {
	if !c.hang {
		c.host.mu.Lock()
		c.host.running[c.name] = false
		c.host.mu.Unlock()
	}
	return nil
}

type syntheticRunner struct{}

type runnerFunc func(context.Context, poc.Command, io.Writer) error

func (f runnerFunc) Run(ctx context.Context, c poc.Command, w io.Writer) error { return f(ctx, c, w) }

func TestStartValidatesContentOnlyAfterTakingVMLock(t *testing.T) {
	for _, input := range []string{"iso", "qemu"} {
		t.Run(input, func(t *testing.T) {
			d, h, req := fixture(t)
			ctx := context.Background()
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			path := req.Options["iso"].(string)
			if input == "qemu" {
				c, err := poc.LoadConfig(req.Options["runtime_config"].(string))
				if err != nil {
					t.Fatal(err)
				}
				path = c.QEMU
			}
			if err := os.WriteFile(path, []byte("changed after create"), 0600); err != nil {
				t.Fatal(err)
			}
			dir, _ := d.dir(req.Name)
			lock := filepath.Join(dir, ".lock")
			if err := os.Mkdir(lock, 0700); err != nil {
				t.Fatal(err)
			}
			// The lock must reject this attempt before any content digest, even
			// though both the persisted ISO/runtime path and hash are available.
			if err := d.Start(ctx, req.Name); err == nil || !strings.Contains(err.Error(), lock) || strings.Contains(err.Error(), "SHA-256") {
				t.Fatalf("content validated before VM lock: %v", err)
			}
			if err := os.Remove(lock); err != nil {
				t.Fatal(err)
			}
			if err := d.Start(ctx, req.Name); err == nil || !strings.Contains(err.Error(), "SHA-256") || !strings.Contains(err.Error(), "run-") {
				t.Fatalf("locked validation did not reject changed content with a diagnostic path: %v", err)
			}
			logs, err := d.Logs(ctx, req.Name, false)
			if err != nil || !strings.Contains(logs, "SHA-256") {
				t.Fatalf("locked validation failure not retained: %s %v", logs, err)
			}
			if h.spawns != 0 {
				t.Fatal("unvalidated content was spawned")
			}
		})
	}
}

func TestValidationRequestsRecheckContentAndStartDoesNotCache(t *testing.T) {
	for _, input := range []string{"iso", "qemu", "qemu-img", "firmware"} {
		t.Run(input, func(t *testing.T) {
			d, h, req := fixture(t)
			ctx := context.Background()
			if issues := d.ValidateCreate(ctx, req); len(issues) != 0 {
				t.Fatal(issues)
			}
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			set := SetRequest{Name: req.Name, Changes: map[string]any{"cpus": 3}}
			if issues := d.ValidateSet(ctx, set); len(issues) != 0 {
				t.Fatal(issues)
			}
			c, err := poc.LoadConfig(req.Options["runtime_config"].(string))
			if err != nil {
				t.Fatal(err)
			}
			path := map[string]string{"iso": req.Options["iso"].(string), "qemu": c.QEMU, "qemu-img": c.QEMUImg, "firmware": c.Firmware.Code}[input]
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			changed := append([]byte(nil), original...)
			changed[0] ^= 1 // Preserve size and ISO9660 header, invalidate only the digest.
			peer := req
			peer.Name = "peer"
			for attempt := 0; attempt < 2; attempt++ {
				if err := os.WriteFile(path, changed, 0600); err != nil {
					t.Fatal(err)
				}
				if issues := d.ValidateCreate(ctx, peer); len(issues) == 0 || !strings.Contains(issues[0].Message, "SHA-256") {
					t.Fatalf("validateCreate reused old content: %+v", issues)
				}
				if issues := d.ValidateSet(ctx, set); len(issues) == 0 || !strings.Contains(issues[0].Message, "SHA-256") {
					t.Fatalf("validateSet reused old content: %+v", issues)
				}
				if err := d.Start(ctx, req.Name); err == nil || !strings.Contains(err.Error(), "SHA-256") {
					t.Fatalf("start reused old content: %v", err)
				}
				if err := os.WriteFile(path, original, 0600); err != nil {
					t.Fatal(err)
				}
				if err := d.Start(ctx, req.Name); err != nil {
					t.Fatal(err)
				}
				if err := d.Stop(ctx, req.Name, false); err != nil {
					t.Fatal(err)
				}
			}
			if h.spawns != 2 {
				t.Fatalf("unexpected spawns: %d", h.spawns)
			}
		})
	}
}

func TestPreparedDiskLostDuringProbeIsNeverRecreated(t *testing.T) {
	d, h, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	dir, _ := d.dir(req.Name)
	disk := filepath.Join(dir, "disk.qcow2")
	removed, creates := false, 0
	d.services.Runner = runnerFunc(func(ctx context.Context, c poc.Command, w io.Writer) error {
		if !removed {
			if _, err := os.Stat(filepath.Join(dir, ".lock")); err != nil {
				t.Fatalf("probe outside lock: %v", err)
			}
			if err := os.Remove(disk); err != nil {
				t.Fatal(err)
			}
			removed = true
		}
		if c.Args[0] == "create" {
			creates++
		}
		return (syntheticRunner{}).Run(ctx, c, w)
	})
	if err := d.Start(ctx, req.Name); err == nil || !strings.Contains(err.Error(), "refusing recreation") {
		t.Fatalf("lost prepared disk accepted: %v", err)
	}
	if !removed || creates != 0 || h.spawns != 0 {
		t.Fatalf("removed=%v creates=%d spawns=%d", removed, creates, h.spawns)
	}
	if _, err := os.Stat(disk); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("prepared disk was recreated: %v", err)
	}
}

func TestStartRetainsMediaAndDiskOwnershipChecks(t *testing.T) {
	for _, boundary := range []string{"iso-header", "iso-hash", "disk-backing", "disk-hardlink", "firmware-identity", "foreign-owner", "runtime-in-vm"} {
		t.Run(boundary, func(t *testing.T) {
			d, h, req := fixture(t)
			ctx := context.Background()
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			r, err := d.load(req.Name)
			if err != nil {
				t.Fatal(err)
			}
			dir, _ := d.dir(req.Name)
			write := func(path string, b []byte) {
				t.Helper()
				if err := os.WriteFile(path, b, 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch boundary {
			case "iso-header":
				b := make([]byte, 40960)
				write(r.Settings.ISO, b)
				sum := sha256.Sum256(b)
				r.Settings.ISOSHA256 = hex.EncodeToString(sum[:])
			case "iso-hash":
				r.Settings.ISOSHA256 = ""
			case "disk-backing":
				disk := filepath.Join(dir, "disk.qcow2")
				b, err := os.ReadFile(disk)
				if err != nil {
					t.Fatal(err)
				}
				binary.BigEndian.PutUint64(b[8:16], 104)
				write(disk, b)
			case "disk-hardlink":
				if err := os.Link(filepath.Join(dir, "disk.qcow2"), filepath.Join(filepath.Dir(d.root), "foreign.qcow2")); err != nil {
					t.Fatal(err)
				}
			case "firmware-identity":
				write(filepath.Join(dir, "vm.json"), []byte(`{"schema":1,"layout":"combined","codeSHA256":"foreign"}`))
			case "foreign-owner":
				write(filepath.Join(dir, ".reims-linux-owner"), []byte("foreign"))
			case "runtime-in-vm":
				c, err := poc.LoadConfig(r.Settings.RuntimeConfig)
				if err != nil {
					t.Fatal(err)
				}
				c.QEMU = filepath.Join(dir, "runtime.exe")
				b := []byte("synthetic runtime inside managed output directory")
				write(c.QEMU, b)
				sum := sha256.Sum256(b)
				c.QEMUSHA256 = hex.EncodeToString(sum[:])
				config, _ := json.Marshal(c)
				write(r.Settings.RuntimeConfig, config)
			}
			if err := d.save(r); err != nil {
				t.Fatal(err)
			}
			if err := d.Start(ctx, req.Name); err == nil {
				t.Fatal("unsafe media or disk ownership accepted")
			}
			if h.spawns != 0 {
				t.Fatal("unsafe data reached host spawn")
			}
		})
	}
}

func TestIncompleteCreateResumesThenLifecyclePreservesDisk(t *testing.T) {
	d, h, req := fixture(t)
	ctx := context.Background()
	creates := 0
	d.services.Runner = runnerFunc(func(ctx context.Context, c poc.Command, w io.Writer) error {
		if c.Args[0] == "create" {
			creates++
			if creates == 1 {
				return errors.New("synthetic image creation failure")
			}
		}
		return (syntheticRunner{}).Run(ctx, c, w)
	})
	if _, err := d.Create(ctx, req); err == nil || !strings.Contains(err.Error(), "run-") {
		t.Fatalf("create failure or diagnostic path hidden: %v", err)
	}
	r, err := d.load(req.Name)
	if err != nil || r.Prepared || r.Lease != nil {
		t.Fatalf("incomplete create not recoverable: %+v %v", r, err)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatalf("incomplete create could not resume: %v", err)
	}
	dir, _ := d.dir(req.Name)
	disk := filepath.Join(dir, "disk.qcow2")
	before, err := os.Stat(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Restart(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	if err := d.Stop(ctx, req.Name, false); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Adapter{driver: d}).handle(ctx, "invokeAction", json.RawMessage(`{"vm_name":"ubuntu","action":"eject"}`)); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(h.args, " "), "ide-cd") {
		t.Fatal("ejected ISO still attached")
	}
	if err := d.Stop(ctx, req.Name, true); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(disk)
	if err != nil || !os.SameFile(before, after) || creates != 2 || h.spawns != 3 || h.stops != 1 {
		t.Fatalf("lifecycle changed disk or process counts: %v creates=%d spawns=%d stops=%d", err, creates, h.spawns, h.stops)
	}
}

func (syntheticRunner) Run(_ context.Context, c poc.Command, w io.Writer) error {
	switch strings.Join(c.Args, " ") {
	case "--version":
		fmt.Fprintln(w, "QEMU emulator version 10.0.50")
	case "-accel help":
		fmt.Fprintln(w, "whpx")
	case "-display help":
		fmt.Fprintln(w, "sdl none")
	case "-device help":
		fmt.Fprintln(w, "virtio-vga virtio-vga-gl")
	case "-device virtio-vga-gl,help":
		fmt.Fprintln(w, "blob venus hostmem")
	default:
		if len(c.Args) > 0 && c.Args[0] == "create" {
			b := make([]byte, 4096)
			copy(b, "QFI\xfb")
			binary.BigEndian.PutUint32(b[4:8], 3)
			binary.BigEndian.PutUint64(b[24:32], 64<<30)
			return os.WriteFile(c.Args[3], b, 0600)
		}
		if len(c.Args) > 0 && c.Args[0] == "info" {
			fmt.Fprintln(w, `{"format":"qcow2","virtual-size":68719476736}`)
			return nil
		}
		return fmt.Errorf("synthetic runner refuses to launch QEMU: %v", c.Args)
	}
	return nil
}
func fixture(t *testing.T) (*Driver, *testHost, CreateRequest) {
	t.Helper()
	root := testutil.TempDir(t)
	runtimeDir := filepath.Join(root, "runtime")
	if err := os.Mkdir(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, b []byte) (string, string) {
		p := filepath.Join(runtimeDir, name)
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(b)
		return p, hex.EncodeToString(h[:])
	}
	q, qh := write("qemu.exe", []byte("synthetic QEMU; never execute"))
	img, imgh := write("img.exe", []byte("synthetic image tool; never execute"))
	fw, fwh := write("firmware.fd", make([]byte, 4096))
	isoBytes := make([]byte, 40960)
	copy(isoBytes[32769:], "CD001")
	iso, isoh := write("install.iso", isoBytes)
	c := poc.Config{Profile: "qemu-virgl-whpx-v0.0.5", QEMU: q, QEMUImg: img, Version: "10.0.50", QEMUSHA256: qh, QEMUImgSHA256: imgh, CPU: "qemu64", IRQChip: "off", Firmware: poc.Firmware{Layout: "combined", Code: fw, CodeSHA256: fwh}}
	b, _ := json.Marshal(c)
	config, _ := write("runtime.json", b)
	h := &testHost{running: map[string]bool{}}
	services := Services{Host: h, Runner: syntheticRunner{}, Authority: "synthetic-host:1", ShutdownTimeout: 30 * time.Millisecond, BootGrace: -1, Dial: func(_ context.Context, path string, _ int) (Control, error) {
		return testControl{host: h, name: filepath.Base(filepath.Dir(path))}, nil
	}, ProcessIdentity: func(int) (string, bool, error) { return "synthetic-creation-identity", false, nil }, RestoreDisplay: func(context.Context, DisplayTarget) (string, error) { return "synthetic display; unchanged", nil }}
	d, err := Open(filepath.Join(root, "private"), services)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d, h, CreateRequest{DriverID: ID, Name: "ubuntu", Options: map[string]any{"runtime_config": config, "iso": iso, "iso_sha256": isoh}}
}

type suiteAdapter struct{ d *Driver }

func (a suiteAdapter) ID() string             { return ID }
func (a suiteAdapter) Capabilities() []string { return Capabilities }
func convertVM(v VMInfo) (drivertest.VMInfo, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return drivertest.VMInfo{}, err
	}
	var out drivertest.VMInfo
	err = json.Unmarshal(b, &out)
	return out, err
}
func (a suiteAdapter) List(ctx context.Context) ([]drivertest.VMInfo, error) {
	vms, err := a.d.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]drivertest.VMInfo, 0, len(vms))
	for _, v := range vms {
		x, err := convertVM(v)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, nil
}
func (a suiteAdapter) Show(ctx context.Context, name string) (drivertest.VMInfo, error) {
	v, err := a.d.Show(ctx, name)
	if err != nil {
		return drivertest.VMInfo{}, err
	}
	return convertVM(v)
}
func (a suiteAdapter) ValidateCreate(ctx context.Context, r drivertest.CreateRequest) []drivertest.ValidationIssue {
	issues := a.d.ValidateCreate(ctx, CreateRequest{DriverID: r.DriverID, Name: r.Name, Dir: r.Dir, Options: r.Options})
	out := make([]drivertest.ValidationIssue, 0, len(issues))
	for _, i := range issues {
		out = append(out, drivertest.ValidationIssue{Field: i.Field, Message: i.Message})
	}
	return out
}
func (a suiteAdapter) Create(ctx context.Context, r drivertest.CreateRequest) error {
	_, err := a.d.Create(ctx, CreateRequest{DriverID: r.DriverID, Name: r.Name, Dir: r.Dir, Options: r.Options})
	return err
}
func (a suiteAdapter) Start(ctx context.Context, n string) error        { return a.d.Start(ctx, n) }
func (a suiteAdapter) Stop(ctx context.Context, n string, f bool) error { return a.d.Stop(ctx, n, f) }
func (a suiteAdapter) Delete(ctx context.Context, n string, k bool) error {
	return a.d.Delete(ctx, n, k)
}
func (a suiteAdapter) ReadLogs(ctx context.Context, n string, s bool) (string, error) {
	return a.d.Logs(ctx, n, s)
}
func (a suiteAdapter) Phase(ctx context.Context, n string) (string, error) { return a.d.Phase(ctx, n) }

func TestPublicDriverContract(t *testing.T) {
	d, _, req := fixture(t)
	drivertest.Run(t, drivertest.Config{Driver: suiteAdapter{d}, VMName: "contract-vm", CreateOptions: req.Options, Settle: time.Second})
}

func TestRecoveryStopAndHostIdentity(t *testing.T) {
	d, h, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d.unlock = nil
	reopened, err := Open(filepath.Dir(d.root), d.services)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	vm, err := reopened.Show(ctx, req.Name)
	if err != nil || vm.State != "running" {
		t.Fatalf("sidecar recovery: %+v %v", vm, err)
	}
	if err := reopened.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	if len(h.args) == 0 {
		t.Fatal("missing spawn args")
	}
	reopened.services.Dial = func(_ context.Context, path string, _ int) (Control, error) {
		return testControl{host: h, name: req.Name, hang: true}, nil
	}
	if err := reopened.Stop(ctx, req.Name, false); err == nil || !strings.Contains(err.Error(), "no force fallback") {
		t.Fatalf("graceful timeout: %v", err)
	}
	if h.stops != 0 || !h.running[req.Name] {
		t.Fatal("timeout force-stopped VM")
	}
	reopened.services.Authority = "new-host:2"
	vm, err = reopened.Show(ctx, req.Name)
	if err != nil || vm.State != "broken" {
		t.Fatalf("orphan: %+v %v", vm, err)
	}
	for _, op := range []func() error{func() error { return reopened.Start(ctx, req.Name) }, func() error { return reopened.Stop(ctx, req.Name, true) }, func() error { return reopened.Delete(ctx, req.Name, false) }} {
		if err := op(); err == nil {
			t.Fatal("foreign host authority allowed operation")
		}
	}
	reopened.services.Authority = d.services.Authority
	if err := reopened.Stop(ctx, req.Name, true); err != nil {
		t.Fatal(err)
	}
	for _, r := range h.refs {
		if r.DriverID != ID || r.Name != req.Name {
			t.Fatalf("unqualified host reference %+v", r)
		}
	}
}

func TestSetPortsAndOwnedDeletion(t *testing.T) {
	d, h, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := d.Set(ctx, SetRequest{Name: req.Name, Changes: map[string]any{"ssh_port": port}}); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, req.Name); err == nil || !strings.Contains(err.Error(), "port conflict") {
		t.Fatalf("busy port: %v", err)
	}
	listener.Close()
	peer := req
	peer.Name = "peer"
	peer.Options = map[string]any{}
	for k, v := range req.Options {
		peer.Options[k] = v
	}
	peer.Options["ssh_port"] = port
	if issues := d.ValidateCreate(ctx, peer); len(issues) == 0 {
		t.Fatal("duplicate SSH reservation accepted")
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(h.args, " "), fmt.Sprintf("hostfwd=tcp:127.0.0.1:%d-:22", port)) {
		t.Fatal("SSH forwarding not restricted to loopback")
	}
	if err := d.Set(ctx, SetRequest{Name: req.Name, Changes: map[string]any{"cpus": 8}}); err == nil {
		t.Fatal("running settings accepted")
	}
	if err := d.Delete(ctx, req.Name, false); err == nil {
		t.Fatal("running delete accepted")
	}
	if err := d.Stop(ctx, req.Name, true); err != nil {
		t.Fatal(err)
	}
	if err := d.Set(ctx, SetRequest{Name: req.Name, Changes: map[string]any{"iso": "", "iso_sha256": "", "memory": "8G", "cpus": 8}}); err != nil {
		t.Fatal(err)
	}
	if p, err := d.Phase(ctx, req.Name); err != nil || p != "normal" {
		t.Fatalf("detach phase %s %v", p, err)
	}
	if err := d.Set(ctx, SetRequest{Name: req.Name, Changes: map[string]any{"disk_gib": 128}}); err == nil {
		t.Fatal("unimplemented disk resize accepted")
	}
	dir, _ := d.dir(req.Name)
	foreign := filepath.Join(dir, "user-data.txt")
	if err := os.WriteFile(foreign, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := d.Delete(ctx, req.Name, false); err == nil {
		t.Fatal("unknown file deleted")
	}
	if _, err := os.Stat(filepath.Join(dir, "disk.qcow2")); err != nil {
		t.Fatal("partial removal before validation")
	}
	if err := d.Delete(ctx, req.Name, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Show(ctx, req.Name); err == nil {
		t.Fatal("keep_files VM still registered")
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Fatal("keep_files lost data")
	}
	if _, err := d.Create(ctx, req); err == nil {
		t.Fatal("detached folder adopted")
	}
}

func TestRegistryLockPathsAndCorruption(t *testing.T) {
	d, _, req := fixture(t)
	ctx := context.Background()
	if second, err := Open(filepath.Dir(d.root), d.services); err == nil {
		second.Close()
		t.Fatal("second sidecar took instance lock")
	}
	for _, name := range []string{"../foreign", "Ubuntu", "con", "vm/other", "vm.", ""} {
		bad := req
		bad.Name = name
		if issues := d.ValidateCreate(ctx, bad); len(issues) == 0 {
			t.Fatalf("unsafe name %q accepted", name)
		}
	}
	bad := req
	bad.Dir = t.TempDir()
	if issues := d.ValidateCreate(ctx, bad); len(issues) == 0 {
		t.Fatal("foreign dir accepted")
	}
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	dir, _ := d.dir(req.Name)
	if err := os.WriteFile(filepath.Join(dir, ".reims-go-driver"), []byte("builtin.driver.reims-macos"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Show(ctx, req.Name); err == nil {
		t.Fatal("foreign owner marker accepted")
	}
	if err := d.Delete(ctx, req.Name, false); err == nil {
		t.Fatal("foreign owner data deleted")
	}
	if err := os.WriteFile(filepath.Join(dir, ".reims-go-driver"), []byte(ID), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "driver.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.List(ctx); err == nil {
		t.Fatal("corrupt registry silently ignored")
	}
}

func TestUnknownSpawnOutcomeAndCrashExit(t *testing.T) {
	d, h, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	h.spawnErr = errors.New("reverse RPC disconnected")
	if err := d.Start(ctx, req.Name); err == nil {
		t.Fatal("spawn failure hidden")
	}
	if err := d.Delete(ctx, req.Name, false); err == nil {
		t.Fatal("uncertain pending spawn deleted")
	}
	r, err := d.load(req.Name)
	if err != nil {
		t.Fatal(err)
	}
	r.Lease = nil
	if err := d.save(r); err != nil {
		t.Fatal(err)
	}
	h.spawnErr = nil
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	h.running[req.Name] = false
	vm, err := d.Show(ctx, req.Name)
	if err != nil || vm.State != "stopped" {
		t.Fatalf("host-confirmed exit: %+v %v", vm, err)
	}
	if err := d.Delete(ctx, req.Name, false); err != nil {
		t.Fatal(err)
	}
}

func TestMissingPreparedDiskAndReentrantList(t *testing.T) {
	d, _, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	d.mu.lockFor(req.Name)
	if vms, err := d.List(ctx); err != nil || len(vms) != 1 || vms[0].State == "stopped" {
		d.mu.Unlock()
		t.Fatalf("reentrant list must return coherent non-idle inventory: %+v %v", vms, err)
	}
	d.mu.Unlock()
	dir, _ := d.dir(req.Name)
	if err := os.Remove(filepath.Join(dir, "disk.qcow2")); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, req.Name); err == nil || !strings.Contains(err.Error(), "refusing recreation") {
		t.Fatalf("missing prepared disk: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "disk.qcow2")); !os.IsNotExist(err) {
		t.Fatal("lost disk silently recreated")
	}
}

func TestDeleteRejectsHardlinksBeforeRemovingFiles(t *testing.T) {
	d, _, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	dir, _ := d.dir(req.Name)
	external := filepath.Join(filepath.Dir(d.root), "external-data.txt")
	if err := os.WriteFile(external, []byte("foreign"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(external, filepath.Join(dir, "serial.log")); err != nil {
		t.Fatal(err)
	}
	if err := d.Delete(ctx, req.Name, false); err == nil {
		t.Fatal("hardlinked output deleted")
	}
	if _, err := os.Stat(filepath.Join(dir, "disk.qcow2")); err != nil {
		t.Fatal("delete modified disk before full validation")
	}
	if b, err := os.ReadFile(external); err != nil || string(b) != "foreign" {
		t.Fatal("foreign file modified")
	}
}

func TestConfirmedExitCleansOnlyLeasedSocket(t *testing.T) {
	d, _, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	dir, _ := d.dir(req.Name)
	socket := filepath.Join(dir, "qmp.sock")
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	address, err := localSocketAddress(cwd, socket)
	if err != nil {
		t.Fatal(err)
	}
	leaveSocket := func() {
		t.Helper()
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: address, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		listener.SetUnlinkOnClose(false)
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
	}
	leaveSocket()
	if err := d.Stop(ctx, req.Name, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(socket); !os.IsNotExist(err) {
		t.Fatalf("confirmed stopped lease socket retained: %v", err)
	}
	leaveSocket()
	if err := d.Start(ctx, req.Name); err == nil || !strings.Contains(err.Error(), "stale or unowned") {
		t.Fatalf("unknown socket replaced: %v", err)
	}
	if _, err := os.Lstat(socket); err != nil {
		t.Fatal("unknown socket was removed")
	}
	if err := os.Remove(socket); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	if err := d.Restart(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
}

func TestBrokerLossAndPIDReuse(t *testing.T) {
	d, h, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	d.services.ProcessIdentity = func(int) (string, bool, error) { return "original-process-created-at-1", true, nil }
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	h.running[req.Name] = false
	vm, err := d.Show(ctx, req.Name)
	if err != nil || vm.State != "broken" || !strings.Contains(fmt.Sprint(vm.DriverData["error"]), "recorded live process") {
		t.Fatalf("lost broker accepted live process: %+v %v", vm, err)
	}
	if err := d.Delete(ctx, req.Name, false); err == nil {
		t.Fatal("live orphan deleted after broker reset")
	}
	d.services.ProcessIdentity = func(int) (string, bool, error) { return "different-process-created-at-2", true, nil }
	vm, err = d.Show(ctx, req.Name)
	if err != nil || vm.State != "stopped" {
		t.Fatalf("reused PID mistaken for original VM: %+v %v", vm, err)
	}
	if err := d.Delete(ctx, req.Name, false); err != nil {
		t.Fatal(err)
	}
}
