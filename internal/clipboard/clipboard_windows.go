//go:build windows

package clipboard

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

const cfUnicodeText = 13

var (
	user32         = syscall.NewLazyDLL("user32.dll")
	createWindow   = user32.NewProc("CreateWindowExW")
	destroyWindow  = user32.NewProc("DestroyWindow")
	openClipboard  = user32.NewProc("OpenClipboard")
	closeClipboard = user32.NewProc("CloseClipboard")
	hasFormat      = user32.NewProc("IsClipboardFormatAvailable")
	getData        = user32.NewProc("GetClipboardData")
	emptyClipboard = user32.NewProc("EmptyClipboard")
	setData        = user32.NewProc("SetClipboardData")

	kernel32     = syscall.NewLazyDLL("kernel32.dll")
	globalAlloc  = kernel32.NewProc("GlobalAlloc")
	globalFree   = kernel32.NewProc("GlobalFree")
	globalSize   = kernel32.NewProc("GlobalSize")
	globalLock   = kernel32.NewProc("GlobalLock")
	globalUnlock = kernel32.NewProc("GlobalUnlock")
	moveMemory   = kernel32.NewProc("RtlMoveMemory")
)

// Delayed rendering can block GetClipboardData inside USER32. Allow the
// caller to time out, but never pile up workers or close from another thread.
var worker = make(chan struct{}, 1)

