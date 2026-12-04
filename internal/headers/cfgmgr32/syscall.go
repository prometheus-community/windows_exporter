// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

package cfgmgr32

import (
	"errors"
	"fmt"
	"unsafe"

	"github.com/prometheus-community/windows_exporter/internal/headers/lazyproc"
	"github.com/prometheus-community/windows_exporter/internal/headers/win32"
	"golang.org/x/sys/windows"
)

//nolint:gochecknoglobals
var (
	cfgmgr32 = windows.NewLazySystemDLL("cfgmgr32.dll")

	procCMGetDeviceIDListW    = cfgmgr32.NewProc("CM_Get_Device_ID_ListW")
	procCMGetDeviceIDListSize = cfgmgr32.NewProc("CM_Get_Device_ID_List_SizeW")
	procCMGetDevNodePropertyW = cfgmgr32.NewProc("CM_Get_DevNode_PropertyW")
	procCMLocateDevNodeW      = cfgmgr32.NewProc("CM_Locate_DevNodeW")

	load = lazyproc.Once(cfgmgr32, procCMGetDeviceIDListW, procCMGetDeviceIDListSize, procCMGetDevNodePropertyW, procCMLocateDevNodeW)
)

var (
	// ErrEmptyBuffer is returned if a function is called with an empty buffer.
	ErrEmptyBuffer = errors.New("buffer is empty")
	// ErrInvalidDeviceID is returned if a device instance ID is empty or not NUL-terminated.
	ErrInvalidDeviceID = errors.New("device instance ID is empty or not NUL-terminated")
)

// Load checks that cfgmgr32.dll exports every function of this package. Call
// it in Build: a missing export panics on the first call otherwise.
func Load() error { return load() }

func CMGetDeviceIDListSize(filter *win32.LPWSTR, size *uint32) error {
	ret, _, _ := procCMGetDeviceIDListSize.Call(
		uintptr(unsafe.Pointer(size)),
		filter.Pointer(),
		uintptr(CM_GETIDLIST_FILTER_PRESENT|CM_GETIDLIST_FILTER_ENUMERATOR),
	)

	if ret != CR_SUCCESS {
		return fmt.Errorf("CMGetDeviceIDListSize failed: 0x%02X", ret)
	}

	return nil
}

func CMGetDeviceIDList(filter *win32.LPWSTR, buf []uint16) error {
	if len(buf) == 0 {
		return ErrEmptyBuffer
	}

	ret, _, _ := procCMGetDeviceIDListW.Call(
		filter.Pointer(),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(CM_GETIDLIST_FILTER_PRESENT|CM_GETIDLIST_FILTER_ENUMERATOR),
	)

	if ret != CR_SUCCESS {
		return fmt.Errorf("CMGetDeviceIDList failed: 0x%02X", ret)
	}

	return nil
}

// CMLocateDevNode stores the DEVINST (a DWORD) of the device node in devInst.
// deviceID must be a NUL-terminated UTF-16 string.
func CMLocateDevNode(devInst *uint32, deviceID []uint16) error {
	if len(deviceID) == 0 || deviceID[len(deviceID)-1] != 0 {
		return ErrInvalidDeviceID
	}

	ret, _, _ := procCMLocateDevNodeW.Call(
		uintptr(unsafe.Pointer(devInst)),
		uintptr(unsafe.Pointer(&deviceID[0])),
		0,
	)

	if ret != CR_SUCCESS {
		return fmt.Errorf("CMLocateDevNode failed: 0x%02X", ret)
	}

	return nil
}

func CMGetDevNodeProperty(devInst uint32, propKey *DEVPROPKEY, propType *uint32, buf unsafe.Pointer, bufLen *uint32) error {
	ret, _, _ := procCMGetDevNodePropertyW.Call(
		uintptr(devInst),
		uintptr(unsafe.Pointer(propKey)),
		uintptr(unsafe.Pointer(propType)),
		uintptr(buf),
		uintptr(unsafe.Pointer(bufLen)),
		0,
	)

	if ret != CR_SUCCESS {
		return fmt.Errorf("CMGetDevNodeProperty failed: 0x%02X", ret)
	}

	return nil
}
