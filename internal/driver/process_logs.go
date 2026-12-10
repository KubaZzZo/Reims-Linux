package driver

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Nwflower/reims-go/pkg/pluginsdk"
)

// Old hosts omit log_dir. No retries, wrapper processes or ownership changes.
type loggingHost struct {
	*pluginsdk.Server
	mu   sync.Mutex
	dirs map[int]string
}

func (h *loggingHost) SpawnVMProcessWithRef(ctx context.Context, ref pluginsdk.VMRef, exe string, args []string, workDir string, env []string) (int, error) {
	var result struct {
		PID    int    `json:"pid"`
		LogDir string `json:"log_dir"`
	}
	err := h.CallHost(ctx, "host/vm.spawn", map[string]any{"ref": ref, "vm_name": ref.Name, "exe_path": exe,
		"args": args, "work_dir": workDir, "env": env}, &result)
	if err == nil && result.PID > 0 {
		h.mu.Lock()
		if h.dirs == nil {
			h.dirs = make(map[int]string)
		}
		h.dirs[result.PID] = result.LogDir
		h.mu.Unlock()
	}
	return result.PID, err
}

func (h *loggingHost) VMProcessOutputDir(pid int) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	dir := h.dirs[pid]
	delete(h.dirs, pid)
	return dir
}

type ProcessLogs struct {
	Dir string `json:"dir"`
	PID int    `json:"pid"`
}

// A log class describes evidence; it is deliberately separate from
// graphicsFailure, which gates the existing stopped-process recovery policy.
func processFailure(text string) string {
	if graphics := graphicsFailure(text); graphics != "unknown" {
		return graphics
	}
	s := strings.ToLower(text)
	for _, item := range []struct {
		class    string
		patterns []string
	}{
		{"virtualization-failure", []string{"whpx: unexpected vp exit code", "whpx: failed", "whpx failed"}},
		{"gpu-initialization", []string{"could not initialize sdl", "sdl initialization failed"}},
		{"vulkan-timeout", []string{"vk_timeout"}},
		{"presentation-timeout", []string{"presentation timed out"}},
		{"renderer-crash", []string{"virgl renderer crashed", "render server died", "render server disconnected"}},
		{"guest-boot-failure", []string{"kernel panic - not syncing", "no bootable device"}},
	} {
		for _, pattern := range item.patterns {
			if strings.Contains(s, pattern) {
				return item.class
			}
		}
	}
	return "unknown"
}

func logTail(path string, limit int64) (string, error) {
	if err := plainFile(path); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if st.Size() > limit {
		if _, err := f.Seek(st.Size()-limit, io.SeekStart); err != nil {
			return "", err
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, limit))
	return string(b), err
}

func (d *Driver) processLogEvidence(r Record) map[string]any {
	evidence := map[string]any{"available": false, "reason": "host did not return a process log directory; fixed broker discards stdout/stderr"}
	if r.Graphics == nil || r.Graphics.ProcessLogs == nil {
		return evidence
	}
	logs := r.Graphics.ProcessLogs
	// The patched host places raw logs under DataRoot/plugins/logs. Refuse
	// persisted paths outside this tree, links/reparse directories and files.
	root := filepath.Clean(filepath.Join(d.root, "..", "..", "..", "logs"))
	dir := filepath.Clean(logs.Dir)
	rel, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsAbs(dir) || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		evidence["reason"] = "process log path is outside the host log directory"
		return evidence
	}
	for path := dir; path != root; path = filepath.Dir(path) {
		if err := plainDir(path); err != nil {
			evidence["reason"] = err.Error()
			return evidence
		}
	}
	if err := plainDir(root); err != nil {
		evidence["reason"] = err.Error()
		return evidence
	}
	launchText, err := logTail(filepath.Join(dir, "launch.json"), 64<<10)
	var launch struct {
		PluginID string `json:"plugin_id"`
		DriverID string `json:"driver_id"`
		VM       string `json:"vm"`
		PID      int    `json:"pid"`
	}
	if err != nil || json.Unmarshal([]byte(launchText), &launch) != nil || launch.PluginID != PluginID || launch.DriverID != ID || launch.VM != r.Name || launch.PID != logs.PID || logs.PID <= 0 {
		evidence["reason"] = "launch metadata does not match this VM, plugin, driver and PID"
		return evidence
	}
	evidence = map[string]any{"available": true, "dir": dir, "pid": logs.PID,
		"scope": "this recorded launch; raw process output is untrusted and never authorizes recovery"}
	for _, name := range []string{"stdout.log", "stderr.log", "launch.json", "exit.json"} {
		text, err := logTail(filepath.Join(dir, name), 64<<10)
		item := map[string]any{"path": filepath.Join(dir, name)}
		if err != nil {
			item["error"] = err.Error()
		} else {
			item["tail"] = text
			item["signal_class"] = processFailure(text)
			if strings.HasSuffix(name, ".json") {
				var value any
				if json.Unmarshal([]byte(text), &value) == nil {
					item["value"] = value
				}
			}
		}
		evidence[name] = item
	}
	return evidence
}
