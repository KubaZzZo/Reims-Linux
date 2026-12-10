package poc

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"
)

type Command struct {
	Executable string   `json:"executable"`
	Args       []string `json:"args"`
}

// Runner receives an argument vector, never a shell command string.
type Runner interface {
	Run(context.Context, Command, io.Writer) error
}

// EnvironmentRunner is optional for injected runners. Launch refuses a nonempty
// environment if a runner cannot apply it, rather than silently ignoring it.
type EnvironmentRunner interface {
	RunEnv(context.Context, Command, []string, io.Writer) error
}
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, c Command, out io.Writer) error {
	return (ExecRunner{}).RunEnv(ctx, c, nil, out)
}

func (ExecRunner) RunEnv(ctx context.Context, c Command, env []string, out io.Writer) error {
	cmd := exec.CommandContext(ctx, c.Executable, c.Args...)
	cmd.Dir = filepath.Dir(c.Executable)
	cmd.Stdout, cmd.Stderr = out, out
	if len(env) != 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	return cmd.Run()
}

type Evidence struct {
	Command Command `json:"command"`
	Output  string  `json:"output"`
	Error   string  `json:"error,omitempty"`
}

type ProbeReport struct {
	Kind           string          `json:"kind"`
	Profile        string          `json:"profile"`
	VersionMatches bool            `json:"versionMatches"`
	Declared       map[string]bool `json:"declared"`
	Runtime        string          `json:"runtime"`
	Evidence       []Evidence      `json:"evidence"`
}

func capture(ctx context.Context, r Runner, c Command) Evidence {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	b := boundedOutput{limit: 256 << 10}
	err := r.Run(ctx, c, &b)
	if err == nil && b.exceeded {
		err = fmt.Errorf("probe output exceeded 256 KiB")
	}
	e := Evidence{Command: c, Output: b.buffer.String()}
	if err != nil {
		e.Error = err.Error()
	}
	return e
}

type boundedOutput struct {
	buffer   bytes.Buffer
	limit    int
	exceeded bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	n := len(p)
	remaining := b.limit - b.buffer.Len()
	if len(p) > remaining {
		b.exceeded = true
		p = p[:remaining]
	}
	_, _ = b.buffer.Write(p)
	return n, nil
}

var reportedVersion = regexp.MustCompile(`\bversion ([0-9]+\.[0-9]+\.[0-9]+)\b`)

func matchesVersion(e Evidence, want string) bool {
	m := reportedVersion.FindStringSubmatch(e.Output)
	return e.Error == "" && len(m) == 2 && m[1] == want
}

func hasToken(s, token string) bool {
	return regexp.MustCompile(`(?m)(^|[\s\"])` + regexp.QuoteMeta(token) + `($|[\s\",=])`).MatchString(s)
}

func Probe(ctx context.Context, c Config, r Runner) (ProbeReport, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	report := ProbeReport{Kind: "static-help", Profile: c.Profile, Runtime: "未验证：help 声明不证明 WHPX、SDL 或宿主 GPU 能真实运行", Declared: map[string]bool{}}
	queries := []Command{
		{Executable: c.QEMU, Args: []string{"--version"}}, {Executable: c.QEMUImg, Args: []string{"--version"}},
		{Executable: c.QEMU, Args: []string{"-accel", "help"}}, {Executable: c.QEMU, Args: []string{"-display", "help"}},
		{Executable: c.QEMU, Args: []string{"-device", "help"}}, {Executable: c.QEMU, Args: []string{"-device", "virtio-vga-gl,help"}},
	}
	for _, q := range queries {
		report.Evidence = append(report.Evidence, capture(ctx, r, q))
	}
	e := report.Evidence
	report.VersionMatches = matchesVersion(e[0], c.Version) && matchesVersion(e[1], c.Version)
	report.Declared["whpx"] = e[2].Error == "" && hasToken(e[2].Output, "whpx")
	report.Declared["sdl"] = e[3].Error == "" && hasToken(e[3].Output, "sdl")
	report.Declared["2d"] = e[4].Error == "" && hasToken(e[4].Output, "virtio-vga")
	report.Declared["virgl"] = e[4].Error == "" && hasToken(e[4].Output, "virtio-vga-gl") && e[5].Error == ""
	report.Declared["venus"] = report.Declared["virgl"] && hasToken(e[5].Output, "venus") && hasToken(e[5].Output, "blob") && hasToken(e[5].Output, "hostmem")
	if !report.VersionMatches {
		return report, fmt.Errorf("QEMU 或 qemu-img 版本未匹配固定版本 %s", c.Version)
	}
	for _, i := range []int{2, 3, 4} {
		if e[i].Error != "" {
			return report, fmt.Errorf("静态探测失败: %v", e[i].Command.Args)
		}
	}
	return report, nil
}

func requireMode(p ProbeReport, mode, display string) error {
	caps := []string{"whpx", mode}
	if display != "none" {
		caps = append(caps, "sdl")
	}
	for _, cap := range caps {
		if !p.Declared[cap] {
			return fmt.Errorf("运行时未声明所需能力 %s；不自动降级", cap)
		}
	}
	return nil
}
