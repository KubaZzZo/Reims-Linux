package poc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Config deliberately has no arbitrary extra arguments or PATH lookup.
type Config struct {
	Profile       string       `json:"profile"`
	QEMU          string       `json:"qemu"`
	QEMUImg       string       `json:"qemuImg"`
	DataDir       string       `json:"dataDir,omitempty"`
	Version       string       `json:"version"`
	QEMUSHA256    string       `json:"qemuSHA256"`
	QEMUImgSHA256 string       `json:"qemuImgSHA256"`
	GraphicsDLLs  GraphicsDLLs `json:"graphicsDLLs,omitempty"`
	CPU           string       `json:"cpu"`
	IRQChip       string       `json:"irqchip"`
	Firmware      Firmware     `json:"firmware"`
}

// GraphicsDLLs pins the complete graphics group beside the resolved QEMU EXE.
// Keys are fixed filenames, never caller-supplied load paths.
type GraphicsDLLs map[string]string

func (g *GraphicsDLLs) UnmarshalJSON(data []byte) error {
	if strings.TrimSpace(string(data)) == "null" {
		return fmt.Errorf("graphicsDLLs must be omitted or contain all three DLL SHA-256 digests")
	}
	type digests GraphicsDLLs
	return json.Unmarshal(data, (*digests)(g))
}

type Firmware struct {
	Layout     string `json:"layout"`
	Code       string `json:"code"`
	CodeSHA256 string `json:"codeSHA256"`
	Vars       string `json:"vars,omitempty"`
	VarsSHA256 string `json:"varsSHA256,omitempty"`
	// Original CODE remains the VM identity and rollback path. The override is
	// read-only and used only for explicit Venus launches on the pinned profile.
	GPUSharedBAR *GPUSharedBARFirmware `json:"gpuSharedBAR,omitempty"`
}

type GPUSharedBARFirmware struct {
	Code       string `json:"code"`
	CodeSHA256 string `json:"codeSHA256"`
}

var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
var cpuPattern = regexp.MustCompile(`^[a-zA-Z0-9_.+,-]+$`)

// LoadConfig parses only. The caller validates content once: Launch does so
// under the VM lock; probe and preview validate before reading runtime files.
func LoadConfig(path string) (Config, error) {
	var c Config
	f, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 1024*1024))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return c, err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return c, fmt.Errorf("配置必须只有一个 JSON 对象")
	}
	return c, nil
}

