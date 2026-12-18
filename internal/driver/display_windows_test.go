//go:build windows

package driver

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// These windows belong only to this test process. No QEMU, existing VM or
// foreign window is shown, focused, hidden, closed or otherwise modified.
func TestWindowsSDLRecoveryUsesRealWindowAndProcessIdentity(t *testing.T) {
	const name = "reims-linux-window-test"
	title := displayTitle(name)
	getModule := syscall.NewLazyDLL("kernel32.dll").NewProc("GetModuleHandleW")
	registerClass := displayUser32.NewProc("RegisterClassW")
	unregisterClass := displayUser32.NewProc("UnregisterClassW")
	createWindow := displayUser32.NewProc("CreateWindowExW")
	destroyWindow := displayUser32.NewProc("DestroyWindow")
	peekMessage := displayUser32.NewProc("PeekMessageW")
	translateMessage := displayUser32.NewProc("TranslateMessage")
	dispatchMessage := displayUser32.NewProc("DispatchMessageW")
	type windowClass struct {
		style      uint32
		proc       uintptr
		classExtra int32
		winExtra   int32
		instance   uintptr
		icon       uintptr
		cursor     uintptr
		background uintptr
		menu       *uint16
		name       *uint16
	}
	type message struct {
		window  uintptr
		id      uint32
		wparam  uintptr
		lparam  uintptr
		time    uint32
		x, y    int32
		private uint32
	}
	type result struct {
		windows []uintptr
		err     error
	}
	created := make(chan result, 1)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		previous, _, err := setThreadDPI.Call(^uintptr(3)) // per-monitor V2
		if previous == 0 {
			created <- result{err: fmt.Errorf("set fixture DPI context: %v", err)}
			return
		}
		defer setThreadDPI.Call(previous)
		instance, _, _ := getModule.Call(0)
		var classes []*uint16
		var windows []uintptr
		defer func() {
			for _, hwnd := range windows {
				destroyWindow.Call(hwnd)
			}
			for _, class := range classes {
				unregisterClass.Call(uintptr(unsafe.Pointer(class)), instance)
			}
		}()
		for _, className := range []string{"SDL_app", "ReimsLinuxDisplayTest"} {
			class := syscall.StringToUTF16Ptr(className)
			wc := windowClass{proc: displayUser32.NewProc("DefWindowProcW").Addr(), instance: instance, name: class}
			atom, _, err := registerClass.Call(uintptr(unsafe.Pointer(&wc)))
			if atom == 0 {
				created <- result{err: fmt.Errorf("RegisterClassW: %v", err)}
				return
			}
			classes = append(classes, class)
		}
		for i, caption := range []string{title, "QEMU (" + name + "-1)", title} {
			class := classes[0]
			if i == 2 {
				class = classes[1]
			}
			hwnd, _, err := createWindow.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(caption))), 0x00cf0000, 20, 20, 160, 100, 0, 0, instance, 0)
			if hwnd == 0 {
				created <- result{err: fmt.Errorf("CreateWindowExW: %v", err)}
				return
			}
			windows = append(windows, hwnd)
		}
		created <- result{windows: windows}
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
				var msg message
				for {
					available, _, _ := peekMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 1)
					if available == 0 {
						break
					}
					translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
					dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
				}
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("test window thread did not finish")
		}
	})
	var fixture result
	select {
	case fixture = <-created:
	case <-time.After(3 * time.Second):
		t.Fatal("test windows were not created")
	}
	if fixture.err != nil {
		t.Fatal(fixture.err)
	}
	identity, alive, err := InspectProcess(os.Getpid())
	if err != nil || !alive || identity == "" {
		t.Fatalf("test process identity: %q %v %v", identity, alive, err)
	}
	target := DisplayTarget{PID: os.Getpid(), ProcessIdentity: identity, Title: title}
	wrongIdentity := target
	wrongIdentity.ProcessIdentity = "another-creation-time"
	if _, _, err := wrongIdentity.ClientSize(); err == nil {
		t.Fatal("sampled stale process")
	}
	if w, h, err := target.ClientSize(); err != nil || w != 0 || h != 0 {
		t.Fatal("sampled hidden window", w, h, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := restoreSDLDisplay(ctx, wrongIdentity); err == nil {
		t.Fatal("mismatched process creation identity accepted")
	}
	for _, hwnd := range fixture.windows {
		if w, ok := readDisplayWindow(hwnd); !ok || w.visible {
			t.Fatal("identity mismatch revealed a hidden test window")
		}
	}
	resultText, err := restoreSDLDisplay(ctx, target)
	if err != nil || !strings.Contains(resultText, "restored") {
		t.Fatalf("primary window recovery: %q %v", resultText, err)
	}
	foreground, _, _ := displayUser32.NewProc("GetForegroundWindow").Call()
	if foreground == fixture.windows[0] {
		t.Fatal("display recovery activated its test window")
	}
	for i, hwnd := range fixture.windows {
		if w, ok := readDisplayWindow(hwnd); !ok || w.visible != (i == 0) {
			t.Fatalf("wrong window visibility: index=%d %+v ok=%v", i, w, ok)
		}
	}
	resultText, err = restoreSDLDisplay(ctx, target)
	if w, h, err := target.ClientSize(); err != nil || w <= 0 || h <= 0 {
		t.Fatal("missing client area", w, h, err)
	}
	if err != nil || !strings.Contains(resultText, "already visible") {
		t.Fatalf("visible window was not left alone: %q %v", resultText, err)
	}
	// Compare with a physical reference from a per-monitor aware caller. A
	// DPI-unaware caller must receive the same pixels and retain its context.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	previous, _, err := setThreadDPI.Call(^uintptr(3))
	if previous == 0 {
		t.Fatal(err)
	}
	defer setThreadDPI.Call(previous)
	hwnd := fixture.windows[0]
	var rect [4]int32
	if ok, _, err := getClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rect[0]))); ok == 0 {
		t.Fatal(err)
	}
	dpi, _, _ := displayDPI.Call(hwnd)
	monitor, _, _ := displayMonitor.Call(hwnd, 0)
	if monitor == 0 || dpi == 0 {
		t.Fatal("missing test monitor or DPI")
	}
	if ok, _, err := setThreadDPI.Call(^uintptr(0)); ok == 0 { // unaware
		t.Fatal(err)
	}
	sample, err := target.SampleDisplay()
	if err != nil || sample.Window != hwnd || sample.Monitor != monitor || sample.DPI != int(dpi) ||
		sample.Width != int(rect[2]) || sample.Height != int(rect[3]) {
		t.Fatalf("physical client %v at %d DPI, got %+v: %v", rect, dpi, sample, err)
	}
	current, _, _ := displayUser32.NewProc("GetThreadDpiAwarenessContext").Call()
	if same, _, _ := displayUser32.NewProc("AreDpiAwarenessContextsEqual").Call(current, ^uintptr(0)); same == 0 {
		t.Fatal("sampling changed caller DPI awareness")
	}
	t.Logf("physical client %dx%d, window DPI %d", sample.Width, sample.Height, sample.DPI)
}
