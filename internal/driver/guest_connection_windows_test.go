package driver

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGuestConnectionLease(t *testing.T) {
	d, _, req := fixture(t)
	req.Options["ssh_port"] = 2226
	if _, err := d.Create(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(d.root, req.Name)
	if _, _, err := GuestConnection(dir); err == nil {
		t.Fatal("accepted stopped VM")
	}
	r, err := d.load(req.Name)
	if err != nil {
		t.Fatal(err)
	}
	r.Lease = &Lease{Socket: filepath.Join(dir, "qmp.sock"), PID: os.Getpid(), ProcessIdentity: "stale", DisplayName: displayName(req.Name)}
	if err := d.save(r); err != nil {
		t.Fatal(err)
	}
	if _, _, err := GuestConnection(dir); err == nil {
		t.Fatal("accepted stale PID")
	}
	id, alive, err := InspectProcess(os.Getpid())
	if err != nil || !alive {
		t.Fatal(err)
	}
	r.Lease.ProcessIdentity = id
	if err := d.save(r); err != nil {
		t.Fatal(err)
	}
	port, target, err := GuestConnection(dir)
	if err != nil || port != 2226 || target.PID != os.Getpid() || target.Title != displayTitle(displayName(req.Name)) {
		t.Fatal(port, target, err)
	}
}
