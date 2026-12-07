package scripts

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func validateSocketPath(path string) error {
	// sockaddr_un.sun_path is 108 bytes on Windows, including the final NUL.
	if strings.IndexByte(path, 0) >= 0 || len([]byte(path)) > 107 {
		return fmt.Errorf("AF_UNIX path must fit 107 UTF-8 bytes plus NUL, got %d bytes: %q", len([]byte(path)), path)
	}
	return nil
}

func socketFixture(t *testing.T, prefix string) (dir, socket string) {
	t.Helper()
	root, err := filepath.Abs("../.debug/tmp")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err = os.MkdirTemp(root, prefix)
	if err != nil {
		t.Fatal(err)
	}
	// testing.T.TempDir includes the full subtest name and exceeds AF_UNIX's
	// limit here, so use a short name with the same bounded Windows cleanup.
	t.Cleanup(func() {
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Errorf("refusing fixture cleanup outside %s: %s", root, dir)
			return
		}
		real, err := filepath.EvalSymlinks(dir)
		if os.IsNotExist(err) {
			return
		}
		if err != nil || !strings.EqualFold(real, dir) {
			t.Errorf("refusing redirected fixture cleanup %s: %v", dir, err)
			return
		}
		for attempt := 0; attempt < 100; attempt++ {
			if err = os.RemoveAll(dir); err == nil {
				return
			}
			if runtime.GOOS != "windows" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Errorf("fixture cleanup failed after bounded retries: %v", err)
	})
	socket = filepath.Join(dir, "q")
	if err := validateSocketPath(socket); err != nil {
		t.Fatalf("workspace path too long for synthetic AF_UNIX fixture; use a shorter checkout: %v", err)
	}
	return dir, socket
}

func TestSocketPathByteLimit(t *testing.T) {
	for _, path := range []string{strings.Repeat("a", 107), strings.Repeat("界", 35) + "ab"} {
		if err := validateSocketPath(path); err != nil {
			t.Errorf("107-byte path rejected: %v", err)
		}
	}
	for _, path := range []string{strings.Repeat("a", 108), strings.Repeat("界", 36), "a\x00b"} {
		if err := validateSocketPath(path); err == nil {
			t.Errorf("invalid AF_UNIX path accepted: %q", path)
		}
	}
}

func powershell(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("PowerShell 7.2+ unavailable: skipping Windows acceptance-tool integration")
	}
	return path
}

