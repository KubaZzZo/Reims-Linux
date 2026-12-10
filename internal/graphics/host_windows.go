//go:build windows

package graphics

import (
	"context"
	"fmt"
	"syscall"
	"unsafe"
)

var setupAPI = syscall.NewLazyDLL("setupapi.dll")
var getClassDevices = setupAPI.NewProc("SetupDiGetClassDevsW")
var enumDeviceInfo = setupAPI.NewProc("SetupDiEnumDeviceInfo")
var getDeviceProperty = setupAPI.NewProc("SetupDiGetDeviceRegistryPropertyW")
var getDeviceInstanceID = setupAPI.NewProc("SetupDiGetDeviceInstanceIdW")
var openDeviceRegistry = setupAPI.NewProc("SetupDiOpenDevRegKey")
var destroyDeviceInfo = setupAPI.NewProc("SetupDiDestroyDeviceInfoList")
var getNodeStatus = syscall.NewLazyDLL("cfgmgr32.dll").NewProc("CM_Get_DevNode_Status")

// GUID_DEVCLASS_DISPLAY includes present render-only hybrid adapters. Desktop
// attachment (EnumDisplayDevices ACTIVE) must not decide renderer eligibility.
var displayClass = syscall.GUID{Data1: 0x4d36e968, Data2: 0xe325, Data3: 0x11ce, Data4: [8]byte{0xbf, 0xc1, 0x08, 0x00, 0x2b, 0xe1, 0x03, 0x18}}

type deviceInfo struct {
	Size     uint32
	Class    syscall.GUID
	Instance uint32
	Reserved uintptr
}

func deviceProperty(set uintptr, info *deviceInfo, property uint32) string {
	// Fixed 16 KiB UTF-16 bound, including REG_MULTI_SZ hardware IDs. Only
	// the first ID is used; oversize/missing values remain unknown.
	var value [8192]uint16
	var kind, required uint32
	ok, _, _ := getDeviceProperty.Call(set, uintptr(unsafe.Pointer(info)), uintptr(property), uintptr(unsafe.Pointer(&kind)), uintptr(unsafe.Pointer(&value[0])), uintptr(len(value)*2), uintptr(unsafe.Pointer(&required)))
	if ok == 0 || (kind != syscall.REG_SZ && kind != syscall.REG_MULTI_SZ) || required > uint32(len(value)*2) {
		return ""
	}
	return syscall.UTF16ToString(value[:])
}

// Read only the device's installed software key. No GPU preferences or other
// registry policy are changed, and missing/inaccessible values stay unknown.
func driverVersion(set uintptr, info *deviceInfo) string {
	key, _, _ := openDeviceRegistry.Call(set, uintptr(unsafe.Pointer(info)), 1, 0, 2, syscall.KEY_QUERY_VALUE)
	if key == ^uintptr(0) {
		return ""
	}
	h := syscall.Handle(key)
	defer syscall.RegCloseKey(h)
	name, _ := syscall.UTF16PtrFromString("DriverVersion")
	var kind uint32
	var value [256]uint16
	size := uint32(len(value) * 2)
	if syscall.RegQueryValueEx(h, name, nil, &kind, (*byte)(unsafe.Pointer(&value[0])), &size) != nil || kind != syscall.REG_SZ || size%2 != 0 || size > uint32(len(value)*2) {
		return ""
	}
	return syscall.UTF16ToString(value[:size/2])
}

func Detect(ctx context.Context) Host {
	h := Host{Source: "SetupAPI-present-display-class+ConfigManager+read-only-driver-registry"}
	if err := ctx.Err(); err != nil {
		h.Error = err.Error()
		return h
	}
	// DIGCF_PRESENT excludes disconnected/phantom hardware. DN_STARTED and
	// problem=0 exclude disabled/failed devices while allowing hybrid dGPUs
	// with no attached display to remain eligible.
	set, _, err := getClassDevices.Call(uintptr(unsafe.Pointer(&displayClass)), 0, 0, 2)
	if set == ^uintptr(0) {
		h.Error = fmt.Sprintf("SetupDiGetClassDevsW: %v", err)
		return h
	}
	defer destroyDeviceInfo.Call(set)
	var raw []RawAdapter
	for i := uint32(0); i <= 64; i++ {
		if err := ctx.Err(); err != nil {
			h.Error = err.Error()
			return h
		}
		info := deviceInfo{}
		info.Size = uint32(unsafe.Sizeof(info))
		ok, _, enumErr := enumDeviceInfo.Call(set, uintptr(i), uintptr(unsafe.Pointer(&info)))
		if ok == 0 {
			if enumErr != syscall.Errno(259) { // ERROR_NO_MORE_ITEMS
				h.Error = fmt.Sprintf("SetupDiEnumDeviceInfo: %v", enumErr)
				return h
			}
			var err error
			h.Adapters, err = Inventory(raw)
			if err != nil {
				h.Error = err.Error()
			}
			return h
		}
		if i == 64 {
			h.Error = "display adapter enumeration exceeded 64 entries"
			return h
		}
		var status, problem uint32
		result, _, _ := getNodeStatus.Call(uintptr(unsafe.Pointer(&status)), uintptr(unsafe.Pointer(&problem)), uintptr(info.Instance), 0)
		started := result == 0 && problem == 0 && status&8 != 0 // DN_STARTED
		var instance [1024]uint16
		getDeviceInstanceID.Call(set, uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Pointer(&instance[0])), uintptr(len(instance)), 0)
		description := deviceProperty(set, &info, 12) // SPDRP_FRIENDLYNAME
		if description == "" {
			description = deviceProperty(set, &info, 0)
		}
		raw = append(raw, RawAdapter{Name: syscall.UTF16ToString(instance[:]), Description: description, HardwareID: deviceProperty(set, &info, 1), DriverVersion: driverVersion(set, &info), Active: started})
	}
	return h
}
