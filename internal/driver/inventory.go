package driver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/Nwflower/reims-go/pkg/pluginsdk"
)

// operationMutex preserves the lifecycle mutex API, including Stop/Restart's
// single critical section. An idle List reconciles under serial; a concurrent
// or recursive List takes only view. No Host, QMP, or process probes run with
// view held. Plain Lock/TryLock are read-only and never invent an operation.
type operationMutex struct {
	serial sync.Mutex
	view   sync.Mutex
	name   string
	state  string
	create bool
	txn    *Record
	saves  map[string]inventoryEntry
}

type inventoryEntry struct {
	record Record
	err    error
}

func (m *operationMutex) Lock() { m.serial.Lock() }

func (m *operationMutex) lockFor(name string, states ...string) {
	m.serial.Lock()
	state := "starting"
	if len(states) > 0 {
		state = states[0]
	}
	m.view.Lock()
	m.name, m.state = name, state
	m.create = false
	m.view.Unlock()
}

func (m *operationMutex) lockCreate(name string, valid bool) {
	m.serial.Lock()
	m.view.Lock()
	m.name, m.state, m.create = name, "starting", valid
	m.view.Unlock()
}

func (m *operationMutex) TryLock() bool {
	return m.serial.TryLock()
}

func (m *operationMutex) Unlock() {
	m.view.Lock()
	// Transaction snapshots are valid only until the owning operation ends.
	// A subsequent List reads the actual result, including rollback failures.
	m.txn, m.name, m.state, m.create = nil, "", "", false
	m.view.Unlock()
	m.serial.Unlock()
}

func inventoryRecord(r Record) Record {
	if r.Lease != nil {
		lease := *r.Lease
		r.Lease = &lease
	}
	r.Graphics = cloneGraphics(r.Graphics)
	return r
}

// createInventoryDir starts an exception only after *our* mkdir succeeds.
// Pre-existing directories (including corrupt ones) never get an exception.
func (d *Driver) createInventoryDir(dir string, r Record) error {
	d.mu.view.Lock()
	defer d.mu.view.Unlock()
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	copy := inventoryRecord(r)
	d.mu.txn = &copy
	return nil
}

// Called after Delete has checked ownership and host exit, before detaching or
// removing files. Destructive deletion also validates every entry first. This
// snapshot is not a pre-reconciliation copy that could retain a retired lease.
func (d *Driver) deletingInventory(r Record) {
	d.mu.view.Lock()
	defer d.mu.view.Unlock()
	copy := inventoryRecord(r)
	d.mu.txn = &copy
}

// Readers see the previous validated record while rename is in flight, then
// the new file after it completes. This also avoids racing load's multiple
// ownership/path checks with a registry replacement on Windows. Keep the
// actual rename outside view: injected filesystem callbacks may reenter List.
func (d *Driver) savingInventory(r Record) func(bool) {
	d.mu.view.Lock()
	old, err := d.load(r.Name)
	if d.mu.saves == nil {
		d.mu.saves = make(map[string]inventoryEntry)
	}
	d.mu.saves[r.Name] = inventoryEntry{record: inventoryRecord(old), err: err}
	d.mu.view.Unlock()
	// Clone before returning: Start later fills the caller's lease PID/identity.
	committed := inventoryRecord(r)
	return func(published bool) {
		d.mu.view.Lock()
		defer d.mu.view.Unlock()
		delete(d.mu.saves, r.Name)
		if published && d.mu.txn != nil && d.mu.txn.Name == r.Name {
			d.mu.txn = &committed
		}
	}
}

