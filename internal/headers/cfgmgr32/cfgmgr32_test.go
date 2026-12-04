// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package cfgmgr32_test

import (
	"strings"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/headers/cfgmgr32"
	"github.com/prometheus-community/windows_exporter/internal/headers/gdi32"
	"github.com/prometheus-community/windows_exporter/internal/headers/win32"
	"github.com/stretchr/testify/require"
)

func TestGetDevicesInstanceIDs(t *testing.T) {
	t.Parallel()

	gpus, err := gdi32.GetGPUDevices()
	require.NoError(t, err)

	var tested bool

	for _, gpu := range gpus {
		// Only test physical render adapters, which are enumerated on the PCI bus.
		// Microsoft adapters (VEN_1414), like the Microsoft Basic Render Driver, are virtual
		// and not always flagged as software device.
		if gpu.IsSoftwareDevice() ||
			strings.HasPrefix(gpu.DeviceID, `PCI\VEN_1414&`) ||
			gpu.AdapterType&gdi32.D3DKMT_ADAPTERTYPE_RENDER_SUPPORTED == 0 ||
			gpu.AdapterType&gdi32.D3DKMT_ADAPTERTYPE_PARAVIRTUALIZED != 0 {
			continue
		}

		devices, err := cfgmgr32.GetDevicesInstanceIDs(gpu.DeviceID)
		require.NoError(t, err)
		require.NotEmpty(t, devices)

		var found bool

		for _, device := range devices {
			require.NotEmpty(t, device.InstanceID)

			if device.BusNumber == gpu.BusNumber && device.DeviceNumber == gpu.DeviceNumber && device.FunctionNumber == gpu.FunctionNumber {
				found = true
			}
		}

		require.True(t, found, "no device instance matches the PCI address of %s", gpu.DeviceID)

		tested = true
	}

	if !tested {
		t.Skip("no hardware GPU found")
	}
}

// Paravirtualized adapters, e.g. NVIDIA GRID vGPU, may not report a physical device ID.
// The PnP device ID of such adapters doesn't match any device and must not panic.
func TestGetDevicesInstanceIDsNoMatch(t *testing.T) {
	t.Parallel()

	const deviceID = `PCI\VEN_0000&DEV_0000&SUBSYS_00000000&REV_00`

	var listSize uint32

	err := cfgmgr32.CMGetDeviceIDListSize(win32.NewLPWSTR(deviceID), &listSize)
	t.Logf("CM_Get_Device_ID_List_SizeW: size=%d err=%v", listSize, err)

	require.NotPanics(t, func() {
		devices, err := cfgmgr32.GetDevicesInstanceIDs(deviceID)
		require.Empty(t, devices)

		if err != nil {
			t.Logf("GetDevicesInstanceIDs: %v", err)
		}
	})
}

func TestInvalidArguments(t *testing.T) {
	t.Parallel()

	require.ErrorIs(t, cfgmgr32.CMGetDeviceIDList(win32.NewLPWSTR(`PCI\VEN_0000`), nil), cfgmgr32.ErrEmptyBuffer)

	var devInst uint32

	require.ErrorIs(t, cfgmgr32.CMLocateDevNode(&devInst, nil), cfgmgr32.ErrInvalidDeviceID)
	require.ErrorIs(t, cfgmgr32.CMLocateDevNode(&devInst, []uint16{'P', 'C', 'I'}), cfgmgr32.ErrInvalidDeviceID)
}