func (c *Config) Validate() error {
	if c.Profile != "qemu-virgl-whpx-v0.0.5" && c.Profile != "winq-emu-alpha10" {
		return fmt.Errorf("未知 profile: %q", c.Profile)
	}
	if !versionPattern.MatchString(c.Version) {
		return fmt.Errorf("version 必须是实际 QEMU 数字版本，例如 10.0.0，不能使用发布标签")
	}
	if !cpuPattern.MatchString(c.CPU) {
		return fmt.Errorf("必须明确设置 CPU 模型及可选特性")
	}
	if c.IRQChip != "off" && c.IRQChip != "on" {
		return fmt.Errorf("irqchip 必须显式为 off 或 on")
	}
	if c.Profile == "qemu-virgl-whpx-v0.0.5" && (c.IRQChip != "off" || strings.Split(c.CPU, ",")[0] == "host") {
		return fmt.Errorf("v0.0.5 必须 irqchip=off，且不支持 CPU host")
	}
	if c.Firmware.Layout != "combined" && c.Firmware.Layout != "split" {
		return fmt.Errorf("firmware.layout 必须为 combined 或 split")
	}
	if c.Firmware.Layout == "combined" && (c.Firmware.Vars != "" || c.Firmware.VarsSHA256 != "") {
		return fmt.Errorf("combined 不接受独立 vars")
	}
	if c.Firmware.GPUSharedBAR != nil && (c.Profile != "winq-emu-alpha10" || c.Version != "11.0.0" || c.Firmware.Layout != "split") {
		return fmt.Errorf("gpuSharedBAR requires pinned WINQ Alpha10/11.0.0 split firmware")
	}
	if c.GraphicsDLLs != nil && (c.Profile != "winq-emu-alpha10" || c.Version != "11.0.0") {
		return fmt.Errorf("graphicsDLLs requires pinned WINQ Alpha10/11.0.0")
	}
	if c.DataDir != "" {
		if !filepath.IsAbs(c.DataDir) {
			return fmt.Errorf("dataDir 必须是绝对目录")
		}
		p, err := filepath.EvalSymlinks(c.DataDir)
		if err != nil {
			return err
		}
		s, err := os.Stat(p)
		if err != nil || !s.IsDir() {
			return fmt.Errorf("dataDir 不是目录")
		}
		c.DataDir = p
	}
	items := []struct {
		path  *string
		hash  string
		flash bool
	}{
		{&c.QEMU, c.QEMUSHA256, false}, {&c.QEMUImg, c.QEMUImgSHA256, false}, {&c.Firmware.Code, c.Firmware.CodeSHA256, true},
	}
	if c.Firmware.Layout == "split" {
		items = append(items, struct {
			path  *string
			hash  string
			flash bool
		}{&c.Firmware.Vars, c.Firmware.VarsSHA256, true})
	}
	for _, item := range items {
		p, err := regularAbsolute(*item.path)
		if err != nil {
			return err
		}
		*item.path = p
		if err := verifyHash(p, item.hash); err != nil {
			return err
		}
		if item.flash {
			s, err := os.Stat(p)
			if err != nil {
				return err
			}
			if s.Size() == 0 || s.Size()%4096 != 0 || s.Size() > 16*1024*1024 {
				return fmt.Errorf("固件大小须为 4KiB 倍数且不超过 16MiB: %s", p)
			}
		}
	}
	if patch := c.Firmware.GPUSharedBAR; patch != nil {
		p, err := regularAbsolute(patch.Code)
		if err != nil {
			return err
		}
		if err := verifyHash(p, patch.CodeSHA256); err != nil {
			return err
		}
		original, err := os.Stat(c.Firmware.Code)
		if err != nil {
			return err
		}
		patched, err := os.Stat(p)
		if err != nil {
			return err
		}
		if patched.Size() != original.Size() || os.SameFile(original, patched) {
			return fmt.Errorf("gpuSharedBAR CODE must be separate and match original CODE size")
		}
		patch.Code = p
	}
	return c.validateGraphicsDLLs()
}

func (c *Config) validateGraphicsDLLs() error {
	if c.GraphicsDLLs == nil {
		return nil // Existing configurations retain their original behavior.
	}
	names := [...]string{"libvirglrenderer-1.dll", "libepoxy-0.dll", "SDL2.dll"}
	if len(c.GraphicsDLLs) != len(names) {
		return fmt.Errorf("graphicsDLLs must contain exactly libvirglrenderer-1.dll, libepoxy-0.dll and SDL2.dll")
	}
	for _, name := range names {
		digest, ok := c.GraphicsDLLs[name]
		if !ok {
			return fmt.Errorf("graphicsDLLs missing SHA-256 for %s", name)
		}
		path := filepath.Join(filepath.Dir(c.QEMU), name)
		info, err := os.Lstat(path)
		if err != nil {
			return fmt.Errorf("graphicsDLLs %s: %w", name, err)
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("graphicsDLLs requires a nonempty regular file without redirection: %s", path)
		}
		resolved, err := regularAbsolute(path)
		if err != nil {
			return fmt.Errorf("graphicsDLLs %s: %w", name, err)
		}
		if resolved != path {
			return fmt.Errorf("graphicsDLLs does not accept redirection: %s", path)
		}
		if err := verifyHash(path, digest); err != nil {
			return fmt.Errorf("graphicsDLLs: %w", err)
		}
	}
	return nil
}

func regularAbsolute(path string) (string, error) {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return "", fmt.Errorf("必须提供绝对文件路径: %q", path)
	}
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	s, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !s.Mode().IsRegular() || s.Size() == 0 {
		return "", fmt.Errorf("不是非空普通文件: %s", p)
	}
	return p, nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func verifyHash(path, want string) error {
	b, err := hex.DecodeString(want)
	if err != nil || len(b) != sha256.Size {
		return fmt.Errorf("必须为 %s 固定 64 位 SHA-256", path)
	}
	got, err := hashFile(path)
	if err != nil {
		return err
	}
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("SHA-256 不匹配: %s (实际 %s)", path, got)
	}
	return nil
}
