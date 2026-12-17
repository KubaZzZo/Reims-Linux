package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/Nwflower/reims-go/pkg/pluginsdk"
)

type Adapter struct {
	server *pluginsdk.Server
	mu     sync.Mutex
	driver *Driver
	open   func(pluginsdk.InitInfo) (*Driver, error)
}

func Register(server *pluginsdk.Server) *Adapter {
	a := &Adapter{server: server}
	server.SetCapability("driver", true)
	for _, method := range []string{"list", "show", "validateCreate", "create", "validateSet", "set", "start", "stop", "delete", "phase", "logs", "invokeAction", "console.screenshot"} {
		method := method
		server.Handle("driver/"+method, func(ctx context.Context, raw json.RawMessage) (any, error) { return a.handle(ctx, method, raw) })
	}
	server.Handle("command/invoke", a.command)
	return a
}

func (a *Adapter) command(ctx context.Context, raw json.RawMessage) (any, error) {
	var req struct {
		Command string            `json:"command"`
		Args    map[string]string `json:"args"`
	}
	if err := decode(raw, &req); err != nil {
		return nil, err
	}
	if req.Command == "linux-tools" {
		d, err := a.get()
		if err != nil {
			return nil, err
		}
		return d.panelCommand(ctx, req.Args)
	}
	if req.Command == "linux-manager" {
		for k := range req.Args {
			if k != "vm" {
				return nil, fmt.Errorf("unknown manager argument")
			}
		}
		d, err := a.get()
		if err != nil {
			return nil, err
		}
		return d.openManager(req.Args["vm"])
	}
	if req.Command == "dev-ports" {
		ports := req.Args["ports"]
		if req.Args["name"] == "" || ports == "" || len(req.Args) != 2 {
			return nil, fmt.Errorf("dev-ports requires name and ports=host:guest,... or ports=off")
		}
		if ports == "off" {
			ports = ""
		}
		request, _ := json.Marshal(SetRequest{Name: req.Args["name"], Changes: map[string]any{"port_forwards": ports}})
		return a.handle(ctx, "set", request)
	}
	if req.Command != "graphics-diagnose" && req.Command != "graphics-downgrade" {
		return nil, fmt.Errorf("unsupported command %q", req.Command)
	}
	for k := range req.Args {
		if k != "name" && !(req.Command == "graphics-diagnose" && k == "symptom") {
			return nil, fmt.Errorf("unknown graphics command argument %q", k)
		}
	}
	if req.Args["name"] == "" {
		return nil, fmt.Errorf("graphics command requires name=<plugin-owned VM name>")
	}
	request, _ := json.Marshal(map[string]any{"action": req.Command, "vm_name": req.Args["name"], "symptom": req.Args["symptom"]})
	return a.handle(ctx, "invokeAction", request)
}
func (a *Adapter) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.driver != nil {
		return a.driver.Close()
	}
	return nil
}
func (a *Adapter) get() (*Driver, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.driver != nil {
		return a.driver, nil
	}
	info := a.server.InitInfo()
	if info.PluginID != PluginID || info.DataDir == "" {
		return nil, fmt.Errorf("host handshake with matching pluginId and dataDir required")
	}
	if !info.HasFeature("host.vm.spawn.ref") {
		return nil, fmt.Errorf("host does not advertise host.vm.spawn.ref")
	}
	if a.open != nil {
		d, err := a.open(info)
		if err != nil {
			return nil, err
		}
		a.driver = d
		return d, nil
	}
	authority, err := HostAuthority()
	if err != nil {
		return nil, err
	}
	d, err := Open(info.DataDir, Services{Host: &loggingHost{Server: a.server}, Authority: authority, Dial: DialLocalQMP})
	if err != nil {
		return nil, err
	}
	a.driver = d
	return d, nil
}
func decode(raw json.RawMessage, out any) error {
	if len(raw) == 0 || string(raw) == "null" {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(out); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("trailing RPC JSON")
	}
	return nil
}

func driverCallTimeout(method, action string) time.Duration {
	if method == "stop" || (method == "invokeAction" && action == "restart") {
		return 3 * time.Minute
	}
	return 2 * time.Minute
}

