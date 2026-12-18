package driver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Long-running tools belong to the driver's VM, not to an iframe lifetime.
// Never persist account information, file selections or command lines.
type panelTasks struct {
	mu     sync.Mutex
	closed bool
	byVM   map[string]map[string]*panelTask
}
type panelTask struct {
	input     io.WriteCloser
	status    string
	op        string
	direction string
	port      string
	shareMode string
}

func (p *panelTasks) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for _, tasks := range p.byVM {
		for _, t := range tasks {
			if t.input != nil {
				t.input.Close()
			}
		}
	}
}
func (p *panelTasks) forget(name string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, t := range p.byVM[name] {
		if t.input != nil {
			return errors.New("stop active Linux tools first")
		}
	}
	delete(p.byVM, name)
	return nil
}
func (p *panelTasks) stopGuest(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, t := range p.byVM[name] {
		if k == "share" {
			continue
		}
		if t.input == nil {
			delete(p.byVM[name], k)
		} else {
			t.status = "stopping"
			t.input.Close()
		}
	}
}
func (p *panelTasks) snapshot(name string) map[string]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	reply := map[string]string{}
	for k, t := range p.byVM[name] {
		reply[k] = t.status
		if k == "share" {
			reply["shareOp"] = t.op
			if t.input != nil && t.port != "" {
				reply["port"] = t.port
				reply["shareMode"] = t.shareMode
			}
		}
		if k == "clipboard" && t.input != nil {
			reply["direction"] = t.direction
		}
		if k == "guest" {
			reply["operation"] = t.op
		}
	}
	return reply
}

