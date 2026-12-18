package driver

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/Nwflower/reims-go/pkg/pluginsdk"
	"reims-linux/internal/graphics"
	"reims-linux/internal/poc"
)

const PluginID = "community.reims-linux"
const ID = "community.driver.reims-linux"

// The driver serves screenshots without exposing its private QMP socket.
var Capabilities = []string{"uefi_iso", "ssh", "console_screenshot"}

type Host interface {
	SpawnVMProcessWithRef(context.Context, pluginsdk.VMRef, string, []string, string, []string) (int, error)
	StopVMProcessByRef(context.Context, pluginsdk.VMRef) error
	IsVMProcessRunningByRef(context.Context, pluginsdk.VMRef) (bool, error)
}
type Control interface {
	Status(context.Context) (string, error)
	Powerdown(context.Context) error
	Close() error
}
type Services struct {
	Host   Host
	Runner poc.Runner
	// Authority identifies this host process incarnation, not the sidecar PID.
	Authority       string
	Dial            func(context.Context, string, int) (Control, error)
	ShutdownTimeout time.Duration
	// BootGrace mitigates an early ACPI press before guest power-key handling
	// is ready. Zero selects 90s; negative is for injected test services.
	BootGrace       time.Duration
	ProcessIdentity func(int) (string, bool, error)
	RestoreDisplay  func(context.Context, DisplayTarget) (string, error)
	WindowFrame     func(DisplayTarget) ([]byte, error)
	DetectGraphics  graphics.Detector
}
type Settings struct {
	RuntimeConfig    string `json:"runtime_config"`
	CPUs             int    `json:"cpus"`
	MemoryMiB        int    `json:"memory_mib"`
	DiskGiB          int    `json:"disk_gib"`
	ISO              string `json:"iso"`
	ISOSHA256        string `json:"iso_sha256"`
	GPU              string `json:"gpu"`
	Display          string `json:"display"`
	SSHPort          int    `json:"ssh_port"`
	PortForwards     string `json:"port_forwards,omitempty"`
	GraphicsRecovery string `json:"graphics_recovery"`
	DisplayWidth     int    `json:"display_width"`
	DisplayHeight    int    `json:"display_height"`
	SDLScaling       string `json:"sdl_scaling"`
}
type Lease struct {
	Authority       string    `json:"authority"`
	Socket          string    `json:"socket"`
	PID             int       `json:"pid"`
	ProcessIdentity string    `json:"process_identity,omitempty"`
	DisplayName     string    `json:"display_name,omitempty"`
	LaunchedAt      time.Time `json:"launched_at,omitzero"`
}
type Record struct {
	Version  int            `json:"version"`
	DriverID string         `json:"driver_id"`
	Name     string         `json:"name"`
	Token    string         `json:"token"`
	Settings Settings       `json:"settings"`
	Prepared bool           `json:"prepared"`
	Detached bool           `json:"detached,omitempty"`
	Lease    *Lease         `json:"lease,omitempty"`
	Graphics *GraphicsState `json:"graphics,omitempty"`
}
type VMInfo struct {
	Name         string                 `json:"name"`
	DriverID     string                 `json:"driver_id"`
	State        string                 `json:"state"`
	PID          *int                   `json:"pid,omitempty"`
	CPUs         int                    `json:"cpus"`
	Memory       string                 `json:"memory"`
	DiskSummary  string                 `json:"disk_summary"`
	Directory    string                 `json:"directory"`
	DiskPath     string                 `json:"disk_path"`
	Network      bool                   `json:"network"`
	SSHPort      int                    `json:"ssh_port,omitempty"`
	Capabilities []string               `json:"capabilities"`
	GuestOS      pluginsdk.GuestOSInfo  `json:"guest_os"`
	Phase        string                 `json:"phase"`
	Endpoints    []pluginsdk.VMEndpoint `json:"endpoints,omitempty"`
	DriverData   map[string]any         `json:"driver_data"`
}
type CreateRequest struct {
	DriverID string         `json:"driver_id"`
	Name     string         `json:"name"`
	Dir      string         `json:"dir"`
	Options  map[string]any `json:"options"`
}
type SetRequest struct {
	Name    string         `json:"name"`
	Changes map[string]any `json:"changes"`
}
type Issue struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func ref(name string) pluginsdk.VMRef { return pluginsdk.VMRef{DriverID: ID, Name: name} }
func phase(r Record) string {
	if r.Settings.ISO != "" {
		return "installer"
	}
	return "normal"
}
func (r Record) options(root string) poc.Options {
	return poc.Options{Root: root, Name: r.Name, ISO: r.Settings.ISO, ISOSHA256: r.Settings.ISOSHA256, Mode: r.Settings.GPU, Display: r.Settings.Display, Width: r.Settings.DisplayWidth, Height: r.Settings.DisplayHeight, Scaling: r.Settings.SDLScaling, MemoryMiB: r.Settings.MemoryMiB, CPUs: r.Settings.CPUs, DiskGiB: r.Settings.DiskGiB, AllowBlankDisk: true, RequireExistingDisk: r.Prepared}
}
func (s *Services) defaults() {
	if s.Runner == nil {
		s.Runner = poc.ExecRunner{}
	}
	if s.ShutdownTimeout == 0 {
		s.ShutdownTimeout = 45 * time.Second
	}
	if s.BootGrace == 0 {
		s.BootGrace = 90 * time.Second
	}
	if s.ProcessIdentity == nil {
		s.ProcessIdentity = InspectProcess
	}
	if s.RestoreDisplay == nil {
		s.RestoreDisplay = restoreSDLDisplay
	}
	if s.WindowFrame == nil {
		s.WindowFrame = DisplayTarget.WindowFrame
	}
	if s.DetectGraphics == nil {
		s.DetectGraphics = graphics.Detect
	}
}
func copyOutput(w io.Writer, format string, args ...any) { _, _ = fmt.Fprintf(w, format, args...) }