func onThread(ctx context.Context, fn func() (string, error)) (string, error) {
	select {
	case worker <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-worker }()
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := ctx.Err(); err != nil {
			done <- result{err: err}
			return
		}
		text, err := fn()
		done <- result{text, err}
	}()
	select {
	case r := <-done:
		return r.text, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func open(ctx context.Context, hwnd uintptr) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ok, _, err := openClipboard.Call(hwnd)
		if ok != 0 {
			return nil
		}
		if err != syscall.ERROR_ACCESS_DENIED {
			return fmt.Errorf("OpenClipboard: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func readText(ctx context.Context) (string, error) {
	return onThread(ctx, func() (string, error) {
		if err := open(ctx, 0); err != nil {
			return "", err
		}
		defer closeClipboard.Call()
		return readOpen()
	})
}

func readOpen() (string, error) {
	if ok, _, _ := hasFormat.Call(cfUnicodeText); ok == 0 {
		if count, _, _ := user32.NewProc("CountClipboardFormats").Call(); count != 0 {
			return "", ErrNonText
		}
		return "", ErrNoText
	}
	h, _, err := getData.Call(cfUnicodeText)
	if h == 0 {
		return "", fmt.Errorf("GetClipboardData: %w", err)
	}
	return readMemory(h)
}

func readMemory(h uintptr) (string, error) {
	size, _, err := globalSize.Call(h)
	if size == 0 {
		return "", fmt.Errorf("GlobalSize: %w", err)
	}
	p, _, err := globalLock.Call(h)
	if p == 0 {
		return "", fmt.Errorf("GlobalLock: %w", err)
	}
	// GlobalSize includes allocator padding. Bound the copy and require
	// a terminator inside the allocation, even for untrusted clipboard data.
	buf := make([]uint16, min(size/2, 2*maxBytes+1))
	moveMemory.Call(uintptr(unsafe.Pointer(unsafe.SliceData(buf))), p, uintptr(len(buf)*2))
	globalUnlock.Call(h)
	n := slices.Index(buf, 0)
	if n < 0 {
		if len(buf) > 2*maxBytes {
			return "", errTooLarge
		}
		return "", errors.New("clipboard: unterminated CF_UNICODETEXT")
	}
	for i := 0; i < n; i++ {
		if utf16.IsSurrogate(rune(buf[i])) {
			if i+1 == n || utf16.DecodeRune(rune(buf[i]), rune(buf[i+1])) == utf8.RuneError {
				return "", errors.New("clipboard: invalid UTF-16")
			}
			i++
		}
	}
	return string(utf16.Decode(buf[:n])), nil
}

func allocText(text string) (uintptr, error) {
	buf, err := syscall.UTF16FromString(strings.ReplaceAll(text, "\n", "\r\n"))
	if err != nil {
		return 0, err
	}
	const gmemMoveable = 0x0002
	size := uintptr(len(buf) * 2)
	h, _, err := globalAlloc.Call(gmemMoveable, size)
	if h == 0 {
		return 0, fmt.Errorf("GlobalAlloc: %w", err)
	}
	p, _, err := globalLock.Call(h)
	if p == 0 {
		globalFree.Call(h)
		return 0, fmt.Errorf("GlobalLock: %w", err)
	}
	moveMemory.Call(p, uintptr(unsafe.Pointer(&buf[0])), size)
	globalUnlock.Call(h)
	return h, nil
}

// EmptyClipboard needs a real owner for SetClipboardData. Use a private
// message-only window and eagerly supply the data before destroying it.
func ownerWindow() (uintptr, error) {
	const hwndMessage = ^uintptr(2)
	class := syscall.StringToUTF16Ptr("STATIC")
	hwnd, _, err := createWindow.Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, hwndMessage, 0, 0, 0)
	if hwnd == 0 {
		return 0, fmt.Errorf("CreateWindowExW: %w", err)
	}
	return hwnd, nil
}

var (
	ErrChanged       = errors.New("clipboard: selection changed")
	ErrClear         = errors.New("clipboard: EmptyClipboard failed")
	ErrAfterClear    = errors.New("clipboard: cleared but SetClipboardData failed")
	ErrCommitUnknown = errors.New("clipboard: write outcome unknown")
)

// WriteIfUnchanged compares LF-normalized text while holding the clipboard
// open. An empty expectation matches an empty clipboard, never a non-text one.
func WriteIfUnchanged(ctx context.Context, expected, text string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	text, err := normalize(text)
	if err != nil {
		return err
	}
	return replaceText(ctx, &expected, text, nativeWriter)
}

func writeText(ctx context.Context, text string) error {
	return replaceText(ctx, nil, text, nativeWriter)
}

type clipboardWriter struct {
	open  func(context.Context) (func(), error)
	read  func() (string, error)
	clear func() error
	set   func(uintptr) error
}

var nativeWriter = clipboardWriter{
	open: func(ctx context.Context) (func(), error) {
		hwnd, err := ownerWindow()
		if err != nil {
			return nil, err
		}
		if err := open(ctx, hwnd); err != nil {
			destroyWindow.Call(hwnd)
			return nil, err
		}
		return func() { closeClipboard.Call(); destroyWindow.Call(hwnd) }, nil
	},
	read: readOpen,
	clear: func() error {
		if ok, _, err := emptyClipboard.Call(); ok == 0 {
			return err
		}
		return nil
	},
	set: func(h uintptr) error {
		if ok, _, err := setData.Call(cfUnicodeText, h); ok == 0 {
			return err
		}
		return nil
	},
}

func replaceText(ctx context.Context, expected *string, text string, w clipboardWriter) error {
	committing := make(chan struct{})
	_, err := onThread(ctx, func() (string, error) {
		h, err := allocText(text)
		if err != nil {
			return "", err
		}
		defer func() {
			if h != 0 {
				globalFree.Call(h)
			}
		}()
		release, err := w.open(ctx)
		if err != nil {
			return "", err
		}
		defer release()
		if expected != nil {
			current, err := w.read()
			if err == nil {
				current, err = normalize(current)
			}
			// ErrNonText wraps ErrNoText. Only exact absence counts as empty.
			if err != nil && err != ErrNoText {
				return "", err
			}
			if current != *expected {
				return "", ErrChanged
			}
		}
		// Publish the commit boundary before the last cancellation check.
		close(committing)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		// Once emptied, finish the transfer even if ctx expires.
		if err := w.clear(); err != nil {
			return "", fmt.Errorf("%w: %w", ErrClear, err)
		}
		if err := w.set(h); err != nil {
			return "", fmt.Errorf("%w: %w", ErrAfterClear, err)
		}
		h = 0 // Windows owns the allocation now.
		return "", nil
	})
	if err != nil && err == ctx.Err() {
		select {
		case <-committing:
			return fmt.Errorf("%w: %w", ErrCommitUnknown, err)
		default:
		}
	}
	return err
}
