package poc

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type Options struct {
	Root      string
	Name      string
	ISO       string
	ISOSHA256 string
	Mode      string
	Display   string // empty means SDL; none is used by the headless L3 driver.
	Width     int
	Height    int
	Scaling   string // SDL_RENDER_SCALE_QUALITY; empty preserves inherited behavior.
	// SelectGraphics lets the L3 driver combine host inventory and declarations
	// before planning. It runs under the VM lock, before any disk preparation.
	SelectGraphics func(ProbeReport) (string, error)
	MemoryMiB      int
	CPUs           int
	DiskGiB        int
	// AllowBlankDisk permits creating a new uninstalled disk without an ISO.
	AllowBlankDisk bool
	// RequireExistingDisk prevents an already prepared VM from being recreated
	// if its disk disappears, including while probes run under the VM lock.
	RequireExistingDisk bool
}

type Plan struct {
	VMDir          string   `json:"vmDir"`
	Mode           string   `json:"mode"`
	Boot           string   `json:"boot"`
	CreateDisk     Command  `json:"createDiskIfAbsent"`
	QEMU           Command  `json:"qemu"`
	QEMUEnv        []string `json:"qemuEnv,omitempty"`
	FirmwareLayout string   `json:"firmwareLayout"`
	Notice         string   `json:"notice"`
}

var vmName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,47}$`)
var reservedName = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])$`)

