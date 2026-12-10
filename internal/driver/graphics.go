package driver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"reims-linux/internal/graphics"
	"reims-linux/internal/poc"
)

// GraphicsState describes evidence, not a rendering heartbeat. QMP running and
// a visible SDL window never promote GuestValidation to verified.
type GraphicsState struct {
	Requested       string          `json:"requested"`
	Selected        string          `json:"selected"`
	Reason          string          `json:"reason"`
	Host            graphics.Host   `json:"host"`
	Declared        map[string]bool `json:"runtime_declared"`
	ProfileEvidence string          `json:"profile_evidence"`
	GuestValidation string          `json:"guest_validation"`
	Health          string          `json:"health"`
	FailureClass    string          `json:"failure_class,omitempty"`
	FailureReason   string          `json:"failure_reason,omitempty"`
	Recovery        string          `json:"recovery"`
	Pending2D       bool            `json:"pending_2d,omitempty"`
	UpdatedAt       time.Time       `json:"updated_at"`
	ProcessLogs     *ProcessLogs    `json:"process_logs,omitempty"`
}

func selectGraphics(c poc.Config, s Settings, host graphics.Host, declared map[string]bool, previous *GraphicsState) (*GraphicsState, error) {
	g := &GraphicsState{Requested: s.GPU, Selected: s.GPU, Host: host, Declared: declared, ProfileEvidence: "none", GuestValidation: "not_checked_in_this_guest", Health: "planned", Recovery: "stop gracefully, then invoke graphics-downgrade or set gpu=2d", UpdatedAt: time.Now()}
	profile, err := poc.ResolveGraphics(c, "auto", s.Display)
	if err != nil {
		return g, err
	}
	if previous != nil {
		g.FailureClass, g.FailureReason = previous.FailureClass, previous.FailureReason
		g.Pending2D = previous.Pending2D
	}
	if profile == "virgl" {
		g.ProfileEvidence = "docs/poc-results.md: Alpha10/11.0.0 host/irqchip=on split SDL; RTX 4050 GLX hardware rendering; installed driver and this guest not revalidated"
	}
	if s.GPU != "auto" {
		g.Reason = "explicit mode preserved; runtime declarations required; hardware and guest API not guaranteed"
		g.Pending2D = false
		return g, nil
	}
	g.Selected = "2d"
	switch {
	case s.Display == "none":
		g.Reason = "headless auto uses 2d; no SDL presentation or experimental Venus"
	case previous != nil && previous.Pending2D && s.GraphicsRecovery == "auto_2d":
		g.Reason = "authorized sticky 2d recovery after confirmed graphics failure and process exit; launch an explicit mode to reset"
	case profile != "virgl":
		g.Reason = "profile differs from PoC-validated VirGL configuration"
	case host.Error != "":
		g.Reason = "host GPU detection unavailable: " + host.Error
	case !host.PoCVirGLCandidate():
		g.Reason = "no active physical GPU with driver matching the PoC-tested RTX 4050 model; select explicit virgl to validate other hardware"
	case !declared["virgl"]:
		g.Reason = "runtime does not declare VirGL; auto conservatively selects 2d before spawn"
	default:
		g.Selected = "virgl"
		g.Reason = "PoC-validated profile and GPU model plus runtime VirGL declaration; this guest renderer remains unverified"
	}
	return g, nil
}

func (d *Driver) graphicsOptions(ctx context.Context, c poc.Config, r *Record) poc.Options {
	o := r.options(d.root)
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	host := d.services.DetectGraphics(probeCtx)
	cancel()
	o.SelectGraphics = func(p poc.ProbeReport) (string, error) {
		g, err := selectGraphics(c, r.Settings, host, p.Declared, r.Graphics)
		r.Graphics = g
		return g.Selected, err
	}
	return o
}

// Only specific graphics errors authorize graphics recovery. Generic QMP
// timeouts, WHPX/MMIO, media and network errors must remain unclassified.
func graphicsFailure(text string) string {
	s := strings.ToLower(text)
	for _, pattern := range []string{"vk_error_device_lost", "dxgi_error_device_removed", "dxgi_error_device_reset", "egl_context_lost"} {
		if strings.Contains(s, pattern) {
			return "device-loss"
		}
	}
	for _, pattern := range []string{"virgl renderer initialization failed", "failed to initialize virgl", "failed to initialize egl", "egl initialization failed", "opengl is not supported by the display backend", "failed to create opengl context", "failed to create vulkan instance"} {
		if strings.Contains(s, pattern) {
			return "gpu-initialization"
		}
	}
	return "unknown"
}

func (d *Driver) graphicsLog(r Record, format string, args ...any) {
	dir, err := d.dir(r.Name)
	if err != nil {
		return
	}
	f, err := os.CreateTemp(dir, "run-*.log")
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, format+"\n", args...)
	if r.Graphics != nil {
		b, _ := json.Marshal(r.Graphics)
		fmt.Fprintf(f, "graphics: %s\n", b)
	}
}

func (d *Driver) graphicsFailed(ctx context.Context, r *Record, cause error, spawnUnknown bool) error {
	if r.Graphics == nil {
		return nil
	}
	g := r.Graphics
	g.Health, g.FailureClass, g.FailureReason = "startup-unconfirmed", graphicsFailure(cause.Error()), diagnosticReason(cause.Error())
	g.UpdatedAt = time.Now()
	if spawnUnknown {
		g.Health = "spawn-outcome-unknown"
		if r.Lease == nil {
			g.Health = "spawn-rejected"
		}
	} else {
		// A successful PID response is necessary but insufficient. Require both
		// broker exit and recorded process identity exit through existing safety.
		checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		run, err := d.running(checkCtx, r)
		cancel()
		if err == nil && !run {
			g.Health = "exited-before-readiness"
			if r.Settings.GPU == "auto" && g.Selected != "2d" && r.Settings.GraphicsRecovery == "auto_2d" && g.FailureClass != "unknown" {
				g.Pending2D = true
				g.Recovery = "subsequent explicit Starts use 2d under graphics_recovery=auto_2d until an explicit GPU mode is launched; no respawn performed"
			}
		}
	}
	d.graphicsLog(*r, "startup failure; no automatic stop or respawn: %v", cause)
	return d.save(*r)
}