func TestSyntheticQMP(t *testing.T) {
	ps := powershell(t)
	for _, scenario := range []string{"healthy", "wrong-id", "qmp-error", "stalled", "closed", "bad-greeting"} {
		t.Run(scenario, func(t *testing.T) {
			_, path := socketFixture(t, "q")
			listener, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			if err := listener.(*net.UnixListener).SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					done <- err
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
				enc, dec := json.NewEncoder(conn), json.NewDecoder(bufio.NewReader(conn))
				if scenario == "stalled" {
					// Wait for the client to close on its one-second snapshot deadline.
					var x any
					_ = dec.Decode(&x)
					done <- nil
					return
				}
				if scenario == "closed" {
					done <- nil
					return
				}
				greeting := map[string]any{"QMP": map[string]any{"version": "synthetic"}}
				if scenario == "bad-greeting" {
					greeting = map[string]any{"other": true}
				}
				if err := enc.Encode(greeting); err != nil {
					done <- err
					return
				}
				if scenario == "bad-greeting" {
					done <- nil
					return
				}
				for i, command := range []string{"qmp_capabilities", "query-status", "query-blockstats", "query-block"} {
					var req struct {
						Execute string `json:"execute"`
						ID      int    `json:"id"`
					}
					if err := dec.Decode(&req); err != nil {
						done <- err
						return
					}
					if req.Execute != command || req.ID != i+1 {
						done <- fmt.Errorf("unexpected command: %+v", req)
						return
					}
					response := map[string]any{"id": req.ID, "return": map[string]any{}}
					if scenario == "wrong-id" {
						response["id"] = 999
					} else if scenario == "qmp-error" {
						response = map[string]any{"id": req.ID, "error": map[string]any{"class": "GenericError", "desc": "synthetic refusal"}}
					} else if command == "query-status" {
						_ = enc.Encode(map[string]any{"event": "RESUME"})
						response["return"] = map[string]any{"status": "running", "running": true}
					} else if command == "query-blockstats" || command == "query-block" {
						response["return"] = []any{}
					}
					if err := enc.Encode(response); err != nil {
						done <- err
						return
					}
					if scenario != "healthy" {
						done <- nil
						return
					}
				}
				done <- nil
			}()
			command := `Import-Module ./stage0-soak.psm1 -Force; try { $r = Get-Stage0QmpSnapshot -SocketPath $env:REIMS_TEST_SOCKET -TimeoutSeconds 1; if ($r['query-status']['status'] -ne 'running' -or $r.events.Count -ne 1) { throw 'bad snapshot' }; @{state='healthy'} | ConvertTo-Json -Compress } catch { $cause = $_.Exception; while ($cause.InnerException) { $cause = $cause.InnerException }; @{state='error'; reason=$_.Exception.Message; exception_type=$cause.GetType().FullName} | ConvertTo-Json -Compress; exit 3 }`
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", command)
			cmd.Env = append(os.Environ(), "REIMS_TEST_SOCKET="+path)
			out, err := cmd.CombinedOutput()
			if scenario == "healthy" && err != nil || scenario != "healthy" && err == nil {
				t.Fatalf("scenario=%s err=%v output=%s", scenario, err, out)
			}
			var diagnostic struct {
				State         string `json:"state"`
				Reason        string `json:"reason"`
				ExceptionType string `json:"exception_type"`
			}
			if err := json.Unmarshal(out, &diagnostic); err != nil {
				t.Fatalf("missing structured QMP diagnostic: %v; output=%s", err, out)
			}
			if scenario == "healthy" {
				if diagnostic.State != "healthy" {
					t.Fatalf("unexpected healthy diagnostic: %+v", diagnostic)
				}
			} else {
				if exitErr, ok := err.(*exec.ExitError); !ok || exitErr.ExitCode() != 3 || diagnostic.State != "error" {
					t.Fatalf("QMP failure was not the expected caught error: %v; output=%s", err, out)
				}
				if scenario == "stalled" {
					if diagnostic.ExceptionType != "System.TimeoutException" && diagnostic.Reason != "QMP snapshot deadline exceeded" {
						t.Fatalf("expected a snapshot timeout, got %+v", diagnostic)
					}
				} else {
					want := map[string]string{"wrong-id": "QMP reply ID mismatch", "qmp-error": "synthetic refusal",
						"closed": "QMP closed the connection", "bad-greeting": "Missing QMP greeting"}[scenario]
					if !strings.Contains(diagnostic.Reason, want) {
						t.Fatalf("expected reason %q, got %+v", want, diagnostic)
					}
				}
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSamplingAndDiskEvidence(t *testing.T) {
	cmd := exec.Command(powershell(t), "-NoProfile", "-NonInteractive", "-File", "tests/stage0-soak.tests.ps1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("synthetic sampler: %v\n%s", err, out)
	}
}

func TestWindowsEntryWithSyntheticIdentityAndHost(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows entry point requires Windows")
	}
	ps := powershell(t)
	for _, scenario := range []string{"healthy", "disk-errors", "identity-changed", "missing-host"} {
		t.Run(scenario, func(t *testing.T) {
			output, path := socketFixture(t, "e")
			listener, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				for {
					conn, err := listener.Accept()
					if err != nil {
						done <- nil
						return
					}
					_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
					enc, dec := json.NewEncoder(conn), json.NewDecoder(conn)
					_ = enc.Encode(map[string]any{"QMP": map[string]any{"version": "synthetic"}})
					for _, command := range []string{"qmp_capabilities", "query-status", "query-blockstats", "query-block"} {
						var req struct {
							Execute string `json:"execute"`
							ID      int    `json:"id"`
						}
						if err := dec.Decode(&req); err != nil || req.Execute != command {
							_ = conn.Close()
							done <- fmt.Errorf("synthetic entry unexpected request %+v: %v", req, err)
							return
						}
						var result any = map[string]any{}
						switch command {
						case "query-status":
							result = map[string]any{"running": true, "status": "running"}
						case "query-blockstats":
							stats := map[string]int{"failed_rd_operations": 0, "failed_wr_operations": 0, "failed_flush_operations": 0,
								"invalid_rd_operations": 0, "invalid_wr_operations": 0, "invalid_flush_operations": 0}
							if scenario == "disk-errors" {
								stats["failed_wr_operations"] = 1
							}
							result = []any{map[string]any{"device": "synthetic", "stats": stats}}
						case "query-block":
							result = []any{map[string]any{"device": "synthetic", "io-status": "ok"}}
						}
						if err := enc.Encode(map[string]any{"id": req.ID, "return": result}); err != nil {
							_ = conn.Close()
							done <- err
							return
						}
					}
					_ = conn.Close()
				}
			}()
			command := `
$ErrorActionPreference = 'Stop'
$global:IdentityCalls = 0
function Get-Process {
    param($Id)
    $global:IdentityCalls++
    $started = [DateTime]::Parse('2026-12-07T13:00:00.1234567Z').ToUniversalTime()
    if ($env:REIMS_TEST_SCENARIO -eq 'identity-changed' -and $global:IdentityCalls -ge 3) { $started = $started.AddSeconds(1) }
    $fixture = [pscustomobject]@{ ProcessName='qemu-system-x86_64'; StartTime=$started; Path='synthetic.exe';
        TotalProcessorTime=[TimeSpan]::FromSeconds($global:IdentityCalls); WorkingSet64=1234; PrivateMemorySize64=5678 }
    $fixture | Add-Member -MemberType ScriptMethod -Name Dispose -Value {}
    return $fixture
}
function Get-CimInstance {
    param($ClassName)
    if ($env:REIMS_TEST_SCENARIO -eq 'missing-host') { throw 'synthetic host metrics unavailable' }
    if ($ClassName -eq 'Win32_OperatingSystem') { return @{FreePhysicalMemory=100; TotalVisibleMemorySize=1000} }
    return @{PercentProcessorTime=12}
}
& ./stage0-soak.ps1 -QemuPid 12345 -ExpectedStartTimeUtc '2026-12-07T13:00:00.1234567Z' -QmpSocket $env:REIMS_TEST_SOCKET -DurationMinutes 0.001 -IntervalSeconds 0.1 -OutputRoot $env:REIMS_TEST_OUTPUT
exit $LASTEXITCODE
`
			cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", command)
			cmd.Env = append(os.Environ(), "REIMS_TEST_SOCKET="+path, "REIMS_TEST_OUTPUT="+output, "REIMS_TEST_SCENARIO="+scenario)
			out, runErr := cmd.CombinedOutput()
			_ = listener.Close()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if scenario == "healthy" && runErr != nil || scenario != "healthy" && runErr == nil {
				t.Fatalf("scenario=%s err=%v output=%s", scenario, runErr, out)
			}
			files, _ := filepath.Glob(filepath.Join(output, "*.jsonl"))
			if len(files) != 1 {
				t.Fatalf("expected one JSONL file, got %v: %s", files, out)
			}
			data, err := os.ReadFile(files[0])
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) < 3 {
				t.Fatalf("missing start/sample/summary: %s", data)
			}
			for _, line := range lines {
				if !json.Valid([]byte(line)) {
					t.Fatalf("invalid JSONL: %s", line)
				}
			}
			var summary struct {
				Kind      string `json:"kind"`
				Clean     bool   `json:"clean"`
				Completed bool   `json:"completed"`
				Fatal     string `json:"fatal"`
			}
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &summary); err != nil {
				t.Fatal(err)
			}
			if summary.Kind != "summary" || summary.Clean != (scenario == "healthy") || summary.Completed != (scenario != "identity-changed") {
				t.Fatalf("wrong summary: %+v; output=%s", summary, out)
			}
			if scenario != "healthy" {
				if exitErr, ok := runErr.(*exec.ExitError); !ok || exitErr.ExitCode() != 2 {
					t.Fatalf("sampler did not return its documented anomaly exit code: %v; output=%s", runErr, out)
				}
				want := map[string]string{"disk-errors": "disk_error:synthetic//failed_wr_operations=1",
					"identity-changed": "QEMU PID/creation-time identity mismatch", "missing-host": "synthetic host metrics unavailable"}[scenario]
				if !strings.Contains(string(data), want) {
					t.Fatalf("missing expected anomaly %q in JSONL: %s", want, data)
				}
			}
		})
	}
}

func TestGuestProbeSynthetic(t *testing.T) {
	python, err := exec.LookPath("python3")
	if runtime.GOOS == "windows" || err != nil {
		python, err = exec.LookPath("python")
	}
	if err != nil {
		t.Skip("Python 3 unavailable: skipping synthetic guest probe")
	}
	cmd := exec.Command(python, "tests/stage0_guest_test.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("guest probe: %v\n%s", err, out)
	}
}

func TestReadOnlySamplerSurface(t *testing.T) {
	content, err := os.ReadFile("stage0-soak.psm1")
	if err != nil {
		t.Fatal(err)
	}
	// The synthetic server asserts the entire wire command sequence; also guard
	// against accidentally importing the old interactive debug probe.
	for _, forbidden := range []string{"input-send-event", "human-monitor-command", "system_powerdown", "system_reset", "'quit'", ".Kill("} {
		if strings.Contains(string(content), forbidden) {
			t.Errorf("unexpected mutating surface %q", forbidden)
		}
	}
}