func (a *Adapter) handle(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	var request struct {
		Name      string           `json:"name"`
		Ref       *pluginsdk.VMRef `json:"ref"`
		Force     bool             `json:"force"`
		KeepFiles bool             `json:"keep_files"`
		Serial    bool             `json:"serial"`
		VMName    string           `json:"vm_name"`
		Action    string           `json:"action"`
		Symptom   string           `json:"symptom"`
		Params    struct {
			Symptom string `json:"symptom"`
		} `json:"params"`
		Intents []json.RawMessage `json:"intents"`
	}
	if err := decode(raw, &request); err != nil {
		return nil, err
	}
	// SDK inbound calls have no deadline. The cold-boot Stop allowance also
	// applies to Restart's Stop phase; unrelated operations keep their bound.
	ctx, cancel := context.WithTimeout(ctx, driverCallTimeout(method, request.Action))
	defer cancel()
	d, err := a.get()
	if err != nil {
		return nil, err
	}
	if request.Ref != nil {
		if request.Ref.DriverID != "" && request.Ref.DriverID != ID {
			return nil, fmt.Errorf("foreign VMRef driver")
		}
		if request.Name != "" && request.Name != request.Ref.Name {
			return nil, fmt.Errorf("VMRef name mismatch")
		}
		request.Name = request.Ref.Name
	}
	switch method {
	case "console.screenshot":
		var frame struct {
			Path   string
			Region json.RawMessage
		}
		if err := json.Unmarshal(raw, &frame); err != nil {
			return nil, err
		}
		if len(frame.Region) > 0 && string(frame.Region) != "null" {
			return nil, fmt.Errorf("cropping is unsupported")
		}
		if err := d.capture(ctx, request.Name, frame.Path); err != nil {
			return nil, err
		}
		return map[string]string{"format": "ppm"}, nil
	case "list":
		vms, err := d.List(ctx)
		return map[string]any{"vms": vms}, err
	case "show":
		return d.Show(ctx, request.Name)
	case "validateCreate", "create":
		var req CreateRequest
		if err := decode(raw, &req); err != nil {
			return nil, err
		}
		if method == "validateCreate" {
			return map[string]any{"issues": d.ValidateCreate(ctx, req)}, nil
		}
		dir, err := d.Create(ctx, req)
		return map[string]any{"directory": dir}, err
	case "validateSet", "set":
		var req SetRequest
		if err := decode(raw, &req); err != nil {
			return nil, err
		}
		if request.Name != "" {
			req.Name = request.Name
		}
		if method == "validateSet" {
			return map[string]any{"issues": d.ValidateSet(ctx, req)}, nil
		}
		return nil, d.Set(ctx, req)
	case "start":
		if len(request.Intents) != 0 {
			return nil, fmt.Errorf("external runtime does not implement host start intents")
		}
		return nil, d.Start(ctx, request.Name)
	case "stop":
		return nil, d.Stop(ctx, request.Name, request.Force)
	case "delete":
		return nil, d.Delete(ctx, request.Name, request.KeepFiles)
	case "phase":
		p, err := d.Phase(ctx, request.Name)
		return map[string]any{"phase": p}, err
	case "logs":
		logs, err := d.Logs(ctx, request.Name, request.Serial)
		return map[string]any{"content": logs}, err
	case "invokeAction":
		if request.VMName != "" && request.Name != "" && request.VMName != request.Name {
			return nil, fmt.Errorf("action VM name mismatch")
		}
		if request.VMName == "" {
			request.VMName = request.Name
		}
		if request.Action == "graphics-diagnose" {
			if request.Symptom != "" && request.Params.Symptom != "" && request.Symptom != request.Params.Symptom {
				return nil, fmt.Errorf("graphics symptom mismatch")
			}
			if request.Symptom == "" {
				request.Symptom = request.Params.Symptom
			}
			return d.GraphicsDiagnose(ctx, request.VMName, request.Symptom)
		}
		if request.Action == "graphics-downgrade" {
			return nil, d.GraphicsDowngrade(ctx, request.VMName)
		}
		if request.Action == "eject" {
			return nil, d.Set(ctx, SetRequest{Name: request.VMName, Changes: map[string]any{"iso": "", "iso_sha256": ""}})
		}
		if request.Action == "restart" {
			return nil, d.Restart(ctx, request.VMName)
		}
		return nil, fmt.Errorf("unsupported action %q", request.Action)
	}
	return nil, fmt.Errorf("unsupported driver method")
}