// vmDirectory performs only cheap identity/path checks before lock acquisition.
func vmDirectory(o Options) (string, error) {
	if !vmName.MatchString(o.Name) || reservedName.MatchString(o.Name) {
		return "", fmt.Errorf("VM 名称须为 1–48 位字母、数字、下划线或连字符，且不能为 Windows 设备名")
	}
	if !filepath.IsAbs(o.Root) {
		return "", fmt.Errorf("data-root 必须是已存在目录的绝对路径")
	}
	root, err := filepath.EvalSymlinks(o.Root)
	if err != nil {
		return "", err
	}
	s, err := os.Stat(root)
	if err != nil || !s.IsDir() {
		return "", fmt.Errorf("data-root 不是目录")
	}
	dir := filepath.Join(root, o.Name)
	if s, err := os.Lstat(dir); err == nil {
		if !s.IsDir() || s.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("VM 目录不可为链接或非目录")
		}
		real, err := filepath.EvalSymlinks(dir)
		if err != nil || !strings.EqualFold(filepath.Clean(real), filepath.Clean(dir)) {
			return "", fmt.Errorf("VM 目录不可重定向")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return dir, nil
}

func BuildPlan(c Config, o Options) (Plan, error) {
	var p Plan
	dir, err := vmDirectory(o)
	if err != nil {
		return p, err
	}
	p.VMDir = dir
	o.Mode, err = ResolveGraphics(c, o.Mode, o.Display)
	if err != nil {
		return p, err
	}
	if o.Mode == "venus" && c.Profile != "winq-emu-alpha10" {
		return p, fmt.Errorf("此 profile 没有已定义的 Venus 参数，请明确选用 winq-emu-alpha10；不降级")
	}
	if (o.Width != 0 || o.Height != 0) && (o.Width < 640 || o.Width > 3840 || o.Height < 480 || o.Height > 2160) {
		return p, fmt.Errorf("display_width/display_height must both be set: 640–3840 by 480–2160")
	}
	if o.Scaling != "" && o.Scaling != "linear" && o.Scaling != "nearest" {
		return p, fmt.Errorf("sdl_scaling must be empty, linear or nearest")
	}
	if (o.Width != 0 || o.Scaling != "") && (c.Profile != "winq-emu-alpha10" || c.Version != "11.0.0") {
		return p, fmt.Errorf("resolution/scaling settings require the pinned WINQ Alpha10/QEMU 11.0.0 profile")
	}
	if o.MemoryMiB < 1024 || o.MemoryMiB > 1048576 || o.CPUs < 1 || o.CPUs > 256 || o.DiskGiB < 8 || o.DiskGiB > 1048576 {
		return p, fmt.Errorf("资源范围错误：memory 1024–1048576 MiB，cpus 1–256，disk 8–1048576 GiB")
	}
	// A runtime, firmware template or ISO must never be managed VM output.
	inputs := []string{c.QEMU, c.QEMUImg, c.DataDir, c.Firmware.Code, c.Firmware.Vars}
	if c.Firmware.GPUSharedBAR != nil {
		inputs = append(inputs, c.Firmware.GPUSharedBAR.Code)
	}
	if o.ISO != "" {
		iso, err := regularAbsolute(o.ISO)
		if err != nil {
			return p, err
		}
		if err := validateISO(iso, o.ISOSHA256); err != nil {
			return p, err
		}
		o.ISO = iso
		inputs = append(inputs, iso)
	} else if o.ISOSHA256 != "" {
		return p, fmt.Errorf("iso-sha256 需要 iso")
	}
	for _, input := range inputs {
		if input == "" {
			continue
		}
		rel, err := filepath.Rel(p.VMDir, input)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return p, fmt.Errorf("运行时和安装介质不能位于 VM 数据目录内: %s", input)
		}
	}
	p.Mode, p.FirmwareLayout = o.Mode, c.Firmware.Layout
	p.Boot = "system-disk"
	if o.ISO != "" {
		p.Boot = "installation-iso"
	}
	p.Notice = "预览不写盘、不运行外部程序；真实启动前重新验证并探测。静态声明不代表真机可用。"
	disk := filepath.Join(p.VMDir, "disk.qcow2")
	p.CreateDisk = Command{c.QEMUImg, []string{"create", "-f", "qcow2", filepath.Join(p.VMDir, ".disk.pending"), fmt.Sprintf("%dG", o.DiskGiB)}}
	args := []string{"-accel", "whpx,kernel-irqchip=" + c.IRQChip, "-cpu", c.CPU, "-m", fmt.Sprint(o.MemoryMiB), "-smp", fmt.Sprint(o.CPUs), "-vga", "none"}
	if c.DataDir != "" {
		args = append(args, "-L", c.DataDir)
	}
	machine := "q35,pflash0=fw0"
	codePath := c.Firmware.Code
	if c.Firmware.Layout == "combined" {
		codePath = filepath.Join(p.VMDir, "firmware.fd")
	}
	args = append(args, blockArgs("fw0", "raw", codePath, c.Firmware.Layout == "split")...)
	if c.Firmware.Layout == "split" {
		machine += ",pflash1=fw1"
		args = append(args, blockArgs("fw1", "raw", filepath.Join(p.VMDir, "vars.fd"), false)...)
	}
	args = append(args, "-machine", machine)
	args = append(args, blockArgs("osdisk", "qcow2", disk, false)...)
	args = append(args, "-device", "virtio-blk-pci,drive=osdisk")
	if o.ISO != "" {
		args = append(args, blockArgs("install", "raw", o.ISO, true)...)
		args = append(args, "-device", "ide-cd,drive=install", "-boot", "order=d,menu=on")
	} else {
		args = append(args, "-boot", "order=c,menu=on")
	}
	device, display := graphicsArguments(o)
	// Route guest keyboard input through USB HID alongside the absolute pointer,
	// retaining q35's default PS/2 controller for firmware compatibility.
	args = append(args, "-device", device, "-display", display, "-device", "qemu-xhci,id=xhci", "-device", "usb-tablet,bus=xhci.0", "-device", "usb-kbd,bus=xhci.0", "-netdev", "user,id=net0", "-device", "virtio-net-pci,netdev=net0", "-monitor", "none", "-serial", "none")
	p.QEMU = Command{Executable: c.QEMU, Args: args}
	if err := applyGraphicsPlan(c, o, &p); err != nil {
		return Plan{}, err
	}
	if o.Display != "none" && o.Scaling != "" {
		p.QEMUEnv = []string{"SDL_RENDER_SCALE_QUALITY=" + o.Scaling}
	}
	if err := validateExisting(p, c, o); err != nil {
		return Plan{}, err
	}
	return p, nil
}

const gpuCacheFWCfg = "name=opt/reims/virtio-gpu-shmem-cache,string=1"