// GraphicsDiagnose is read-only with respect to the running guest. A symptom is
// an operator report, not a detected hang or confirmed device loss.
func (d *Driver) GraphicsDiagnose(ctx context.Context, name, symptom string) (VMInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if symptom != "" && symptom != "black-screen" && symptom != "device-loss" {
		return VMInfo{}, fmt.Errorf("symptom must be empty, black-screen or device-loss")
	}
	r, err := d.load(name)
	if err != nil {
		return VMInfo{}, err
	}
	if r.Graphics == nil {
		r.Graphics = &GraphicsState{Requested: r.Settings.GPU, Selected: "unknown", GuestValidation: "not_checked_in_this_guest", Recovery: "stop gracefully, then invoke graphics-downgrade", UpdatedAt: time.Now()}
	}
	if symptom != "" {
		r.Graphics.Health = "operator-reported-" + symptom
		r.Graphics.FailureClass = "operator-reported-" + symptom
		r.Graphics.FailureReason = "operator reported " + symptom + "; QMP and screenshots cannot prove rendering health or a hung guest"
		r.Graphics.UpdatedAt = time.Now()
		if err := d.save(r); err != nil {
			return VMInfo{}, err
		}
	}
	d.graphicsLog(r, "graphics diagnostics: symptom=%q; no power/input commands; inspect process_logs for host output availability; guest rendering workload required", symptom)
	v, err := d.show(ctx, name)
	if err == nil {
		v.DriverData["graphics_diagnostic"] = "query-status describes VM execution only; a black/missing screenshot or SDL window is not rendering proof; gracefully stop before downgrade"
		// QEMU -D is often empty because initialization errors go to stderr,
		// which the pinned broker discards. Any retained log signal can be old
		// or guest-originated, so it is diagnostic evidence only, never power
		// authority or an automatic downgrade trigger.
		dir, _ := d.dir(name)
		path := filepath.Join(dir, "qemu.log")
		logInfo := map[string]any{"path": path, "signal_class": "unknown", "scope": "unattributed log tail; not necessarily this launch; never authorizes automatic recovery", "stderr": "unavailable: pinned host discards QEMU stderr"}
		if err := plainFile(path); err == nil {
			if f, err := os.Open(path); err == nil {
				if st, err := f.Stat(); err == nil && st.Size() > 64<<10 {
					_, _ = f.Seek(st.Size()-(64<<10), io.SeekStart)
				}
				b, err := io.ReadAll(io.LimitReader(f, 64<<10))
				_ = f.Close()
				if err == nil {
					logInfo["signal_class"] = graphicsFailure(string(b))
					logInfo["tail"] = string(b)
				}
			}
		}
		v.DriverData["graphics_log"] = logInfo
		v.DriverData["process_logs"] = d.processLogEvidence(r)
	}
	return v, err
}

func (d *Driver) GraphicsDowngrade(ctx context.Context, name string) error {
	d.mu.lockFor(name)
	defer d.mu.Unlock()
	r, err := d.setRecord(ctx, SetRequest{Name: name, Changes: map[string]any{"gpu": "2d"}})
	if err != nil {
		return err
	}
	if r.Graphics == nil {
		r.Graphics = &GraphicsState{Selected: "not_started", GuestValidation: "not_checked_in_this_guest"}
	}
	r.Graphics.Requested = "2d"
	r.Graphics.Pending2D = false
	r.Graphics.Recovery = "operator authorized stopped-VM downgrade to 2d; start separately"
	r.Graphics.Health = "recovery-configured"
	r.Graphics.UpdatedAt = time.Now()
	if err := d.save(r); err != nil {
		return err
	}
	d.graphicsLog(r, "manual stopped-VM graphics downgrade; disk, firmware and launch lease safety preserved; settings now gpu=2d")
	return nil
}

func diagnosticReason(text string) string {
	// Keep failed operations loadable under the registry's 1 MiB limit even
	// when a host/QMP error contains a large payload. Full logs stay separate.
	if len(text) > 4096 {
		return text[:4096] + " [truncated; see logs]"
	}
	return text
}

func graphicsData(r Record) any {
	if r.Graphics != nil {
		return cloneGraphics(r.Graphics)
	}
	return map[string]any{"requested": r.Settings.GPU, "selected": "not_started", "guest_validation": "not_checked_in_this_guest", "recovery": "graphics-diagnose; stopped VM: graphics-downgrade"}
}

func cloneGraphics(g *GraphicsState) *GraphicsState {
	if g == nil {
		return nil
	}
	copy := *g
	copy.Declared = maps.Clone(g.Declared)
	copy.Host.Adapters = slices.Clone(g.Host.Adapters)
	if g.ProcessLogs != nil {
		logs := *g.ProcessLogs
		copy.ProcessLogs = &logs
	}
	return &copy
}

func (d *Driver) graphicsReady(r Record) error {
	if r.Graphics == nil {
		return nil
	}
	// Successful readiness replaces current lifecycle health, but preserves
	// the last failure/report because readiness cannot disprove a black screen.
	r.Graphics.Health = "qmp-running-rendering-unverified"
	r.Graphics.UpdatedAt = time.Now()
	return d.save(r)
}
