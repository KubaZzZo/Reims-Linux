package driver

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Nwflower/reims-go/pkg/pluginsdk"
	"reims-linux/internal/poc"
)

func TestGraphicsDiagnoseReentrantInventoryPreservesLifecycle(t *testing.T) {
	for _, running := range []bool{false, true} {
		t.Run(fmt.Sprintf("running-%t", running), func(t *testing.T) {
			d, h, req := graphicsFixture(t, nil)
			ctx := context.Background()
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			if running {
				if err := d.Start(ctx, req.Name); err != nil {
					t.Fatal(err)
				}
			}
			before, err := d.load(req.Name)
			if err != nil {
				t.Fatal(err)
			}
			spawns, stops := h.spawns, h.stops
			files := []string{"disk.qcow2", "vars.fd", "vm.json", ".reims-linux-owner", ".reims-go-driver"}
			hashes := map[string][32]byte{}
			for _, name := range files {
				b, err := os.ReadFile(filepath.Join(d.root, req.Name, name))
				if err != nil {
					t.Fatal(err)
				}
				hashes[name] = sha256.Sum256(b)
			}
			guard := &inventoryHost{Host: h}
			d.services.Host = guard
			guard.callback = func() {
				vms, err := shortInventory(t, d)
				state := "stopped"
				if running {
					state = "running"
				}
				if err != nil || len(vms) != 1 || vms[0].State != state || vms[0].DriverData["operation_in_progress"] != nil {
					t.Fatalf("diagnostic invented lifecycle transition: %+v %v", vms, err)
				}
			}
			for _, symptom := range []string{"", "black-screen"} {
				if _, err := d.GraphicsDiagnose(ctx, req.Name, symptom); err != nil {
					t.Fatal(err)
				}
			}
			after, err := d.load(req.Name)
			if err != nil || !reflect.DeepEqual(before.Lease, after.Lease) || h.spawns != spawns || h.stops != stops || guard.queries != 2 {
				t.Fatalf("diagnostic changed lease/process state: before=%+v after=%+v error=%v", before.Lease, after.Lease, err)
			}
			for _, name := range files {
				b, err := os.ReadFile(filepath.Join(d.root, req.Name, name))
				if err != nil || sha256.Sum256(b) != hashes[name] {
					t.Fatalf("diagnostic changed %s: %v", name, err)
				}
			}
		})
	}
}

// Model Registry.Info calling the checker while the host owns its process
// mutex. Any reverse host call from List would deadlock this path.
type inventoryHost struct {
	Host
	mu       sync.Mutex
	callback func()
	queries  int
}

func (h *inventoryHost) IsVMProcessRunningByRef(ctx context.Context, ref pluginsdk.VMRef) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.queries++
	if h.callback != nil {
		h.callback()
	}
	return h.Host.IsVMProcessRunningByRef(ctx, ref)
}

func shortInventory(t *testing.T, d *Driver) ([]VMInfo, error) {
	t.Helper()
	type result struct {
		vms []VMInfo
		err error
	}
	done := make(chan result, 1)
	go func() {
		vms, err := d.List(context.Background())
		done <- result{vms, err}
	}()
	select {
	case r := <-done:
		return r.vms, r.err
	case <-time.After(time.Second):
		t.Fatal("local inventory waited for a lifecycle or host lock")
		return nil, nil
	}
}

func requireActiveInventory(t *testing.T, d *Driver, name string) VMInfo {
	t.Helper()
	vms, err := shortInventory(t, d)
	if err != nil {
		t.Fatalf("active inventory: %v", err)
	}
	for _, vm := range vms {
		if vm.Name == name {
			// Use only states accepted by drivertest and busy under vmIdle.
			switch vm.State {
			case "starting", "running", "stopping":
			default:
				t.Fatalf("operation exposed an idle VM: %+v", vm)
			}
			return vm
		}
	}
	t.Fatalf("operation hid %s: %+v", name, vms)
	return VMInfo{}
}

