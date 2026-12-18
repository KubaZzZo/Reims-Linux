//go:build windows

package driver

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var displayUser32 = syscall.NewLazyDLL("user32.dll")
var enumDisplayWindows = displayUser32.NewProc("EnumWindows")
var displayWindowPID = displayUser32.NewProc("GetWindowThreadProcessId")
var displayWindowClass = displayUser32.NewProc("GetClassNameW")
var displayWindowText = displayUser32.NewProc("GetWindowTextW")
var displayWindowVisible = displayUser32.NewProc("IsWindowVisible")
var showDisplayWindowAsync = displayUser32.NewProc("ShowWindowAsync")
var setThreadDPI = displayUser32.NewProc("SetThreadDpiAwarenessContext")
var isIconic = displayUser32.NewProc("IsIconic")
var getClientRect = displayUser32.NewProc("GetClientRect")
var displayMonitor = displayUser32.NewProc("MonitorFromWindow")
var displayDPI = displayUser32.NewProc("GetDpiForWindow")

func readDisplayWindow(hwnd uintptr) (displayWindow, bool) {
	var pid uint32
	thread, _, _ := displayWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if thread == 0 {
		return displayWindow{}, false
	}
	var class [256]uint16
	n, _, _ := displayWindowClass.Call(hwnd, uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
	if n == 0 {
		return displayWindow{}, false
	}
	var title [1024]uint16
	n, _, _ = displayWindowText.Call(hwnd, uintptr(unsafe.Pointer(&title[0])), uintptr(len(title)))
	if n == 0 {
		return displayWindow{}, false
	}
	visible, _, _ := displayWindowVisible.Call(hwnd)
	return displayWindow{handle: hwnd, pid: int(pid), class: syscall.UTF16ToString(class[:]), title: syscall.UTF16ToString(title[:]), visible: visible != 0}, true
}

// One callback for the process, rather than leaking a syscall callback on every
// Start. EnumWindows invokes it synchronously; callers serialize the result.
var displayEnumMu sync.Mutex
var displayEnumEntries []displayWindow
var displayEnumCallback = syscall.NewCallback(func(hwnd, targetPID uintptr) uintptr {
	var pid uint32
	displayWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if uintptr(pid) == targetPID {
		if w, ok := readDisplayWindow(hwnd); ok {
			displayEnumEntries = append(displayEnumEntries, w)
		}
	}
	return 1
})

func listDisplayWindows(pid int) ([]displayWindow, error) {
	displayEnumMu.Lock()
	defer displayEnumMu.Unlock()
	displayEnumEntries = nil
	ok, _, err := enumDisplayWindows.Call(displayEnumCallback, uintptr(pid))
	entries := displayEnumEntries
	displayEnumEntries = nil
	if ok == 0 {
		return nil, fmt.Errorf("EnumWindows: %v", err)
	}
	return entries, nil
}

// SampleDisplay samples a visible, non-minimized primary SDL window. It never
// reveals or activates a window. A missing size is transient during minimize.
func (target DisplayTarget) SampleDisplay() (DisplaySample, error) {
	// QEMU can resize its own window to the guest mode. Feeding virtualized
	// coordinates back to it repeatedly shrinks the desktop at high DPI.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	previous, _, err := setThreadDPI.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2
	if previous == 0 {
		return DisplaySample{}, fmt.Errorf("per-monitor DPI context: %w", err)
	}
	defer setThreadDPI.Call(previous)
	id, alive, err := InspectProcess(target.PID)
	if err != nil || !alive || id != target.ProcessIdentity {
		return DisplaySample{}, fmt.Errorf("VM display process changed")
	}
	windows, err := listDisplayWindows(target.PID)
	if err != nil {
		return DisplaySample{}, err
	}
	for _, w := range windows {
		if !w.visible || !primarySDLWindow(w, target) {
			continue
		}
		if iconic, _, _ := isIconic.Call(w.handle); iconic != 0 {
			continue
		}
		monitor, _, _ := displayMonitor.Call(w.handle, 2) // MONITOR_DEFAULTTONEAREST
		dpi, _, _ := displayDPI.Call(w.handle)
		var rect [4]int32
		ok, _, _ := getClientRect.Call(w.handle, uintptr(unsafe.Pointer(&rect[0])))
		if ok == 0 || monitor == 0 || dpi == 0 {
			continue
		}
		// A move or minimize can race the rectangle read itself.
		current, found := readDisplayWindow(w.handle)
		if !found || !current.visible || !primarySDLWindow(current, target) {
			continue
		}
		currentMonitor, _, _ := displayMonitor.Call(w.handle, 2)
		currentDPI, _, _ := displayDPI.Call(w.handle)
		iconic, _, _ := isIconic.Call(w.handle)
		if currentMonitor != monitor || currentDPI != dpi || iconic != 0 {
			continue
		}
		return DisplaySample{Window: w.handle, Monitor: monitor, DPI: int(dpi), Width: int(rect[2]), Height: int(rect[3])}, nil
	}
	return DisplaySample{}, nil
}

func restoreSDLDisplay(ctx context.Context, target DisplayTarget) (string, error) {
	if target.PID <= 0 || uint64(target.PID) > uint64(^uint32(0)) || target.ProcessIdentity == "" || target.Title == "" {
		return "", fmt.Errorf("SDL recovery requires a recorded process and display identity")
	}
	// Retain the handle for the complete attempt. Never search a child process
	// tree or fall back to title-only matching when the recorded process exits.
	h, err := syscall.OpenProcess(0x1000, false, uint32(target.PID))
	if err != nil {
		return "", fmt.Errorf("SDL process identity unavailable: %w", err)
	}
	defer syscall.CloseHandle(h)
	check := func() error {
		identity, alive, err := inspectProcessHandle(target.PID, h)
		if err != nil {
			return fmt.Errorf("SDL process identity unavailable: %w", err)
		}
		if !alive || identity != target.ProcessIdentity {
			return fmt.Errorf("SDL process exited or creation identity changed; refusing window recovery")
		}
		return nil
	}
	show := func(hwnd uintptr) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := check(); err != nil {
			return err
		}
		w, ok := readDisplayWindow(hwnd)
		if !ok || !primarySDLWindow(w, target) {
			return fmt.Errorf("SDL window identity changed before reveal")
		}
		if w.visible {
			return nil
		}
		// SW_SHOWNOACTIVATE. Do not call SetForegroundWindow, BringWindowToTop,
		// AttachThreadInput, restore minimized windows, or change other displays.
		okResult, _, err := showDisplayWindowAsync.Call(hwnd, 4)
		if okResult == 0 {
			return fmt.Errorf("ShowWindowAsync(SW_SHOWNOACTIVATE): %v", err)
		}
		return nil
	}
	return waitSDLDisplay(ctx, target, check, func() ([]displayWindow, error) { return listDisplayWindows(target.PID) }, show)
}
