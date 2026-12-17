package driver

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

var gdi = syscall.NewLazyDLL("gdi32.dll")
var createFrameDC = gdi.NewProc("CreateCompatibleDC")
var deleteFrameDC = gdi.NewProc("DeleteDC")
var createFrameDIB = gdi.NewProc("CreateDIBSection")
var deleteFrameBitmap = gdi.NewProc("DeleteObject")
var selectFrameBitmap = gdi.NewProc("SelectObject")
var printFrame = displayUser32.NewProc("PrintWindow")

// Capture just the owned SDL client, including accelerated content. Never
// sample the screen DC, which could include other applications or overlays.
func (target DisplayTarget) WindowFrame() ([]byte, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	previous, _, err := setThreadDPI.Call(^uintptr(3))
	if previous == 0 {
		return nil, err
	}
	defer setThreadDPI.Call(previous)
	w, h, err := target.ClientSize()
	if err != nil || w < 1 || h < 1 || w > 8192 || h > 8192 || w*h > 16777216 {
		return nil, fmt.Errorf("display unavailable")
	}
	windows, err := listDisplayWindows(target.PID)
	if err != nil {
		return nil, err
	}
	for _, win := range windows {
		if !win.visible || !primarySDLWindow(win, target) {
			continue
		}
		dc, _, err := createFrameDC.Call(0)
		if dc == 0 {
			return nil, err
		}
		defer deleteFrameDC.Call(dc)
		header := [10]uint32{40, uint32(w), uint32(-h), 1 | (32 << 16)}
		var bits unsafe.Pointer
		bitmap, _, err := createFrameDIB.Call(dc, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
		if bitmap == 0 || bits == nil {
			return nil, err
		}
		defer deleteFrameBitmap.Call(bitmap)
		old, _, err := selectFrameBitmap.Call(dc, bitmap)
		if old == 0 {
			return nil, err
		}
		defer selectFrameBitmap.Call(dc, old)
		ok, _, err := printFrame.Call(win.handle, dc, 3)
		if ok == 0 {
			return nil, err
		}
		current, found := readDisplayWindow(win.handle)
		if !found || !primarySDLWindow(current, target) {
			return nil, fmt.Errorf("display changed")
		}
		src := unsafe.Slice((*byte)(bits), w*h*4)
		prefix := fmt.Sprintf("P6\n%d %d\n255\n", w, h)
		out := make([]byte, len(prefix)+w*h*3)
		copy(out, prefix)
		for i, j := 0, len(prefix); i < len(src); i, j = i+4, j+3 {
			out[j], out[j+1], out[j+2] = src[i+2], src[i+1], src[i]
		}
		return out, nil
	}
	return nil, fmt.Errorf("no SDL display")
}