// Update only mode-dependent arguments after the host's final policy decision.
// The locked plan's ISO/disk/identity validation is retained without hashing
// installation media a second time or reinitializing writable firmware.
func applyGraphicsPlan(c Config, o Options, p *Plan) error {
	device, display := graphicsArguments(o)
	code := c.Firmware.Code
	usePatch := c.Firmware.GPUSharedBAR != nil && o.Mode == "venus"
	if usePatch {
		if c.Profile != "winq-emu-alpha10" || c.Version != "11.0.0" || c.Firmware.Layout != "split" {
			return fmt.Errorf("gpuSharedBAR requires pinned WINQ Alpha10/11.0.0 split firmware")
		}
		code = c.Firmware.GPUSharedBAR.Code
	}
	if c.Firmware.Layout == "combined" {
		code = filepath.Join(p.VMDir, "firmware.fd")
	}
	args := make([]string, 0, len(p.QEMU.Args)+2)
	for i := 0; i < len(p.QEMU.Args); i++ {
		arg := p.QEMU.Args[i]
		if i+1 < len(p.QEMU.Args) {
			value := p.QEMU.Args[i+1]
			switch {
			case arg == "-fw_cfg" && value == gpuCacheFWCfg:
				i++
				continue
			case arg == "-device" && strings.HasPrefix(value, "virtio-vga"):
				args = append(args, arg, device)
				i++
				continue
			case arg == "-display":
				args = append(args, arg, display)
				i++
				continue
			case arg == "-blockdev":
				var block struct {
					Node string `json:"node-name"`
				}
				if err := json.Unmarshal([]byte(value), &block); err != nil {
					return err
				}
				if block.Node == "fw0" {
					args = append(args, blockArgs("fw0", "raw", code, c.Firmware.Layout == "split")...)
					i++
					continue
				}
			}
		}
		args = append(args, arg)
	}
	if usePatch {
		args = append(args, "-fw_cfg", gpuCacheFWCfg)
	}
	p.QEMU.Args, p.Mode = args, o.Mode
	return nil
}

func graphicsArguments(o Options) (device, display string) {
	device, display = "virtio-vga", "sdl,gl=off"
	if o.Mode == "virgl" {
		device, display = "virtio-vga-gl", "sdl,gl=on"
	}
	if o.Mode == "venus" {
		device, display = "virtio-vga-gl,blob=on,hostmem=4G,venus=on", "sdl,gl=on"
	}
	if o.Width != 0 {
		device += fmt.Sprintf(",xres=%d,yres=%d", o.Width, o.Height)
	}
	if o.Display == "none" {
		display = "none"
	}
	return
}

// JSON blockdev bypasses both QEMU's comma option parser and filename protocol
// auto-detection. Windows drive letters, spaces and commas remain literal data.
func blockArgs(node, format, path string, readOnly bool) []string {
	file := map[string]any{"driver": "file", "filename": path}
	block := map[string]any{"driver": format, "node-name": node, "file": file, "read-only": readOnly}
	if format == "qcow2" {
		block["backing"] = nil
	}
	b, _ := json.Marshal(block)
	return []string{"-blockdev", string(b)}
}

func validateISO(path, hash string) error {
	if !strings.EqualFold(filepath.Ext(path), ".iso") {
		return fmt.Errorf("安装介质须为 .iso 文件")
	}
	if err := verifyHash(path, hash); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	b := make([]byte, 5)
	if _, err := f.ReadAt(b, 32769); err != nil || string(b) != "CD001" {
		return fmt.Errorf("缺少 ISO9660 CD001 标识: %s", path)
	}
	return nil
}

func managedFile(path string) (os.FileInfo, error) {
	s, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !s.Mode().IsRegular() {
		return nil, fmt.Errorf("VM 文件不可为链接或非普通文件: %s", path)
	}
	return s, nil
}

func writableManagedFile(path string) (os.FileInfo, error) {
	s, err := managedFile(path)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(s, opened) {
		return nil, fmt.Errorf("校验过程中 VM 文件身份发生改变: %s", path)
	}
	if err := requireSingleLink(f); err != nil {
		return nil, fmt.Errorf("拒绝可写 VM 文件 %s: %w", path, err)
	}
	return opened, nil
}

