package poc

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

type outputRunner string

func (r outputRunner) Run(_ context.Context, _ Command, w io.Writer) error {
	_, err := fmt.Fprint(w, string(r))
	return err
}

func TestProbeOutputBoundedAndNotTrustedAfterTruncation(t *testing.T) {
	e := capture(context.Background(), outputRunner(strings.Repeat("x", 300<<10)), Command{Executable: "synthetic"})
	if len(e.Output) != 256<<10 || !strings.Contains(e.Error, "exceeded") {
		t.Fatalf("unbounded/trusted output length=%d err=%q", len(e.Output), e.Error)
	}
}

func TestExecRunnerEnvironmentHelper(t *testing.T) {
	if os.Getenv("REIMS_POC_ENV_HELPER") != "1" {
		return
	}
	fmt.Fprintln(os.Stdout, "scaling="+os.Getenv("SDL_RENDER_SCALE_QUALITY"))
}

func TestExecRunnerAppliesEnvironmentWithoutGlobalMutation(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	before := os.Getenv("SDL_RENDER_SCALE_QUALITY")
	var out bytes.Buffer
	err = (ExecRunner{}).RunEnv(context.Background(), Command{Executable: exe, Args: []string{"-test.run=^TestExecRunnerEnvironmentHelper$"}}, []string{"REIMS_POC_ENV_HELPER=1", "SDL_RENDER_SCALE_QUALITY=nearest"}, &out)
	if err != nil || !strings.Contains(out.String(), "scaling=nearest") || os.Getenv("SDL_RENDER_SCALE_QUALITY") != before {
		t.Fatalf("environment not isolated: %v %s", err, out.String())
	}
}

type envFakeRunner struct {
	fakeRunner
	environment []string
}

func (r *envFakeRunner) RunEnv(ctx context.Context, c Command, env []string, w io.Writer) error {
	r.environment = append([]string(nil), env...)
	return r.Run(ctx, c, w)
}

func TestLaunchAppliesPlannedSDLScaling(t *testing.T) {
	c, o := fixture(t)
	c = testedGraphicsConfig(t, c)
	o.Width, o.Height, o.Scaling = 1920, 1080, "linear"
	r := &envFakeRunner{fakeRunner: fakeRunner{version: "11.0.0"}}
	if _, err := Launch(context.Background(), c, o, r, io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(r.environment) != 1 || r.environment[0] != "SDL_RENDER_SCALE_QUALITY=linear" {
		t.Fatalf("Launch ignored environment %v", r.environment)
	}
}

func TestHeadlessDoesNotRequireSDLDeclaration(t *testing.T) {
	p := ProbeReport{Declared: map[string]bool{"whpx": true, "2d": true}}
	if err := requireMode(p, "2d", "none"); err != nil {
		t.Fatal(err)
	}
	if err := requireMode(p, "2d", "sdl"); err == nil {
		t.Fatal("SDL declaration not required for SDL display")
	}
	if err := requireMode(p, "virgl", "none"); err == nil {
		t.Fatal("headless skipped GPU declaration")
	}
}
