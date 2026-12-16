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
}
