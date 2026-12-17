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
