package poc

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"reims-linux/internal/testutil"
)

func fixture(t *testing.T) (Config, Options) {
	t.Helper()
	root := testutil.TempDir(t)
	runtimeDir := filepath.Join(root, "runtime space,逗号")
	data := filepath.Join(root, "VM data,数据")
	for _, p := range []string{runtimeDir, data} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name string, b []byte) (string, string) {
		p := filepath.Join(runtimeDir, name)
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
		h, err := hashFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return p, h
	}
	q, qh := write("qemu-system-x86_64.exe", []byte("test fixture only, never executed"))
	i, ih := write("qemu-img.exe", []byte("image tool fixture only"))
	f, fh := write("OVMF.4m.fd", make([]byte, 4*1024*1024))
	isoBytes := make([]byte, 40960)
	copy(isoBytes[32769:], "CD001")
	iso, isoh := write("Ubuntu 24.04, LTS.iso", isoBytes)
	c := Config{Profile: "qemu-virgl-whpx-v0.0.5", QEMU: q, QEMUImg: i, DataDir: runtimeDir, Version: "10.0.50", QEMUSHA256: qh, QEMUImgSHA256: ih, CPU: "qemu64,+sse4.2", IRQChip: "off", Firmware: Firmware{Layout: "combined", Code: f, CodeSHA256: fh}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	return c, Options{Root: data, Name: "ubuntu", ISO: iso, ISOSHA256: isoh, Mode: "2d", MemoryMiB: 4096, CPUs: 4, DiskGiB: 64}
}

type fakeRunner struct {
	calls      []Command
	failCreate bool
	failBoot   bool
	noGL       bool
	version    string
	entered    chan struct{}
	resume     chan struct{}
}

func qcowFixture() []byte {
	b := make([]byte, 4096)
	copy(b, "QFI\xfb")
	binary.BigEndian.PutUint32(b[4:8], 3)
	binary.BigEndian.PutUint64(b[24:32], 64*1024*1024*1024)
	return b
}