// CheckWritableFile rejects redirected and hard-linked output files before an
// external driver lets QEMU append or truncate them.
func CheckWritableFile(path string) error {
	_, err := writableManagedFile(path)
	return err
}

func validateDisk(path string) error {
	if _, err := writableManagedFile(path); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := make([]byte, 104)
	if _, err := io.ReadFull(f, h); err != nil {
		return fmt.Errorf("QCOW2 文件不完整: %w", err)
	}
	version := binary.BigEndian.Uint32(h[4:8])
	if string(h[:4]) != "QFI\xfb" || (version != 2 && version != 3) || binary.BigEndian.Uint64(h[8:16]) != 0 || binary.BigEndian.Uint32(h[16:20]) != 0 || binary.BigEndian.Uint64(h[24:32]) == 0 || binary.BigEndian.Uint32(h[32:36]) != 0 {
		return fmt.Errorf("拒绝非 QCOW2、带 backing file 或加密的磁盘: %s", path)
	}
	// Bit 0 (dirty) can be left by an unclean shutdown. Other incompatible
	// features include corruption and external data files; this PoC creates
	// neither and must not let a reused disk redirect writes outside its VM.
	if version == 3 && binary.BigEndian.Uint64(h[72:80])&^uint64(1) != 0 {
		return fmt.Errorf("拒绝带外部数据文件、损坏标志或未知特性的 QCOW2: %s", path)
	}
	return nil
}

type identity struct {
	Schema     int    `json:"schema"`
	Layout     string `json:"layout"`
	CodeSHA256 string `json:"codeSHA256"`
	VarsSHA256 string `json:"varsSHA256,omitempty"`
}

func vmIdentity(c Config) identity {
	return identity{1, c.Firmware.Layout, strings.ToLower(c.Firmware.CodeSHA256), strings.ToLower(c.Firmware.VarsSHA256)}
}

