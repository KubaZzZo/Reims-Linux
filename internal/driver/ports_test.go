package driver

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
)

func TestDevelopmentPorts(t *testing.T) {
	d, h, req := fixture(t)
	ctx := t.Context()
	for _, v := range []any{nil, 1234, "80:80", "1024:0", "65536:22", "1234:65536", "1234:1,1234:2", "1234:1,hostfwd=tcp::9999-:2", "+1234:1", "1234:1,", "0.0.0.0:1234:1", "1234:1:2", strings.Repeat("1234:1,", 32) + "1234:1"} {
		req.Options["port_forwards"] = v
		if len(d.ValidateCreate(ctx, req)) == 0 {
			t.Fatalf("accepted %v", v)
		}
	}
	var ports []int
	var listeners []net.Listener
	for range 3 {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners = append(listeners, l)
		t.Cleanup(func() { l.Close() })
		ports = append(ports, l.Addr().(*net.TCPAddr).Port)
	}
	ssh, a, b := ports[0], ports[1], ports[2]
	mappings := fmt.Sprintf("%d:8080, %d:80", a, b)
	req.Options["ssh_port"] = ssh
	req.Options["port_forwards"] = mappings
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	peer := req
	peer.Name = "peer"
	peer.Options = map[string]any{"runtime_config": req.Options["runtime_config"], "ssh_port": a}
	if _, err := d.createRecord(peer); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatal("SSH conflict", err)
	}
	delete(peer.Options, "ssh_port")
	for _, p := range ports {
		peer.Options["port_forwards"] = fmt.Sprintf("%d:5000", p)
		if _, err := d.createRecord(peer); err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Fatal(p, err)
		}
	}
	adapter := Adapter{driver: d}
	set := func(value string) error {
		raw, _ := json.Marshal(map[string]any{"command": "dev-ports", "args": map[string]string{"name": req.Name, "ports": value}})
		_, err := adapter.command(ctx, raw)
		return err
	}
	if set("") == nil || set(fmt.Sprintf("%d:80", ssh)) == nil {
		t.Fatal("ambiguous or conflicting setting")
	}
	if err := set("off"); err != nil {
		t.Fatal(err)
	}
	v, err := d.Show(ctx, req.Name)
	if err != nil || len(v.Endpoints) != 1 {
		t.Fatal(err, v.Endpoints)
	}
	if err := set(mappings); err != nil {
		t.Fatal(err)
	}
	v, err = d.Show(ctx, req.Name)
	if err != nil {
		t.Fatal(err)
	}
	r, err := d.load(req.Name)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []VMInfo{v, d.localInfo(r)} {
		if len(item.Endpoints) != 3 {
			t.Fatal(item.Endpoints)
		}
		for i, e := range item.Endpoints {
			if e.Host != "127.0.0.1" || e.Port != ports[i] || e.Ready || (i > 0 && e.Kind != "tcp") {
				t.Fatal(e)
			}
		}
	}
	listeners[0].Close()
	listeners[1].Close()
	if err := d.Start(ctx, req.Name); err == nil || !strings.Contains(err.Error(), "port conflict") || h.spawns != 0 {
		t.Fatal("busy mapping", err)
	}
	listeners[2].Close()
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	if set("off") == nil {
		t.Fatal("changed live forwards")
	}
	want := fmt.Sprintf("user,id=net0,hostfwd=tcp:127.0.0.1:%d-:22,hostfwd=tcp:127.0.0.1:%d-:8080,hostfwd=tcp:127.0.0.1:%d-:80", ssh, a, b)
	for i, arg := range h.args {
		if arg == "-netdev" && h.args[i+1] == want {
			return
		}
	}
	t.Fatal("missing loopback mappings")
}