func TestInventoryBusyViewNeverCallsHostOrQMP(t *testing.T) {
	d, h, req := fixture(t)
	if _, err := d.Create(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	guard := &inventoryHost{Host: h}
	d.services.Host = guard
	d.services.Dial = func(context.Context, string, int) (Control, error) {
		t.Error("List called QMP")
		return nil, errors.New("inventory must not probe")
	}
	d.mu.Lock()
	guard.mu.Lock()
	vms, err := shortInventory(t, d)
	guard.mu.Unlock()
	d.mu.Unlock()
	if err != nil || len(vms) != 1 || vms[0].State != "stopped" {
		t.Fatalf("idle local inventory: %+v %v", vms, err)
	}
	if guard.queries != 0 {
		t.Fatalf("List called Host %d times", guard.queries)
	}
	// Returned data must not let a desktop client mutate later snapshots.
	vms[0].Capabilities[0] = "foreign"
	vms[0].DriverData["settings"] = Settings{}
	if got, err := d.List(context.Background()); err != nil || got[0].Capabilities[0] != Capabilities[0] || got[0].DriverData["settings"] == (Settings{}) {
		t.Fatalf("inventory results alias driver data: %+v %v", got, err)
	}
}

func TestGraphicsInventorySnapshotClonesNestedEvidence(t *testing.T) {
	d, _, req := graphicsFixture(t, nil)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	r, err := d.load(req.Name)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := inventoryRecord(r)
	r.Graphics.Health = "mutated-current-health"
	r.Graphics.Declared["virgl"] = false
	r.Graphics.Host.Adapters[0].Description = "mutated-current-adapter"
	if snapshot.Graphics.Health == r.Graphics.Health || !snapshot.Graphics.Declared["virgl"] || snapshot.Graphics.Host.Adapters[0].Description == r.Graphics.Host.Adapters[0].Description {
		t.Fatal("inventoryRecord aliased nested graphics state")
	}
	d.mu.Lock()
	d.mu.view.Lock()
	d.mu.txn = &snapshot
	d.mu.view.Unlock()
	vms, err := d.List(ctx)
	if err != nil || len(vms) != 1 {
		d.mu.Unlock()
		t.Fatalf("local graphics inventory missing %+v %v", vms, err)
	}
	g, ok := vms[0].DriverData["graphics"].(*GraphicsState)
	if !ok || !g.Declared["virgl"] {
		d.mu.Unlock()
		t.Fatal("graphics missing from localInfo")
	}
	g.Health = "mutated-client-health"
	g.Declared["virgl"] = false
	g.Host.Adapters[0].Description = "mutated-client-adapter"
	second, err := d.List(ctx)
	d.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	got := second[0].DriverData["graphics"].(*GraphicsState)
	if got.Health == g.Health || !got.Declared["virgl"] || got.Host.Adapters[0].Description == g.Host.Adapters[0].Description {
		t.Fatal("published graphics metadata aliased inventory snapshot")
	}
}

func TestInventoryReentrantLifecycleAndValidation(t *testing.T) {
	d, h, req := fixture(t)
	// This test includes disk-backed reentrant inventory calls inside host
	// callbacks. Deadline/retained-lease behavior has separate bounded tests.
	d.services.ShutdownTimeout = 2 * time.Second
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	guard := &inventoryHost{Host: h}
	d.services.Host = guard
	for _, op := range []struct {
		name string
		busy bool
		run  func() error
	}{
		{"show", false, func() error { _, err := d.Show(ctx, req.Name); return err }},
		{"validate-set", false, func() error {
			if issues := d.ValidateSet(ctx, SetRequest{Name: req.Name}); len(issues) != 0 {
				return errors.New(issues[0].Message)
			}
			return nil
		}},
		{"set", true, func() error { return d.Set(ctx, SetRequest{Name: req.Name, Changes: map[string]any{"cpus": 3}}) }},
		{"start", true, func() error { return d.Start(ctx, req.Name) }},
		{"restart", true, func() error { return d.Restart(ctx, req.Name) }},
		{"stop", true, func() error { return d.Stop(ctx, req.Name, true) }},
		{"delete", true, func() error { return d.Delete(ctx, req.Name, false) }},
	} {
		t.Run(op.name, func(t *testing.T) {
			guard.callback = func() {
				if op.busy {
					requireActiveInventory(t, d, req.Name)
					return
				}
				vms, err := shortInventory(t, d)
				if err != nil || len(vms) != 1 || vms[0].State != "stopped" || vms[0].DriverData["operation_in_progress"] != nil {
					t.Fatalf("read-only operation invented starting state: %+v %v", vms, err)
				}
			}
			if err := op.run(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestInventoryCreateAndDeletePublicationWindows(t *testing.T) {
	d, _, req := fixture(t)
	ctx := context.Background()
	renames := 0
	d.rename = func(from, to string) error {
		renames++
		requireActiveInventory(t, d, req.Name)
		if err := os.Rename(from, to); err != nil {
			return err
		}
		requireActiveInventory(t, d, req.Name)
		return nil
	}
	if _, err := d.Create(ctx, req); err != nil || renames < 2 {
		t.Fatalf("create publication: %d %v", renames, err)
	}
	d.rename = os.Rename
	dir := filepath.Join(d.root, req.Name)
	for _, failedFinalization := range []bool{true, false} {
		d.remove = func(path string) error {
			requireActiveInventory(t, d, req.Name)
			if failedFinalization && path == dir {
				return errors.New("injected directory removal failure")
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			requireActiveInventory(t, d, req.Name)
			return nil
		}
		err := d.Delete(ctx, req.Name, false)
		vms, listErr := d.List(ctx)
		if failedFinalization {
			if err == nil || listErr != nil || len(vms) != 1 || vms[0].State != "broken" {
				t.Fatalf("rollback publication: %+v %v %v", vms, err, listErr)
			}
		} else if err != nil || listErr != nil || len(vms) != 0 {
			t.Fatalf("completed deletion retained stale snapshot: %+v %v %v", vms, err, listErr)
		}
	}
}

func TestInventoryPreservesUnrelatedCorruptionDuringOperation(t *testing.T) {
	d, _, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	path := filepath.Join(d.root, req.Name, "driver.json")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := shortInventory(t, d); err == nil {
		t.Fatal("operation hid registry corruption outside its transaction")
	}
}

func TestInventoryCreatePreparationIsConservativelyBusy(t *testing.T) {
	d, _, req := fixture(t)
	calls := 0
	d.services.Runner = runnerFunc(func(ctx context.Context, cmd poc.Command, out io.Writer) error {
		calls++
		vms, err := shortInventory(t, d)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(d.root, req.Name)); errors.Is(err, os.ErrNotExist) {
			t.Fatal("Runner unexpectedly called before Create publishes directory")
		}
		if len(vms) != 1 {
			t.Fatalf("owned preparation disappeared: %+v", vms)
		}
		for _, vm := range vms {
			if vm.State != "starting" {
				t.Fatalf("active validation appears idle: %+v", vm)
			}
		}
		return (syntheticRunner{}).Run(ctx, cmd, out)
	})
	if _, err := d.Create(context.Background(), req); err != nil || calls == 0 {
		t.Fatalf("create: %v (%d probes)", err, calls)
	}
	if vms, err := d.List(context.Background()); err != nil || len(vms) != 1 || vms[0].State != "stopped" {
		t.Fatalf("create did not finish publication: %+v %v", vms, err)
	}
}

func TestInventoryCreateBeforeDirectoryAndValidationOnly(t *testing.T) {
	for _, mode := range []string{"validate", "create", "create-invalid-runtime"} {
		t.Run(mode, func(t *testing.T) {
			d, _, req := fixture(t)
			ctx := context.Background()
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			peer := req.Name
			req.Name = "target"
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			var releaseOnce sync.Once
			releaseValidation := func() { releaseOnce.Do(func() { close(release) }) }
			d.validateRuntime = func(c *poc.Config) error {
				once.Do(func() { close(entered); <-release })
				if mode == "create-invalid-runtime" {
					return errors.New("injected runtime validation failure")
				}
				return c.Validate()
			}
			done := make(chan error, 1)
			go func() {
				if mode == "validate" {
					issues := d.ValidateCreate(ctx, req)
					if len(issues) != 0 {
						done <- errors.New(issues[0].Message)
						return
					}
					done <- nil
					return
				}
				_, err := d.Create(ctx, req)
				done <- err
			}()
			defer releaseValidation()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("did not reach prepublication runtime validation")
			}
			if _, err := os.Stat(filepath.Join(d.root, req.Name)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("target directory exists before validation: %v", err)
			}
			vms, err := shortInventory(t, d)
			want := 2
			if mode == "validate" {
				want = 1
			}
			if err != nil || len(vms) != want {
				t.Fatalf("prepublication inventory: %+v %v", vms, err)
			}
			for _, vm := range vms {
				if vm.Name == peer {
					if vm.State != "stopped" || vm.DriverData["operation_in_progress"] != nil {
						t.Fatalf("validation changed peer: %+v", vm)
					}
				} else if vm.Name != req.Name || vm.State != "starting" || vm.PID != nil || vm.DriverData["operation_in_progress"] != true {
					t.Fatalf("actual Create target missing protection: %+v", vm)
				}
			}
			// A transient target must not turn the local view into a cached
			// whole-registry snapshot that hides newly corrupted peers.
			path := filepath.Join(d.root, peer, "driver.json")
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := shortInventory(t, d); err == nil {
				t.Fatal("prepublication target hid corrupted peer")
			}
			if err := os.WriteFile(path, original, 0600); err != nil {
				t.Fatal(err)
			}
			releaseValidation()
			err = <-done
			if (err != nil) != (mode == "create-invalid-runtime") {
				t.Fatalf("operation result: %v", err)
			}
			vms, err = d.List(ctx)
			if mode != "create" {
				want = 1
			}
			if err != nil || len(vms) != want {
				t.Fatalf("placeholder persisted after unlock: %+v %v", vms, err)
			}
			for _, vm := range vms {
				if vm.State != "stopped" || vm.DriverData["operation_in_progress"] != nil {
					t.Fatalf("operation overlay persisted: %+v", vm)
				}
			}
		})
	}
}

func TestInventoryDetachedPublicationRemainsVisibleUntilUnlock(t *testing.T) {
	d, _, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	r, err := d.load(req.Name)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the exact post-save/pre-Unlock window, including the commit
	// callback that replaces the retained snapshot with Detached=true.
	d.mu.lockFor(req.Name, "stopping")
	d.deletingInventory(r)
	r.Detached = true
	if err := d.save(r); err != nil {
		d.mu.Unlock()
		t.Fatal(err)
	}
	v := requireActiveInventory(t, d, req.Name)
	d.mu.Unlock()
	if v.State != "stopping" || v.PID != nil {
		t.Fatalf("detached publication appeared idle: %+v", v)
	}
	if vms, err := d.List(ctx); err != nil || len(vms) != 0 {
		t.Fatalf("detach overlay persisted: %+v %v", vms, err)
	}
}

func TestInventoryStopAndRestartKeepStoppingAcrossLeaseRetirement(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(map[bool]string{false: "stop", true: "restart"}[restart], func(t *testing.T) {
			d, h, req := fixture(t)
			ctx := context.Background()
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			if err := d.Start(ctx, req.Name); err != nil {
				t.Fatal(err)
			}
			d.services.BootGrace = 150 * time.Millisecond
			// This test polls the filesystem synchronously at each callback;
			// the fixture's 30ms timeout is for simpler shutdown tests.
			d.services.ShutdownTimeout = 2 * time.Second
			checks := 0
			assertStopping := func() {
				checks++
				if v := requireActiveInventory(t, d, req.Name); v.State != "stopping" || v.PID != nil {
					t.Fatalf("stop/restart flashed another state: %+v", v)
				}
			}
			guard := &inventoryHost{Host: h, callback: assertStopping}
			d.services.Host = guard
			d.rename = func(from, to string) error {
				assertStopping()
				if err := os.Rename(from, to); err != nil {
					return err
				}
				assertStopping()
				return nil
			}
			d.services.Runner = runnerFunc(func(ctx context.Context, cmd poc.Command, out io.Writer) error {
				assertStopping()
				return (syntheticRunner{}).Run(ctx, cmd, out)
			})
			var err error
			if restart {
				err = d.Restart(ctx, req.Name)
			} else {
				err = d.Stop(ctx, req.Name, false)
			}
			if err != nil || checks < 4 {
				t.Fatalf("stop/restart: %v checks=%d", err, checks)
			}
		})
	}
}

func TestInventoryAtomicSetPublicationAndFailedSave(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[fail], func(t *testing.T) {
			d, _, req := fixture(t)
			ctx := context.Background()
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			d.rename = func(from, to string) error {
				before := requireActiveInventory(t, d, req.Name)
				if before.CPUs != 4 {
					t.Fatalf("uncommitted settings published: %+v", before)
				}
				if fail {
					return errors.New("injected atomic save failure")
				}
				if err := os.Rename(from, to); err != nil {
					return err
				}
				if after := requireActiveInventory(t, d, req.Name); after.CPUs != 4 {
					t.Fatalf("rename in flight published partial settings: %+v", after)
				}
				return nil
			}
			err := d.Set(ctx, SetRequest{Name: req.Name, Changes: map[string]any{"cpus": 3}})
			vms, listErr := d.List(ctx)
			cpus := 3
			if fail {
				cpus = 4
			}
			if (err != nil) != fail || listErr != nil || len(vms) != 1 || vms[0].CPUs != cpus || vms[0].State != "stopped" {
				t.Fatalf("save result: %+v %v %v", vms, err, listErr)
			}
		})
	}
}

func TestInventoryTransactionDoesNotHideCorruptPeer(t *testing.T) {
	d, _, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	peer := filepath.Join(d.root, req.Name, "driver.json")
	d.rename = func(from, to string) error {
		if err := os.WriteFile(peer, []byte("{"), 0600); err != nil {
			return err
		}
		if _, err := shortInventory(t, d); err == nil || !strings.Contains(err.Error(), "registry ubuntu:") {
			t.Fatalf("create transaction hid corrupt peer: %v", err)
		}
		return os.Rename(from, to)
	}
	req.Name = "peer"
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	if _, err := d.List(ctx); err == nil {
		t.Fatal("finished transaction hid corrupt peer")
	}
}

func TestInventoryRollbackAndDetachResults(t *testing.T) {
	for _, mode := range []string{"create-rollback", "create-rollback-fails", "delete-rollback-fails", "detach"} {
		t.Run(mode, func(t *testing.T) {
			d, _, req := fixture(t)
			ctx := context.Background()
			if strings.HasPrefix(mode, "create-") {
				d.rename = func(string, string) error {
					requireActiveInventory(t, d, req.Name)
					return errors.New("injected first publication failure")
				}
				if mode == "create-rollback-fails" {
					d.remove = func(string) error { return errors.New("injected rollback failure") }
				}
				if _, err := d.Create(ctx, req); err == nil {
					t.Fatal("create failure hidden")
				}
			} else {
				if _, err := d.Create(ctx, req); err != nil {
					t.Fatal(err)
				}
				if mode == "detach" {
					d.rename = func(from, to string) error {
						if err := os.Rename(from, to); err != nil {
							return err
						}
						requireActiveInventory(t, d, req.Name)
						return nil
					}
					if err := d.Delete(ctx, req.Name, true); err != nil {
						t.Fatal(err)
					}
				} else {
					d.remove = func(path string) error {
						if filepath.Base(path) == ".reims-linux-owner" {
							return errors.New("injected delete finalization failure")
						}
						return os.Remove(path)
					}
					d.rename = func(string, string) error { return errors.New("injected rollback publication failure") }
					if err := d.Delete(ctx, req.Name, false); err == nil {
						t.Fatal("delete failure hidden")
					}
				}
			}
			vms, err := d.List(ctx)
			if strings.HasSuffix(mode, "fails") {
				if err == nil {
					t.Fatalf("rollback failure hidden behind stale snapshot: %+v", vms)
				}
			} else if err != nil || len(vms) != 0 {
				t.Fatalf("cleanup/detach left stale inventory: %+v %v", vms, err)
			}
		})
	}
}

func TestInventoryLeaseStatesNeverAuthorizeIdle(t *testing.T) {
	d, h, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	r, err := d.load(req.Name)
	if err != nil {
		t.Fatal(err)
	}
	guard := &inventoryHost{Host: h}
	d.services.Host = guard
	d.services.ProcessIdentity = func(int) (string, bool, error) {
		t.Error("List probed process identity")
		return "", false, nil
	}
	d.services.Dial = func(context.Context, string, int) (Control, error) {
		t.Error("List probed QMP")
		return nil, errors.New("no QMP in inventory")
	}
	for _, lease := range []Lease{
		{Authority: d.services.Authority, Socket: filepath.Join(d.root, req.Name, "qmp.sock")},
		{Authority: "foreign-host", PID: 123, Socket: filepath.Join(d.root, req.Name, "qmp.sock")},
		{Authority: d.services.Authority, PID: 123, Socket: filepath.Join(d.root, req.Name, "qmp.sock")},
	} {
		r.Lease = &lease
		if err := d.save(r); err != nil {
			t.Fatal(err)
		}
		d.mu.Lock()
		guard.mu.Lock()
		vms, err := shortInventory(t, d)
		guard.mu.Unlock()
		d.mu.Unlock()
		if err != nil || len(vms) != 1 || (vms[0].State != "running" && vms[0].State != "starting") {
			t.Fatalf("outstanding lease appears idle: %+v %v", vms, err)
		}
		if vms[0].PID != nil {
			t.Fatalf("local view claimed an unverified PID: %+v", vms[0])
		}
	}
	if guard.queries != 0 {
		t.Fatalf("List queried Host %d times", guard.queries)
	}
}

func TestInventoryConcurrentPollsDuringPreparation(t *testing.T) {
	d, _, req := fixture(t)
	ctx := context.Background()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	d.services.Runner = runnerFunc(func(ctx context.Context, cmd poc.Command, out io.Writer) error {
		if _, err := os.Stat(filepath.Join(d.root, req.Name, "driver.json")); err == nil {
			once.Do(func() { close(entered); <-release })
		}
		return (syntheticRunner{}).Run(ctx, cmd, out)
	})
	done := make(chan error, 1)
	go func() { _, err := d.Create(ctx, req); done <- err }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("create did not reach synthetic preparation")
	}
	var polls sync.WaitGroup
	for i := 0; i < 12; i++ {
		polls.Go(func() {
			for j := 0; j < 8; j++ {
				vms, err := d.List(ctx)
				if err != nil || len(vms) != 1 || vms[0].State != "starting" {
					t.Errorf("concurrent inventory: %+v %v", vms, err)
					return
				}
			}
		})
	}
	pollingDone := make(chan struct{})
	go func() { polls.Wait(); close(pollingDone) }()
	select {
	case <-pollingDone:
	case <-time.After(3 * time.Second):
		t.Error("inventory polls waited for preparation")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestInventoryIdleReconcilesCrashAndPreservesQMP(t *testing.T) {
	d, h, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	d.services.ProcessIdentity = func(int) (string, bool, error) { return "original-qemu", true, nil }
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	guard := &inventoryHost{Host: h}
	d.services.Host = guard
	callbacks := 0
	guard.callback = func() {
		callbacks++
		// This is initiated by an idle List, with the broker's mutex held.
		// A reverse broker call here would deadlock that same process mutex.
		v := requireActiveInventory(t, d, req.Name)
		if v.State != "running" || v.PID != nil || v.DriverData["operation_in_progress"] != nil {
			t.Fatalf("recursive idle List claimed an operation or PID: %+v", v)
		}
	}
	d.services.Dial = func(context.Context, string, int) (Control, error) {
		return readinessControl{status: "paused"}, nil
	}
	vms, err := shortInventory(t, d)
	if err != nil || len(vms) != 1 || vms[0].State != "running" || vms[0].PID == nil || vms[0].DriverData["qmp_status"] != "paused" || callbacks != 1 || guard.queries != 1 {
		t.Fatalf("idle List lost broker/QMP behavior: %+v %v callbacks=%d queries=%d", vms, err, callbacks, guard.queries)
	}
	d.services.Dial = func(context.Context, string, int) (Control, error) {
		return nil, errors.New("synthetic QMP failure")
	}
	if vms, err := d.List(ctx); err != nil || vms[0].DriverData["qmp_error"] != "synthetic QMP failure" || vms[0].State != "running" {
		t.Fatalf("QMP diagnostic lost: %+v %v", vms, err)
	}
	// Simulate an actual QEMU crash, with the broker job now empty. List
	// must retire the persisted lease without requiring a manual Show.
	h.running[req.Name] = false
	d.services.ProcessIdentity = func(int) (string, bool, error) { return "", false, nil }
	vms, err = d.List(ctx)
	if err != nil || len(vms) != 1 || vms[0].State != "stopped" || vms[0].PID != nil {
		t.Fatalf("crashed lease was not reconciled: %+v %v", vms, err)
	}
	r, err := d.load(req.Name)
	if err != nil || r.Lease != nil {
		t.Fatalf("crashed lease persisted: %+v %v", r.Lease, err)
	}
	guard.callback = nil
	d.services.ProcessIdentity = func(int) (string, bool, error) { return "replacement-qemu", true, nil }
	d.services.Dial = func(context.Context, string, int) (Control, error) { return readinessControl{status: "running"}, nil }
	if err := d.Start(ctx, req.Name); err != nil || h.spawns != 2 {
		t.Fatalf("Start after idle reconciliation: %v spawns=%d", err, h.spawns)
	}
}

func TestInventoryBrokerChildrenAndPIDReuse(t *testing.T) {
	for _, mode := range []string{"parent-exited", "pid-reused", "identity-error", "legacy-identity"} {
		t.Run(mode, func(t *testing.T) {
			d, h, req := fixture(t)
			ctx := context.Background()
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			d.services.ProcessIdentity = func(int) (string, bool, error) { return "original-qemu", true, nil }
			if err := d.Start(ctx, req.Name); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "parent-exited":
				d.services.ProcessIdentity = func(int) (string, bool, error) { return "", false, nil }
			case "pid-reused":
				d.services.ProcessIdentity = func(int) (string, bool, error) { return "unrelated-process", true, nil }
			case "identity-error":
				d.services.ProcessIdentity = func(int) (string, bool, error) { return "", false, errors.New("synthetic access denied") }
			case "legacy-identity":
				r, err := d.load(req.Name)
				if err != nil {
					t.Fatal(err)
				}
				r.Lease.ProcessIdentity = ""
				if err := d.save(r); err != nil {
					t.Fatal(err)
				}
			}
			d.services.Dial = func(context.Context, string, int) (Control, error) {
				t.Error("inventory probed QMP with unverified process identity")
				return nil, errors.New("unverified PID")
			}
			vms, err := d.List(ctx)
			if err != nil || len(vms) != 1 || vms[0].State != "running" || vms[0].PID != nil || vms[0].DriverData["qmp_error"] == nil {
				t.Fatalf("broker-owned children or reused PID misreported: %+v %v", vms, err)
			}
			if r, err := d.load(req.Name); err != nil || r.Lease == nil {
				t.Fatalf("broker job lost lease: %+v %v", r, err)
			}
			if err := d.Delete(ctx, req.Name, false); err == nil || !strings.Contains(err.Error(), "running VM") {
				t.Fatalf("broker-owned job allowed delete: %v", err)
			}
			if h.spawns != 1 || !h.running[req.Name] {
				t.Fatal("inventory changed broker job ownership")
			}
			if mode == "pid-reused" || mode == "parent-exited" {
				h.running[req.Name] = false
				if vms, err := d.List(ctx); err != nil || vms[0].State != "stopped" || vms[0].PID != nil {
					t.Fatalf("empty job did not reconcile dead original process: %+v %v", vms, err)
				}
			}
		})
	}
}

func TestInventoryUncertainIdleLeasesPreserveBrokenDiagnostics(t *testing.T) {
	for _, mode := range []string{"foreign-authority", "pending-spawn", "broker-lost-live-parent"} {
		t.Run(mode, func(t *testing.T) {
			d, h, req := fixture(t)
			ctx := context.Background()
			if _, err := d.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			d.services.ProcessIdentity = func(int) (string, bool, error) { return "original-qemu", true, nil }
			if err := d.Start(ctx, req.Name); err != nil {
				t.Fatal(err)
			}
			r, err := d.load(req.Name)
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "foreign-authority":
				r.Lease.Authority = "previous-host"
			case "pending-spawn":
				r.Lease.PID = 0
			}
			if err := d.save(r); err != nil {
				t.Fatal(err)
			}
			h.running[req.Name] = false
			vms, err := shortInventory(t, d)
			if err != nil || len(vms) != 1 || vms[0].State != "broken" || vms[0].PID != nil || vms[0].DriverData["error"] == nil {
				t.Fatalf("uncertain idle lease lost original diagnostic contract: %+v %v", vms, err)
			}
			if r, err := d.load(req.Name); err != nil || r.Lease == nil {
				t.Fatalf("uncertain lease retired: %+v %v", r, err)
			}
		})
	}
}

func TestInventoryTargetOverlayPreservesPeers(t *testing.T) {
	d, _, req := fixture(t)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	stopped := req.Name
	req.Name = "running-peer"
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	running := req.Name
	req.Name = "target"
	d.rename = func(from, to string) error {
		vms, err := shortInventory(t, d)
		if err != nil || len(vms) != 3 {
			t.Fatalf("create lost peers: %+v %v", vms, err)
		}
		for _, vm := range vms {
			want := map[string]string{stopped: "stopped", running: "running", req.Name: "starting"}[vm.Name]
			if vm.State != want || (vm.DriverData["operation_in_progress"] != nil) != (vm.Name == req.Name) || vm.PID != nil {
				t.Fatalf("operation overlay changed a peer or claimed PID: %+v", vm)
			}
		}
		return os.Rename(from, to)
	}
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	d.rename = os.Rename
	guard := &inventoryHost{Host: d.services.Host}
	d.services.Host = guard
	guard.callback = func() {
		v := requireActiveInventory(t, d, running)
		if v.State != "running" || v.DriverData["operation_in_progress"] != nil {
			t.Fatalf("routine Show invented starting phase: %+v", v)
		}
	}
	if _, err := d.Show(ctx, running); err != nil {
		t.Fatal(err)
	}
}