func (d *Driver) localInfo(r Record) VMInfo {
	dir := filepath.Join(d.root, r.Name)
	v := VMInfo{Name: r.Name, DriverID: ID, State: "stopped", CPUs: r.Settings.CPUs, Memory: fmt.Sprintf("%dM", r.Settings.MemoryMiB), DiskSummary: fmt.Sprintf("%dG QCOW2", r.Settings.DiskGiB), Directory: dir, DiskPath: filepath.Join(dir, "disk.qcow2"), Network: true, SSHPort: r.Settings.SSHPort, Capabilities: append([]string(nil), Capabilities...), GuestOS: pluginsdk.GuestOSInfo{Family: "linux", Arch: "x86_64"}, Phase: phase(r), DriverData: map[string]any{"settings": r.Settings, "inventory": "local"}}
	v.DriverData["graphics"] = graphicsData(r)
	if r.Settings.SSHPort > 0 {
		v.Endpoints = []pluginsdk.VMEndpoint{{Kind: "ssh", Host: "127.0.0.1", Port: r.Settings.SSHPort, Ready: false}}
	}
	if r.Lease != nil {
		// A lease is evidence of possible use, never proof of process exit.
		// Neither the recorded PID nor the parent process alone proves the
		// broker's whole job is alive. The idle path reconciles both later.
		v.State = "starting"
		if r.Lease.Authority == d.services.Authority && r.Lease.PID > 0 && r.Lease.ProcessIdentity != "" {
			// Preserve the same host's established leased-job state during a
			// recursive read. This remains conservative, never a PID claim.
			v.State = "running"
		}
		switch {
		case r.Lease.Authority != d.services.Authority:
			v.DriverData["error"] = "host authority changed with an outstanding VM lease; verify old process exit before offline recovery"
		case r.Lease.PID <= 0:
			v.DriverData["error"] = "interrupted spawn has unknown outcome; verify host process authority before offline recovery"
		default:
			v.DriverData["error"] = "outstanding VM lease; broker job and process identity await reconciliation"
		}
	} else if err := plainFile(v.DiskPath); err != nil {
		v.State = "broken"
		v.DriverData["error"] = err.Error()
	}
	return v
}

// List retains live broker/QMP status and crash recovery when idle. Host
// authorization can reenter List while that broker holds its process mutex;
// the failed TryLock then selects the independent local view.
func (d *Driver) List(ctx context.Context) ([]VMInfo, error) {
	if !d.mu.TryLock() {
		return d.localInventory(ctx)
	}
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	names, err := d.names()
	if err != nil {
		return nil, err
	}
	vms := make([]VMInfo, 0, len(names))
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v, err := d.show(ctx, name)
		if err != nil {
			return nil, err
		}
		vms = append(vms, v)
	}
	return vms, nil
}

func (d *Driver) localInventory(ctx context.Context) ([]VMInfo, error) {
	d.mu.view.Lock()
	defer d.mu.view.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := plainDir(d.root); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(d.root)
	if err != nil {
		return nil, err
	}
	// Only the owning create/delete may temporarily lack registry/owner files.
	// Continue loading all other entries, including during another operation,
	// so a snapshot never hides unrelated corruption or unsafe paths.
	vms := make([]VMInfo, 0, len(entries)+1)
	appendRecord := func(r Record) {
		v := d.localInfo(r)
		if d.mu.state != "" && r.Name == d.mu.name {
			v.State = d.mu.state
			v.DriverData["operation_in_progress"] = true
		} else if r.Detached {
			return
		}
		vms = append(vms, v)
	}
	targetFound := false
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !entry.IsDir() {
			return nil, fmt.Errorf("unexpected file in VM registry: %s", entry.Name())
		}
		if d.mu.create && entry.Name() == d.mu.name {
			targetFound = true
		}
		if d.mu.txn != nil && entry.Name() == d.mu.txn.Name {
			continue
		}
		r, err := Record{}, error(nil)
		if saved, ok := d.mu.saves[entry.Name()]; ok {
			r, err = saved.record, saved.err
		} else {
			r, err = d.load(entry.Name())
		}
		if errors.Is(err, errDetached) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("registry %s: %w", entry.Name(), err)
		}
		appendRecord(r)
	}
	// Actual Create owns a valid absent target from lock acquisition through
	// unlock. Validation-only calls never set create and cannot invent rows.
	if d.mu.create && !targetFound && d.mu.txn == nil {
		if _, err := d.dir(d.mu.name); err == nil {
			r := Record{Version: 1, DriverID: ID, Name: d.mu.name, Settings: Settings{CPUs: 4, MemoryMiB: 4096, DiskGiB: 64}}
			appendRecord(r)
		}
	}
	if d.mu.txn != nil {
		appendRecord(*d.mu.txn)
	}
	sort.Slice(vms, func(i, j int) bool { return vms[i].Name < vms[j].Name })
	return vms, nil
}
