package driver

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestPanelSettings(t *testing.T) {
	d, _, req := fixture(t)
	if _, err := d.Create(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	a := Adapter{driver: d}
	call := func(args map[string]string) (any, error) {
		raw, err := json.Marshal(map[string]any{"command": "linux-tools", "args": args})
		if err != nil {
			t.Fatal(err)
		}
		return a.command(t.Context(), raw)
	}
	settings := map[string]string{"vm": req.Name, "op": "save", "cpus": "3", "gpu": "2d", "memory_mib": "3072", "ssh_port": "2226", "port_forwards": "18080:8080"}
	if _, err := call(settings); err != nil {
		t.Fatal(err)
	}
	settings["port_forwards"] = "2226:80"
	if _, err := call(settings); err == nil {
		t.Fatal("accepted conflicting ports")
	}
	delete(settings, "port_forwards")
	if _, err := call(settings); err == nil {
		t.Fatal("silently cleared ports")
	}
	got, err := call(map[string]string{"vm": req.Name, "op": "read"})
	if err != nil {
		t.Fatal(err)
	}
	m := got.(map[string]any)
	if len(m) != 6 || m["cpus"] != 3 || m["gpu"] != "2d" || m["memory_mib"] != 3072 || m["ssh_port"] != 2226 || m["port_forwards"] != "18080:8080" {
		t.Fatal(m)
	}
	// A separate host settings dialog saved newer hardware after this read.
	if err := d.Set(t.Context(), SetRequest{Name: req.Name, Changes: map[string]any{"cpus": 8}}); err != nil {
		t.Fatal(err)
	}
	for _, ports := range []string{"18081:8081", ""} {
		if _, err := call(map[string]string{"vm": req.Name, "op": "save", "partial": "yes", "port_forwards": ports}); err != nil {
			t.Fatal(err)
		}
		r, err := d.load(req.Name)
		if err != nil || r.Settings.CPUs != 8 || r.Settings.SSHPort != 2226 || r.Settings.PortForwards != ports {
			t.Fatalf("partial save lost host settings: %+v %v", r.Settings, err)
		}
	}
	for _, name := range []string{"", "../bad", ID + ":" + req.Name, "missing"} {
		if _, err := call(map[string]string{"vm": name, "op": "read"}); err == nil {
			t.Fatal("accepted foreign VM", name)
		}
	}
}

func TestPanelTaskIsolation(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	task := &panelTask{input: w, status: "connecting", op: "clipboard", direction: "host-to-guest"}
	var d Driver
	d.panel.byVM = map[string]map[string]*panelTask{"one": {"clipboard": task}}
	defer d.Close()
	stream := clipboardStatus{pool: &d.panel, task: task}
	for _, s := range []string{"synchronizing new text ", "selections (host-to-guest)\n"} {
		io.Copy(&stream, strings.NewReader(s))
	}
	if d.panel.snapshot("one")["clipboard"] != "active" || len(d.panel.snapshot("two")) != 0 {
		t.Fatal("bad status or cross-VM leak")
	}
	io.WriteString(&stream, "disconnected: example\n")
	if task.status != "connecting" {
		t.Fatal(task.status)
	}
	if d.panel.forget("one") == nil {
		t.Fatal("forgot active tool")
	}
	for _, name := range []string{"two", "one"} {
		if _, err := d.panelCommand(t.Context(), map[string]string{"vm": name, "op": "stop", "task": "clipboard"}); err != nil {
			t.Fatal(err)
		}
		if (task.status == "stopping") != (name == "one") {
			t.Fatal("stopped wrong VM")
		}
	}
	if _, err := r.Read(make([]byte, 1)); err != io.EOF {
		t.Fatal(err)
	}
}

func TestShareStopFailure(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	task := &panelTask{input: w, op: "share", status: "stopping", port: "9443", shareMode: "rw"}
	if !task.finish(io.ErrUnexpectedEOF, "") || task.status != "failed" || task.input != nil {
		t.Fatal("interrupted share stop must be visible and allow restart")
	}
	clean := panelTask{op: "share", status: "stopping"}
	if clean.finish(nil, "") {
		t.Fatal("clean stop retained task")
	}
	clip := panelTask{op: "clipboard", status: "stopping"}
	if clip.finish(io.ErrClosedPipe, "") {
		t.Fatal("normal clipboard cancellation reported as failure")
	}
}

func TestShareSnapshotMode(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	task := &panelTask{input: w, status: "active", op: "share", port: "9443"}
	p := panelTasks{byVM: map[string]map[string]*panelTask{"one": {"share": task}}}
	for _, mode := range []string{"rw", "ro"} {
		task.shareMode = mode
		if got := p.snapshot("one"); got["shareMode"] != mode || got["port"] != "9443" {
			t.Fatal(got)
		}
	}
	task.input = nil
	if _, ok := p.snapshot("one")["shareMode"]; ok {
		t.Fatal("inactive share retained permissions")
	}
}