func (r *fakeRunner) Run(ctx context.Context, c Command, w io.Writer) error {
	r.calls = append(r.calls, c)
	switch strings.Join(c.Args, " ") {
	case "--version":
		v := r.version
		if v == "" {
			v = "10.0.50"
		}
		fmt.Fprintln(w, "QEMU emulator version "+v)
	case "-accel help":
		fmt.Fprintln(w, "Accelerators supported in QEMU binary:\nwhpx\ntcg")
	case "-display help":
		fmt.Fprintln(w, "Available display backend types:\nnone\nsdl")
	case "-device help":
		fmt.Fprintln(w, `name "virtio-vga"`)
		if !r.noGL {
			fmt.Fprintln(w, `name "virtio-vga-gl"`)
		}
	case "-device virtio-vga-gl,help":
		if r.noGL {
			return errors.New("unknown device")
		}
		fmt.Fprintln(w, "virtio-vga-gl options:\n  blob=<bool>\n  venus=<bool>\n  hostmem=<size>")
	default:
		if c.Args[0] == "create" {
			if r.failCreate {
				_ = os.WriteFile(c.Args[3], []byte("partial"), 0600)
				return errors.New("image creation failed")
			}
			return os.WriteFile(c.Args[3], qcowFixture(), 0600)
		}
		if c.Args[0] == "info" {
			fmt.Fprintln(w, `{"format":"qcow2","virtual-size":68719476736}`)
			return nil
		}
		if r.entered != nil {
			close(r.entered)
			select {
			case <-r.resume:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if r.failBoot {
			fmt.Fprintln(w, "SDL GPU initialization failed")
			return errors.New("exit status 1")
		}
	}
	return nil
}

func blocks(t *testing.T, p Plan) map[string]map[string]any {
	t.Helper()
	result := map[string]map[string]any{}
	for i, arg := range p.QEMU.Args {
		if arg != "-blockdev" {
			continue
		}
		var b map[string]any
		if err := json.Unmarshal([]byte(p.QEMU.Args[i+1]), &b); err != nil {
			t.Fatal(err)
		}
		result[b["node-name"].(string)] = b
	}
	return result
}

func TestArgumentPlanAndLiteralWindowsPaths(t *testing.T) {
	c, o := fixture(t)
	p, err := BuildPlan(c, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.VMDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview wrote VM directory")
	}
	b := blocks(t, p)
	if got := b["install"]["file"].(map[string]any)["filename"]; got != o.ISO {
		t.Fatalf("ISO changed: %v", got)
	}
	if b["fw0"]["read-only"] != false {
		t.Fatal("combined firmware must preserve variables")
	}
	if b["osdisk"]["backing"] != nil {
		t.Fatal("backing chain must be disabled")
	}
	args := strings.Join(p.QEMU.Args, " ")
	for _, want := range []string{"whpx,kernel-irqchip=off", "sdl,gl=off", "-vga none", "-device virtio-vga", "-L " + c.DataDir} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, path := range []string{`C:\Users\Test User\VM,one\disk.qcow2`, `D:\$data\comma,,name.iso`, `C:\a b\quote';&(x).iso`} {
		arg := blockArgs("test", "raw", path, true)[1]
		var decoded struct {
			File struct {
				Driver   string
				Filename string
			}
		}
		if err := json.Unmarshal([]byte(arg), &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.File.Filename != path || decoded.File.Driver != "file" {
			t.Fatalf("path did not round trip: %q", arg)
		}
	}
}

func TestPlanUSBKeyboardAndTablet(t *testing.T) {
	c, o := fixture(t)
	c.Profile, c.CPU, c.IRQChip = "winq-emu-alpha10", "host", "off"
	for _, mode := range []string{"2d", "virgl", "venus"} {
		t.Run(mode, func(t *testing.T) {
			o.Mode = mode
			p, err := BuildPlan(c, o)
			if err != nil {
				t.Fatal(err)
			}
			devices := map[string]int{}
			for i, arg := range p.QEMU.Args {
				if arg == "-device" && i+1 < len(p.QEMU.Args) {
					devices[p.QEMU.Args[i+1]]++
				}
				if arg == "-nodefaults" || strings.Contains(arg, "i8042=off") {
					t.Fatal("default PS/2 controller disabled:", p.QEMU.Args)
				}
			}
			for _, device := range []string{"qemu-xhci,id=xhci", "usb-tablet,bus=xhci.0", "usb-kbd,bus=xhci.0"} {
				if devices[device] != 1 {
					t.Errorf("want one %s, got %d", device, devices[device])
				}
			}
		})
	}
}

func TestProfilesAndModes(t *testing.T) {
	c, o := fixture(t)
	o.Mode = "virgl"
	p, err := BuildPlan(c, o)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(p.QEMU.Args, " "), "virtio-vga-gl -display sdl,gl=on") {
		t.Fatal(p.QEMU.Args)
	}
	o.Mode = "venus"
	if _, err := BuildPlan(c, o); err == nil {
		t.Fatal("Venus accepted for v0.0.5")
	}
	c.Profile, c.CPU, c.IRQChip = "winq-emu-alpha10", "host", "on"
	p, err = BuildPlan(c, o)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(p.QEMU.Args, " "), "virtio-vga-gl,blob=on,hostmem=4G,venus=on -display sdl,gl=on") {
		t.Fatal(p.QEMU.Args)
	}
	c.Profile = "qemu-virgl-whpx-v0.0.5"
	if err := c.Validate(); err == nil {
		t.Fatal("host and irqchip=on accepted for old runtime")
	}
}

func TestStaticProbeIsNotRuntimeProof(t *testing.T) {
	c, _ := fixture(t)
	r := &fakeRunner{}
	p, err := Probe(context.Background(), c, r)
	if err != nil {
		t.Fatal(err)
	}
	for _, cap := range []string{"whpx", "sdl", "2d", "virgl", "venus"} {
		if !p.Declared[cap] {
			t.Errorf("missing %s: %+v", cap, p)
		}
	}
	if p.Kind != "static-help" || !strings.HasPrefix(p.Runtime, "未验证") {
		t.Fatal("probe overstated validation")
	}
	if len(r.calls) != 6 {
		t.Fatal(r.calls)
	}
	r = &fakeRunner{noGL: true}
	p, err = Probe(context.Background(), c, r)
	if err != nil || !p.Declared["2d"] || p.Declared["virgl"] || p.Declared["venus"] {
		t.Fatalf("wrong optional capability handling: %+v %v", p, err)
	}
	if err := requireMode(p, "virgl", "sdl"); err == nil {
		t.Fatal("silently downgraded")
	}
	if _, err := Probe(context.Background(), c, &fakeRunner{version: "11.0.0"}); err == nil {
		t.Fatal("version mismatch accepted")
	}
	if hasToken(`name "virtio-vga-gl"`, "virtio-vga") {
		t.Fatal("2D false positive from GL device name")
	}
}

func TestInstallColdBootAndFailedLaunchReuseData(t *testing.T) {
	c, o := fixture(t)
	r := &fakeRunner{failBoot: true}
	log, err := Launch(context.Background(), c, o, r, io.Discard)
	if err == nil {
		t.Fatal("boot failure ignored")
	}
	b, readErr := os.ReadFile(log)
	if readErr != nil || !bytes.Contains(b, []byte("SDL GPU initialization failed")) || !bytes.Contains(b, []byte("错误:")) {
		t.Fatalf("missing failure log: %s %v", b, readErr)
	}
	dir := filepath.Dir(log)
	firmware := filepath.Join(dir, "firmware.fd")
	disk := filepath.Join(dir, "disk.qcow2")
	// Simulate guest changes in NVRAM and disk; retry must preserve both.
	for _, p := range []string{firmware, disk} {
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt([]byte("guest persistent data"), 1024); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	beforeFW, _ := os.ReadFile(firmware)
	beforeDisk, _ := os.ReadFile(disk)
	o.ISO, o.ISOSHA256, o.DiskGiB = "", "", 128
	r = &fakeRunner{}
	log2, err := Launch(context.Background(), c, o, r, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if log == log2 {
		t.Fatal("log overwritten")
	}
	for _, call := range r.calls {
		if call.Args[0] == "create" {
			t.Fatal("existing disk recreated")
		}
	}
	afterFW, _ := os.ReadFile(firmware)
	afterDisk, _ := os.ReadFile(disk)
	if !bytes.Equal(beforeFW, afterFW) || !bytes.Equal(beforeDisk, afterDisk) {
		t.Fatal("guest data overwritten")
	}
	p, err := BuildPlan(c, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := blocks(t, p)["install"]; ok || p.Boot != "system-disk" || !strings.Contains(strings.Join(p.QEMU.Args, " "), "order=c,menu=on") {
		t.Fatal("cold boot still installs ISO")
	}
	if _, err := os.Stat(filepath.Join(dir, ".lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("lock not released")
	}
}

func TestCreateFailureIsRetryableAndDoesNotPublishPartialDisk(t *testing.T) {
	c, o := fixture(t)
	if _, err := Launch(context.Background(), c, o, &fakeRunner{failCreate: true}, io.Discard); err == nil {
		t.Fatal("creation error ignored")
	}
	dir := filepath.Join(o.Root, o.Name)
	for _, name := range []string{"disk.qcow2", ".disk.pending", ".lock"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("partial state left: %s", name)
		}
	}
	if _, err := Launch(context.Background(), c, o, &fakeRunner{}, io.Discard); err != nil {
		t.Fatal("retry failed:", err)
	}
}

func TestConcurrentLaunchAndStaleLock(t *testing.T) {
	c, o := fixture(t)
	r := &fakeRunner{entered: make(chan struct{}), resume: make(chan struct{})}
	var wg sync.WaitGroup
	wg.Add(1)
	var firstErr error
	go func() { defer wg.Done(); _, firstErr = Launch(context.Background(), c, o, r, io.Discard) }()
	<-r.entered
	second := &fakeRunner{}
	if _, err := Launch(context.Background(), c, o, second, io.Discard); err == nil {
		t.Error("second concurrent launch accepted")
	}
	if len(second.calls) != 0 {
		t.Error("second process executed commands before acquiring lock")
	}
	close(r.resume)
	wg.Wait()
	if firstErr != nil {
		t.Fatal(firstErr)
	}
	lock := filepath.Join(o.Root, o.Name, ".lock")
	if err := os.Mkdir(lock, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Launch(context.Background(), c, o, &fakeRunner{}, io.Discard); err == nil {
		t.Fatal("stale lock automatically removed")
	}
}

func TestSplitFirmwareAndLostVariables(t *testing.T) {
	c, o := fixture(t)
	c.Firmware.Layout = "split"
	c.Firmware.Vars = filepath.Join(filepath.Dir(c.Firmware.Code), "edk2-i386-vars.fd")
	if err := os.WriteFile(c.Firmware.Vars, make([]byte, 528*1024), 0600); err != nil {
		t.Fatal(err)
	}
	c.Firmware.VarsSHA256, _ = hashFile(c.Firmware.Vars)
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := Launch(context.Background(), c, o, &fakeRunner{}, io.Discard); err != nil {
		t.Fatal(err)
	}
	p, err := BuildPlan(c, o)
	if err != nil {
		t.Fatal(err)
	}
	b := blocks(t, p)
	if b["fw0"]["read-only"] != true || b["fw1"]["read-only"] != false {
		t.Fatal("split firmware not isolated")
	}
	if err := os.Remove(filepath.Join(p.VMDir, "vars.fd")); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildPlan(c, o); err == nil {
		t.Fatal("lost variables silently recreated")
	}
}

func TestValidationRejectsUnsafeInputs(t *testing.T) {
	c, o := fixture(t)
	for _, name := range []string{"../escape", "a/b", "a\\b", "CON", "NUL", "COM1", "has space", "a,b"} {
		bad := o
		bad.Name = name
		if _, err := BuildPlan(c, bad); err == nil {
			t.Errorf("unsafe name accepted: %q", name)
		}
	}
	bad := o
	bad.ISO, bad.ISOSHA256 = "", ""
	if _, err := BuildPlan(c, bad); err == nil {
		t.Fatal("cold boot created blank disk")
	}
	bad = o
	bad.ISOSHA256 = strings.Repeat("0", 64)
	if _, err := BuildPlan(c, bad); err == nil {
		t.Fatal("bad ISO digest accepted")
	}
	bad = o
	bad.ISO = filepath.Dir(o.ISO)
	if _, err := BuildPlan(c, bad); err == nil {
		t.Fatal("directory accepted as ISO")
	}
	bad = o
	bad.Root = "relative"
	if _, err := BuildPlan(c, bad); err == nil {
		t.Fatal("relative root accepted")
	}
	corrupt := c
	corrupt.QEMUSHA256 = strings.Repeat("0", 64)
	if err := corrupt.Validate(); err == nil {
		t.Fatal("bad runtime digest accepted")
	}
	dir := filepath.Join(o.Root, o.Name)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "disk.qcow2"), qcowFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildPlan(c, o); err == nil {
		t.Fatal("unmanaged existing disk adopted")
	}
}

func TestBackingFileAndFirmwareDriftRejected(t *testing.T) {
	c, o := fixture(t)
	if _, err := Launch(context.Background(), c, o, &fakeRunner{}, io.Discard); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(o.Root, o.Name, "disk.qcow2")
	b := qcowFixture()
	binary.BigEndian.PutUint64(b[8:16], 104)
	if err := os.WriteFile(disk, b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildPlan(c, o); err == nil {
		t.Fatal("backing file accepted")
	}
	b = qcowFixture()
	binary.BigEndian.PutUint64(b[72:80], 4) // QCOW2_INCOMPAT_DATA_FILE
	if err := os.WriteFile(disk, b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildPlan(c, o); err == nil {
		t.Fatal("external data file accepted")
	}
	if err := os.WriteFile(disk, qcowFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	c.Firmware.CodeSHA256 = strings.Repeat("f", 64)
	if _, err := BuildPlan(c, o); err == nil {
		t.Fatal("firmware identity drift ignored")
	}
}

func TestNoReplacementAndPendingCrashFile(t *testing.T) {
	dir := t.TempDir()
	pending, target := filepath.Join(dir, "pending"), filepath.Join(dir, "target")
	if err := os.WriteFile(pending, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publish(pending, target); err == nil {
		t.Fatal("existing target replaced")
	}
	b, _ := os.ReadFile(target)
	if string(b) != "existing" {
		t.Fatal("existing data changed")
	}
	c, o := fixture(t)
	vm := filepath.Join(o.Root, o.Name)
	if err := os.Mkdir(vm, 0700); err != nil {
		t.Fatal(err)
	}
	crash := filepath.Join(vm, ".disk.pending")
	if err := os.WriteFile(crash, []byte("from crashed process"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Launch(context.Background(), c, o, &fakeRunner{}, io.Discard); err == nil {
		t.Fatal("crash pending file overwritten")
	}
	b, _ = os.ReadFile(crash)
	if string(b) != "from crashed process" {
		t.Fatal("crash evidence lost")
	}
}

func TestStrictConfig(t *testing.T) {
	c, _ := fixture(t)
	b, _ := json.Marshal(c)
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(p); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{strings.TrimSuffix(string(b), "}") + `,"extraArgs":["-accel","tcg"]}`, string(b) + ` {}`} {
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(p); err == nil {
			t.Fatal("loose config accepted")
		}
	}
}

// Execute only this Go test binary, proving Windows CreateProcess argument
// transport without downloading or executing a third-party binary.
func TestExecRunnerPreservesArguments(t *testing.T) {
	t.Setenv("REIMS_ARGV_HELPER", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`C:\VM data,one\disk.qcow2`, `D:\Ubuntu 24.04, LTS.iso`, `{"filename":"C:\\path space,comma\\disk"}`, `spaces & $ (x) ' "`}
	args := append([]string{"-test.run=^TestArgvHelper$", "--"}, want...)
	var out bytes.Buffer
	if err := (ExecRunner{}).Run(context.Background(), Command{exe, args}, &out); err != nil {
		t.Fatal(err, out.String())
	}
	var got []string
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err, out.String())
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args changed: %#v", got)
	}
}

func TestArgvHelper(t *testing.T) {
	if os.Getenv("REIMS_ARGV_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			_ = json.NewEncoder(os.Stdout).Encode(os.Args[i+1:])
			os.Exit(0)
		}
	}
	os.Exit(2)
}

func TestLaunchLocksBeforeContentValidation(t *testing.T) {
	c, o := fixture(t)
	dir := filepath.Join(o.Root, o.Name)
	release, err := acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// Neither ISO nor runtime content validation should run before this lock.
	o.ISOSHA256 = strings.Repeat("0", 64)
	c.QEMUSHA256 = strings.Repeat("0", 64)
	r := &fakeRunner{}
	_, err = Launch(context.Background(), c, o, r, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "已锁定") {
		t.Fatalf("content validation ran before lock: %v", err)
	}
	if len(r.calls) != 0 {
		t.Fatal("external command before lock")
	}
}

func TestRejectHardlinkedWritableVMFiles(t *testing.T) {
	for _, kind := range []string{"disk", "combined-firmware", "split-vars"} {
		t.Run(kind, func(t *testing.T) {
			c, o := fixture(t)
			firmwareName := "firmware.fd"
			if kind == "split-vars" {
				c.Firmware.Layout = "split"
				c.Firmware.Vars = filepath.Join(filepath.Dir(c.Firmware.Code), "vars-template.fd")
				if err := os.WriteFile(c.Firmware.Vars, make([]byte, 528*1024), 0600); err != nil {
					t.Fatal(err)
				}
				c.Firmware.VarsSHA256, _ = hashFile(c.Firmware.Vars)
				firmwareName = "vars.fd"
			}
			if _, err := Launch(context.Background(), c, o, &fakeRunner{}, io.Discard); err != nil {
				t.Fatal(err)
			}
			original := filepath.Join(o.Root, o.Name)
			o.Name = "clone"
			clone := filepath.Join(o.Root, o.Name)
			if err := os.Mkdir(clone, 0700); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"vm.json", "disk.qcow2", firmwareName} {
				b, err := os.ReadFile(filepath.Join(original, name))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(clone, name), b, 0600); err != nil {
					t.Fatal(err)
				}
			}
			name, source := "disk.qcow2", filepath.Join(original, "disk.qcow2")
			if kind == "combined-firmware" {
				name, source = firmwareName, c.Firmware.Code
			}
			if kind == "split-vars" {
				name, source = firmwareName, c.Firmware.Vars
			}
			target := filepath.Join(clone, name)
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(source, target); err != nil {
				t.Fatal(err)
			}
			before, _ := hashFile(source)
			r := &fakeRunner{}
			_, err := Launch(context.Background(), c, o, r, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "硬链接") {
				t.Fatalf("hardlinked %s accepted: %v", name, err)
			}
			if len(r.calls) != 0 {
				t.Fatal("hardlinked writable file reached runtime")
			}
			after, _ := hashFile(source)
			if before != after {
				t.Fatal("source VM or template changed")
			}
		})
	}
}

type runnerFunc func(context.Context, Command, io.Writer) error

func (f runnerFunc) Run(ctx context.Context, c Command, w io.Writer) error { return f(ctx, c, w) }

func TestPublishedFilesAndFinalLinkCheck(t *testing.T) {
	for _, lateAlias := range []bool{false, true} {
		t.Run(fmt.Sprint("late-alias=", lateAlias), func(t *testing.T) {
			c, o := fixture(t)
			fake := &fakeRunner{}
			infoSeen, bootSeen := false, false
			dir := filepath.Join(o.Root, o.Name)
			r := runnerFunc(func(ctx context.Context, cmd Command, w io.Writer) error {
				if cmd.Args[0] == "info" {
					infoSeen = true
					for _, name := range []string{"disk.qcow2", "firmware.fd"} {
						if _, err := writableManagedFile(filepath.Join(dir, name)); err != nil {
							return err
						}
					}
					for _, name := range []string{".disk.pending", "firmware.fd.pending"} {
						if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
							return fmt.Errorf("pending link still present: %s", name)
						}
					}
					if lateAlias {
						if err := os.Link(filepath.Join(dir, "disk.qcow2"), filepath.Join(dir, "unexpected-alias")); err != nil {
							return err
						}
					}
				}
				if cmd.Executable == c.QEMU && len(cmd.Args) > 2 {
					bootSeen = true
				}
				return fake.Run(ctx, cmd, w)
			})
			_, err := Launch(context.Background(), c, o, r, io.Discard)
			if !infoSeen {
				t.Fatal("did not reach image info check", err)
			}
			if lateAlias {
				if err == nil || !strings.Contains(err.Error(), "硬链接") || bootSeen {
					t.Fatalf("late hard link reached boot: %v, boot=%v", err, bootSeen)
				}
			} else if err != nil || !bootSeen {
				t.Fatalf("single-link publication failed: %v", err)
			}
		})
	}
}