func validateExisting(p Plan, c Config, o Options) error {
	if o.RequireExistingDisk {
		if err := CheckWritableFile(filepath.Join(p.VMDir, "disk.qcow2")); err != nil {
			return fmt.Errorf("prepared VM disk is missing or unsafe; refusing recreation: %w", err)
		}
	}
	manifest := filepath.Join(p.VMDir, "vm.json")
	_, err := managedFile(manifest)
	if errors.Is(err, os.ErrNotExist) {
		for _, name := range []string{"disk.qcow2", "firmware.fd", "vars.fd"} {
			if _, err := os.Lstat(filepath.Join(p.VMDir, name)); !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("已有 VM 数据但缺少 vm.json，拒绝接管或覆盖: %s", name)
			}
		}
	} else if err != nil {
		return err
	} else {
		b, err := os.ReadFile(manifest)
		if err != nil {
			return err
		}
		var id identity
		if err := json.Unmarshal(b, &id); err != nil {
			return err
		}
		if id != vmIdentity(c) {
			return fmt.Errorf("固件布局或模板身份与已有 VM 不同，拒绝变更")
		}
	}
	disk := filepath.Join(p.VMDir, "disk.qcow2")
	if _, err := os.Lstat(disk); err == nil {
		if err := validateDisk(disk); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else if o.ISO == "" && !o.AllowBlankDisk {
		return fmt.Errorf("无 ISO 冷启动需要已存在的系统盘")
	}
	name := "firmware.fd"
	if c.Firmware.Layout == "split" {
		name = "vars.fd"
	}
	if s, err := writableManagedFile(filepath.Join(p.VMDir, name)); err == nil {
		template := c.Firmware.Code
		if c.Firmware.Layout == "split" {
			template = c.Firmware.Vars
		}
		t, err := os.Stat(template)
		if err != nil {
			return err
		}
		if s.Size() != t.Size() {
			return fmt.Errorf("已有可写固件大小与模板不符，拒绝覆盖")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else if _, diskErr := os.Lstat(disk); diskErr == nil {
		return fmt.Errorf("系统盘存在但可写固件丢失，拒绝重新初始化 UEFI 变量")
	}
	return nil
}

// publish creates a new name atomically without replacement, even on Windows.
// A filesystem without hard links fails closed; no overwrite-based rename fallback.
func publish(pending, target string) error {
	if err := os.Link(pending, target); err != nil {
		return fmt.Errorf("发布 %s 失败（要求支持硬链接且目标不存在）: %w", target, err)
	}
	if err := os.Remove(pending); err != nil {
		return err
	}
	// The transient second link must be gone before the published file is used.
	_, err := writableManagedFile(target)
	return err
}

func newFile(path string, write func(*os.File) error) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err = write(f); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

func copyFirmware(source, target string) error {
	if _, err := writableManagedFile(target); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	pending := target + ".pending"
	if err := newFile(pending, func(f *os.File) error {
		s, err := os.Open(source)
		if err != nil {
			return err
		}
		defer s.Close()
		_, err = io.Copy(f, s)
		return err
	}); err != nil {
		return err
	}
	defer os.Remove(pending)
	return publish(pending, target)
}

func acquire(vmDir string) (func(), error) {
	if err := os.MkdirAll(vmDir, 0700); err != nil {
		return nil, err
	}
	lock := filepath.Join(vmDir, ".lock")
	if err := os.Mkdir(lock, 0700); err != nil {
		return nil, fmt.Errorf("VM 已锁定或无法加锁；异常退出后须人工确认 QEMU 已退出再移除 %s: %w", lock, err)
	}
	return func() { _ = os.Remove(lock) }, nil
}

func ensureIdentity(p Plan, c Config) error {
	target := filepath.Join(p.VMDir, "vm.json")
	if _, err := managedFile(target); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	b, _ := json.MarshalIndent(vmIdentity(c), "", "  ")
	pending := target + ".pending"
	if err := newFile(pending, func(f *os.File) error { _, err := f.Write(b); return err }); err != nil {
		return err
	}
	defer os.Remove(pending)
	return publish(pending, target)
}

// Launch validates content once after taking the per-VM lock. Errors from probe, image
// creation and QEMU are retained in a new log for every attempt.
func Launch(ctx context.Context, c Config, o Options, r Runner, out io.Writer) (logPath string, err error) {
	return launch(ctx, c, o, r, out, false, nil)
}

// Prepare validates the pinned runtime, prepares independent firmware and QCOW2,
// and performs all pre-launch checks without starting QEMU. External drivers must
// hold their own instance lock and use the host's process authority for launch.
func Prepare(ctx context.Context, c Config, o Options, r Runner, out io.Writer) (string, error) {
	return launch(ctx, c, o, r, out, true, nil)
}

// PreparePlan returns the exact plan validated during disk preparation, avoiding
// a redundant ISO digest read merely to rebuild identical launch arguments.
func PreparePlan(ctx context.Context, c Config, o Options, r Runner, out io.Writer) (Plan, string, error) {
	var plan Plan
	log, err := launch(ctx, c, o, r, out, true, &plan)
	return plan, log, err
}

func launch(ctx context.Context, c Config, o Options, r Runner, out io.Writer, prepareOnly bool, planOut *Plan) (logPath string, err error) {
	dir, err := vmDirectory(o)
	if err != nil {
		return "", err
	}
	release, err := acquire(dir)
	if err != nil {
		return "", err
	}
	defer release()
	f, err := os.CreateTemp(dir, "run-*.log")
	if err != nil {
		return "", err
	}
	logPath = f.Name()
	defer f.Close()
	defer func() {
		if err != nil {
			fmt.Fprintln(f, "错误:", err)
		}
	}()
	w := io.MultiWriter(f, out)
	fmt.Fprintln(w, "Validating pinned runtime content under the VM lock")
	if err = c.Validate(); err != nil {
		return logPath, err
	}
	fmt.Fprintln(w, "Validating installation media and existing VM data under the VM lock")
	p, err := BuildPlan(c, o)
	if err != nil {
		return logPath, err
	}
	if p.VMDir != dir {
		return logPath, fmt.Errorf("加锁期间 VM 根目录发生改变")
	}
	// Probe is a declaration check, never proof of hardware or guest rendering.
	probe, probeErr := Probe(ctx, c, r)
	b, _ := json.MarshalIndent(probe, "", "  ")
	fmt.Fprintln(w, string(b))
	if probeErr != nil {
		return logPath, probeErr
	}
	if o.SelectGraphics != nil {
		o.Mode, err = o.SelectGraphics(probe)
		if err != nil {
			return logPath, err
		}
		if o.Mode != "2d" && o.Mode != "virgl" && o.Mode != "venus" {
			return logPath, fmt.Errorf("graphics policy returned invalid mode %q", o.Mode)
		}
		if o.Mode == "venus" && c.Profile != "winq-emu-alpha10" {
			return logPath, fmt.Errorf("graphics policy selected unsupported Venus profile")
		}
		if err = applyGraphicsPlan(c, o, &p); err != nil {
			return logPath, err
		}
	}
	b, _ = json.MarshalIndent(p, "", "  ")
	fmt.Fprintln(w, string(b))
	if err = requireMode(probe, p.Mode, o.Display); err != nil {
		return logPath, err
	}
	if err = ensureIdentity(p, c); err != nil {
		return logPath, err
	}
	firmwareSource, firmwareName := c.Firmware.Code, "firmware.fd"
	if c.Firmware.Layout == "split" {
		firmwareSource, firmwareName = c.Firmware.Vars, "vars.fd"
	}
	if err = copyFirmware(firmwareSource, filepath.Join(p.VMDir, firmwareName)); err != nil {
		return logPath, err
	}
	disk := filepath.Join(p.VMDir, "disk.qcow2")
	if _, statErr := os.Lstat(disk); errors.Is(statErr, os.ErrNotExist) {
		if o.RequireExistingDisk {
			return logPath, fmt.Errorf("prepared VM disk is missing; refusing recreation: %w", statErr)
		}
		pending := p.CreateDisk.Args[3]
		if err = newFile(pending, func(*os.File) error { return nil }); err != nil {
			return logPath, err
		}
		defer os.Remove(pending)
		if err = r.Run(ctx, p.CreateDisk, w); err != nil {
			return logPath, fmt.Errorf("创建磁盘失败: %w", err)
		}
		if err = validateDisk(pending); err != nil {
			return logPath, err
		}
		if err = publish(pending, disk); err != nil {
			return logPath, err
		}
	} else if statErr != nil {
		return logPath, statErr
	}
	if err = validateExisting(p, c, o); err != nil {
		return logPath, err
	}
	// qemu-img's parser provides a second check before QEMU opens the disk writable.
	info := capture(ctx, r, Command{c.QEMUImg, []string{"info", "--output=json", disk}})
	b, _ = json.Marshal(info)
	fmt.Fprintln(w, string(b))
	if info.Error != "" {
		return logPath, fmt.Errorf("读取磁盘信息失败: %s", info.Error)
	}
	var diskInfo struct {
		Format      string `json:"format"`
		VirtualSize int64  `json:"virtual-size"`
		Backing     string `json:"backing-filename"`
	}
	if e := json.Unmarshal([]byte(info.Output), &diskInfo); e != nil || diskInfo.Format != "qcow2" || diskInfo.VirtualSize <= 0 || diskInfo.Backing != "" {
		return logPath, fmt.Errorf("qemu-img 未确认独立 QCOW2 磁盘")
	}
	if err = validateExisting(p, c, o); err != nil {
		return logPath, err
	}
	if prepareOnly {
		if planOut != nil {
			*planOut = p
		}
		return logPath, nil
	}
	fmt.Fprintln(w, "启动 QEMU：以下仅记录进程退出状态；客体桌面、WHPX 与 GPU 的真实验收需单独记录。")
	if len(p.QEMUEnv) != 0 {
		runner, ok := r.(EnvironmentRunner)
		if !ok {
			return logPath, fmt.Errorf("runner cannot apply planned QEMU environment")
		}
		err = runner.RunEnv(ctx, p.QEMU, p.QEMUEnv, w)
	} else {
		err = r.Run(ctx, p.QEMU, w)
	}
	if err != nil {
		return logPath, fmt.Errorf("QEMU 启动或运行失败（GPU 不降级）: %w", err)
	}
	fmt.Fprintln(w, "QEMU 进程退出码为 0；这不构成客体启动或硬件加速成功的证明。")
	return logPath, nil
}
