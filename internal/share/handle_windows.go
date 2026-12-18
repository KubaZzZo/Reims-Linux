// Package share serves explicitly selected Windows folders over mutual TLS.
package share

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"
)

var (
	denied      = os.ErrPermission
	conflict    = errors.New("conflict")
	dirNotEmpty = fmt.Errorf("directory not empty: %w", conflict)
	ntdll       = syscall.NewLazyDLL("ntdll.dll")
	ntCreate    = ntdll.NewProc("NtCreateFile")
	ntSet       = ntdll.NewProc("NtSetInformationFile")
)

// Use the NT relative-open API, as os.Root allows following internal links.
// Never open a guest-supplied multi-component path or reopen by checked name.
type unicodeString struct {
	length, maximum uint16
	buffer          *uint16
}
type objectAttributes struct {
	length        uint32
	root          syscall.Handle
	name          *unicodeString
	attributes    uint32
	security, qos uintptr
}

const (
	fileOpen        = 1
	fileCreate      = 2
	directory       = 1
	synchronous     = 0x20
	openReparse     = 0x200000
	dontReparse     = 0x1000
	caseInsensitive = 0x40
	deleteAccess    = 0x10000
	readAttributes  = 0x80
	traverse        = 0x20
	shareRW         = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE
	staging         = ".reims-upload-"
)

func component(s string) bool {
	// Device names with extensions vary by Windows version. Reject the
	// reserved stem even when this host considers the full path local.
	stem, _, _ := strings.Cut(s, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		suffix := stem[3:]
		if utf8.RuneCountInString(suffix) == 1 && strings.Contains("0123456789¹²³", suffix) {
			return false
		}
	}
	return s != "" && s != "." && s != ".." && len(s) <= 1020 && utf8.ValidString(s) &&
		!strings.ContainsAny(s, "/\\:*?\"<>|") && !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, " ") &&
		!strings.HasPrefix(strings.ToLower(s), staging) && !strings.ContainsAny(s, "\ufffe\uffff") &&
		strings.IndexFunc(s, func(c rune) bool { return c < 32 }) < 0 && filepath.IsLocal(s)
}

func ntError(status uintptr) error {
	switch uint32(status) {
	case 0:
		return nil
	case 0xc0000034, 0xc000003a, 0xc000000f:
		return os.ErrNotExist
	case 0xc0000035:
		return os.ErrExist
	case 0xc0000101:
		return dirNotEmpty
	case 0xc0000043, 0xc0000103, 0xc00000ba:
		return conflict
	default:
		return denied
	}
}

func info(f *os.File) (syscall.ByHandleFileInformation, error) {
	var i syscall.ByHandleFileInformation
	err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &i)
	runtime.KeepAlive(f)
	if err != nil {
		return i, err
	}
	if i.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(i.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY == 0 && i.NumberOfLinks != 1) {
		return i, denied
	}
	return i, nil
}

// Empty name reopens the pinned directory for an independent enumeration.
// No FILE_SHARE_DELETE on directories: keep the entire chain pinned during I/O.
func child(parent *os.File, name string, access, disposition, options, sharing uint32) (*os.File, error) {
	if name != "" && !component(name) && !(disposition == fileCreate && strings.HasPrefix(name, staging) && component(strings.TrimPrefix(name, staging))) {
		return nil, denied
	}
	u, err := syscall.UTF16FromString(name)
	if err != nil || len(u) > 256 {
		return nil, denied
	}
	n := unicodeString{uint16(len(u)*2 - 2), uint16(len(u) * 2), &u[0]}
	attr := objectAttributes{root: syscall.Handle(parent.Fd()), name: &n, attributes: dontReparse | caseInsensitive}
	attr.length = uint32(unsafe.Sizeof(attr))
	var h syscall.Handle
	var iosb [2]uintptr
	status, _, _ := ntCreate.Call(uintptr(unsafe.Pointer(&h)), uintptr(access|syscall.SYNCHRONIZE),
		uintptr(unsafe.Pointer(&attr)), uintptr(unsafe.Pointer(&iosb)), 0, 0, uintptr(sharing),
		uintptr(disposition), uintptr(options|synchronous|openReparse), 0, 0)
	runtime.KeepAlive(parent)
	if err := ntError(status); err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), name)
	if _, err := info(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func setInfo(f *os.File, class uintptr, p unsafe.Pointer, size uintptr) error {
	var iosb [2]uintptr
	status, _, _ := ntSet.Call(f.Fd(), uintptr(unsafe.Pointer(&iosb)), uintptr(p), size, class)
	runtime.KeepAlive(f)
	return ntError(status)
}

func remove(f *os.File) error {
	flag := byte(1)
	// After a replacement or move, Windows can briefly count a pending
	// deletion as a child. Retry only the original pinned object. Never
	// reopen by name or remove any children to make a directory empty.
	for delay := time.Millisecond; ; delay *= 2 {
		err := setInfo(f, 13, unsafe.Pointer(&flag), 1) // FileDispositionInformation
		if err != dirNotEmpty || delay > 32*time.Millisecond {
			return err
		}
		time.Sleep(delay)
	}
}

// Rename the opened object to a single leaf under the pinned target directory.
// Replacing a directory entry never follows the target, even if it was swapped.
func rename(f, parent *os.File, name string, replace bool) error {
	u, err := syscall.UTF16FromString(name)
	if err != nil || len(u) > 256 || !component(name) {
		return denied
	}
	var dst struct {
		replace bool
		parent  syscall.Handle
		length  uint32
		name    [256]uint16
	}
	dst.replace = replace
	dst.parent = syscall.Handle(parent.Fd())
	dst.length = uint32(len(u)*2 - 2)
	copy(dst.name[:], u)
	err = setInfo(f, 10, unsafe.Pointer(&dst), unsafe.Sizeof(dst)) // FileRenameInformation
	runtime.KeepAlive(parent)
	return err
}
