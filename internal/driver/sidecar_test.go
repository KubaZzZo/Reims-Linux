package driver

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Nwflower/reims-go/pkg/drivertest"
	"github.com/Nwflower/reims-go/pkg/pluginsdk"
)

// Only the Go test binary has this helper. The shipped driver executable has
// no test flags, environment bypasses, simulated runtime, or injected host.
func TestSidecarFixture(t *testing.T) {
	if os.Getenv("REIMS_LINUX_TEST_SIDECAR") != "1" {
		return
	}
	s := pluginsdk.New()
	a := Register(s)
	a.open = func(info pluginsdk.InitInfo) (*Driver, error) {
		return Open(info.DataDir, Services{Host: s, Runner: syntheticRunner{}, Authority: "drivertest-host:1", BootGrace: -1, Dial: func(_ context.Context, _ string, _ int) (Control, error) { return wireControl{s: s}, nil }, ShutdownTimeout: time.Second, ProcessIdentity: func(int) (string, bool, error) { return "synthetic-creation-identity", false, nil }, RestoreDisplay: func(context.Context, DisplayTarget) (string, error) { return "synthetic display; unchanged", nil }})
	}
	err := s.Serve(context.Background())
	_ = a.Close()
	if err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

type wireControl struct{ s *pluginsdk.Server }

func (w wireControl) Close() error                           { return nil }
func (w wireControl) Status(context.Context) (string, error) { return "running", nil }
func (w wireControl) Powerdown(ctx context.Context) error {
	// The upstream runner only simulates the process authority. Simulate the
	// guest exiting by clearing its tracked VMRef through the runner's API.
	return w.s.StopVMProcessByRef(ctx, ref("wire-vm"))
}
func TestPublicSidecarContract(t *testing.T) {
	_, _, req := fixture(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	drivertest.RunSidecar(t, drivertest.SidecarConfig{ExePath: exe, Args: []string{"-test.run=^TestSidecarFixture$"}, Env: []string{"REIMS_LINUX_TEST_SIDECAR=1"}, PluginID: PluginID, DriverID: ID, Capabilities: Capabilities, Logs: true, Phase: true, Suite: drivertest.Config{VMName: "wire-vm", CreateOptions: req.Options, Settle: time.Second}})
}