func (d *Driver) panelCommand(ctx context.Context, a map[string]string) (any, error) {
	name, op := a["vm"], a["op"]
	if err := validName(name); err != nil {
		return nil, err
	}
	if op == "poll" {
		return d.panel.snapshot(name), nil
	}
	if op == "stop" {
		p := &d.panel
		p.mu.Lock()
		defer p.mu.Unlock()
		if t := p.byVM[name][a["task"]]; t != nil && t.input != nil && t.status != "stopping" {
			t.status = "stopping"
			return true, t.input.Close()
		}
		return true, nil
	}
	if op == "save" {
		changes := map[string]any{}
		partial := a["partial"] == "yes"
		for _, k := range []string{"cpus", "memory_mib", "ssh_port"} {
			raw, ok := a[k]
			if !ok && partial {
				continue
			}
			n, err := strconv.Atoi(raw)
			if err != nil {
				return nil, fmt.Errorf("invalid %s", k)
			}
			changes[k] = n
		}
		for _, k := range []string{"gpu", "port_forwards"} {
			v, ok := a[k]
			if !ok && partial {
				continue
			}
			if !ok {
				return nil, fmt.Errorf("missing %s", k)
			}
			changes[k] = v
		}
		if len(changes) == 0 {
			return nil, errors.New("missing settings")
		}
		if err := d.Set(ctx, SetRequest{Name: name, Changes: changes}); err != nil {
			return nil, err
		}
		return true, nil
	}
	d.mu.Lock()
	r, err := d.load(name)
	d.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if op == "read" {
		s := r.Settings
		return map[string]any{"cpus": s.CPUs, "memory_mib": s.MemoryMiB, "gpu": s.GPU, "ssh_port": s.SSHPort, "port_forwards": s.PortForwards, "tasks": d.panel.snapshot(name)}, nil
	}
	bin := filepath.Join(filepath.Dir(d.root), "desktop")
	if err := checkDesktop(bin, desktopHashes); err != nil {
		return nil, err
	}
	if op == "pick" {
		kind := a["kind"]
		if kind != "file" && kind != "folder" {
			return nil, errors.New("invalid selection")
		}
		cmd := exec.CommandContext(ctx, filepath.Join(bin, "reims-manager.exe"), "--pick", kind)
		out, err := cmd.Output()
		return strings.TrimRight(string(out), "\r\n"), err
	}
	// Recheck the live lease under the lifecycle lock after hashing the tools.
	d.mu.Lock()
	defer d.mu.Unlock()
	current, err := d.load(name)
	if err != nil {
		return nil, err
	}
	if current.Token != r.Token {
		return nil, errors.New("VM changed")
	}
	dir, _ := d.dir(name)
	var cmd *exec.Cmd
	group := "guest"
	task := &panelTask{op: op, direction: a["direction"]}
	switch op {
	case "pair", "share":
		group = "share"
		args := []string{"pair", "--keys", a["keys"], "--ip", "10.0.2.2"}
		if op == "share" {
			port, err := strconv.Atoi(a["port"])
			if err != nil || port < 1024 || port > 65535 {
				return nil, errors.New("invalid share port")
			}
			task.port = strconv.Itoa(port)
			task.shareMode = "ro"
			if a["write"] == "yes" {
				task.shareMode = "rw"
			}
			args = []string{"serve", "--keys", a["keys"], "--listen", "127.0.0.1:" + task.port, "--" + task.shareMode, "work=" + a["folder"]}
		}
		cmd = exec.Command(filepath.Join(bin, "reims-share.exe"), args...)
	case "detect", "ensure", "install", "rollback", "uninstall", "send", "clipboard", "follow":
		if current.Lease == nil || current.Lease.Authority != d.services.Authority {
			return nil, errors.New("VM is not running")
		}
		if _, _, err := GuestConnection(dir); err != nil {
			return nil, err
		}
		args := []string{"-vm-dir", dir, "-user", a["user"], "-identity", a["identity"], "-known-hosts", a["known"], "-guest", filepath.Join(bin, "reims-guest")}
		switch op {
		case "send":
			args = append(args, "-file", a["file"])
		case "clipboard":
			switch a["direction"] {
			case "host-to-guest", "guest-to-host", "bidirectional":
			default:
				return nil, errors.New("invalid clipboard direction")
			}
			args = append(args, "-direction", a["direction"])
			group = op
		case "follow":
			group = op
		}
		cmd = exec.Command(filepath.Join(bin, "reims-tools.exe"), append(args, op)...)
	default:
		return nil, errors.New("unknown Linux tool")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return true, d.panel.start(name, group, task, cmd)
}

func (p *panelTasks) start(name, group string, t *panelTask, cmd *exec.Cmd) error {
	op := t.op
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("driver closed")
	}
	if p.byVM == nil {
		p.byVM = make(map[string]map[string]*panelTask)
	}
	tasks := p.byVM[name]
	if tasks == nil {
		tasks = make(map[string]*panelTask)
		p.byVM[name] = tasks
	}
	for k, t := range tasks {
		if t.input == nil {
			continue
		}
		if k == group || (k != "share" && group != "share" && (changesAgent(op) || changesAgent(t.op))) {
			return errors.New("stop conflicting tools first")
		}
	}
	if group == "clipboard" {
		for _, other := range p.byVM {
			if t := other[group]; t != nil && t.input != nil {
				return errors.New("clipboard already active on another VM")
			}
		}
	}
	cmd.Env = append(os.Environ(), "REIMS_MANAGER_PIPE=1")
	hidePanelConsole(cmd)
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	t.input, t.status = input, "active"
	var output strings.Builder
	if op == "detect" || op == "ensure" {
		cmd.Stdout = &output
	}
	if op == "clipboard" {
		cmd.Stderr = &clipboardStatus{pool: p, task: t}
		t.status = "connecting"
	}
	if err := cmd.Start(); err != nil {
		input.Close()
		return err
	}
	tasks[group] = t
	go func() {
		err := cmd.Wait()
		p.mu.Lock()
		defer p.mu.Unlock()
		if !t.finish(err, output.String()) {
			delete(tasks, group)
		}
	}()
	return nil
}

// Keep a failed share stop visible so an interrupted transfer isn't reported
// as a clean shutdown. Other cancelled operations retain their existing behavior.
func (t *panelTask) finish(err error, output string) bool {
	t.input = nil
	switch {
	case t.status == "stopping" && (t.op != "share" || err == nil):
		return false
	case err != nil:
		t.status = "failed"
	case t.op == "detect" || t.op == "ensure":
		t.status = strings.TrimSpace(output)
	case t.op == "clipboard" || t.op == "follow" || t.op == "share":
		return false
	default:
		t.status = "done"
	}
	return true
}

func changesAgent(op string) bool {
	return op == "ensure" || op == "install" || op == "uninstall" || op == "rollback"
}

// Report only protocol status. Never forward guest text or raw SSH logs.
type clipboardStatus struct {
	pool *panelTasks
	task *panelTask
	line string
}

func (s *clipboardStatus) Write(b []byte) (int, error) {
	s.pool.mu.Lock()
	defer s.pool.mu.Unlock()
	lines := strings.Split(s.line+string(b), "\n")
	s.line = lines[len(lines)-1]
	if len(s.line) > 1024 {
		s.line = ""
	}
	for _, line := range lines[:len(lines)-1] {
		if s.task.status == "stopping" {
			break
		}
		if strings.HasPrefix(line, "synchronizing new text selections") {
			s.task.status = "active"
		}
		if strings.HasPrefix(line, "disconnected:") || strings.HasPrefix(line, "clipboard paused") {
			s.task.status = "connecting"
		}
	}
	return len(b), nil
}
