// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package lazyproc_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/headers/cfgmgr32"
	"github.com/prometheus-community/windows_exporter/internal/headers/dhcpsapi"
	"github.com/prometheus-community/windows_exporter/internal/headers/gdi32"
	"github.com/prometheus-community/windows_exporter/internal/headers/hcn"
	"github.com/prometheus-community/windows_exporter/internal/headers/hcs"
	"github.com/prometheus-community/windows_exporter/internal/headers/iphlpapi"
	"github.com/prometheus-community/windows_exporter/internal/headers/kernel32"
	"github.com/prometheus-community/windows_exporter/internal/headers/nsi"
	"github.com/prometheus-community/windows_exporter/internal/headers/ntdll"
	"github.com/prometheus-community/windows_exporter/internal/headers/psapi"
	"github.com/prometheus-community/windows_exporter/internal/headers/slc"
	"github.com/prometheus-community/windows_exporter/internal/headers/sysinfoapi"
	"github.com/prometheus-community/windows_exporter/internal/headers/w32time"
	"github.com/prometheus-community/windows_exporter/internal/headers/winspool"
	"github.com/prometheus-community/windows_exporter/internal/headers/wtsapi32"
	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// TestBindingsLoad checks the export names of every binding package against
// the DLLs of this host. A DLL that belongs to an optional Windows feature
// skips its binding when the DLL is not installed.
func TestBindingsLoad(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		load func() error
		// optionalDLL is set for DLLs of optional Windows features.
		optionalDLL string
	}{
		{name: "cfgmgr32", load: cfgmgr32.Load},
		{name: "dhcpsapi", load: dhcpsapi.Load, optionalDLL: "dhcpsapi.dll"},
		{name: "gdi32", load: gdi32.Load},
		{name: "hcn", load: hcn.Load, optionalDLL: "vmcompute.dll"},
		{name: "hcs", load: hcs.Load, optionalDLL: "computecore.dll"},
		{name: "iphlpapi", load: iphlpapi.Load},
		{name: "kernel32", load: kernel32.Load},
		{name: "nsi", load: nsi.Load},
		{name: "ntdll", load: ntdll.Load},
		{name: "psapi", load: psapi.Load},
		{name: "slc", load: slc.Load},
		{name: "sysinfoapi", load: sysinfoapi.Load},
		{name: "w32time", load: w32time.Load},
		{name: "w32time ntp peers", load: w32time.LoadNTPPeers},
		{name: "w32time configuration", load: w32time.LoadConfiguration},
		{name: "winspool", load: winspool.Load},
		{name: "wtsapi32", load: wtsapi32.Load},
		{name: "pdh", load: pdh.Load},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.optionalDLL != "" {
				systemDirectory, err := windows.GetSystemDirectory()
				require.NoError(t, err)

				if _, err := os.Stat(filepath.Join(systemDirectory, tc.optionalDLL)); err != nil {
					t.Skipf("%s is not installed: %v", tc.optionalDLL, err)
				}
			}

			require.NoError(t, tc.load())
		})
	}
}
