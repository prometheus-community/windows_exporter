// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package diskdrive_test

import (
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/prometheus-community/windows_exporter/internal/collector/diskdrive"
	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/internal/mi/mitest"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func BenchmarkCollector(b *testing.B) {
	testutils.FuncBenchmarkCollector(b, diskdrive.Name, diskdrive.NewWithFlags)
}

func TestCollector(t *testing.T) {
	testutils.TestCollector(t, diskdrive.New, nil)
}

// A WMI failure during Build must not disable the collector until restart, so
// Build must not query WMI. The uninitialized session fails every query.
func TestBuildDoesNotQueryWMI(t *testing.T) {
	c := diskdrive.New(nil)

	t.Cleanup(func() { require.NoError(t, c.Close()) })

	require.NoError(t, c.Build(slog.New(slog.DiscardHandler), &mi.Session{}))
	require.ErrorIs(t, c.Collect(make(chan prometheus.Metric, 64), time.Second), mi.ErrNotInitialized)
}

// TestStatus checks that a drive has the status series set that names the
// state it reports, for every value that Win32_DiskDrive documents for its
// Status property. The drives are replayed: no host has one drive per state.
func TestStatus(t *testing.T) {
	// The device and the status that Windows reports for it.
	drives := map[string]string{
		"PHYSICALDRIVE0":  "OK",
		"PHYSICALDRIVE1":  "Error",
		"PHYSICALDRIVE2":  "Degraded",
		"PHYSICALDRIVE3":  "Unknown",
		"PHYSICALDRIVE4":  "Pred Fail",
		"PHYSICALDRIVE5":  "Starting",
		"PHYSICALDRIVE6":  "Stopping",
		"PHYSICALDRIVE7":  "Service",
		"PHYSICALDRIVE8":  "Stressed",
		"PHYSICALDRIVE9":  "NonRecover",
		"PHYSICALDRIVE10": "No Contact",
		"PHYSICALDRIVE11": "Lost Comm",
	}

	rows := make([]json.RawMessage, 0, len(drives))

	for device, status := range drives {
		row, err := json.Marshal(map[string]any{
			"DeviceID":     `\\.\` + device,
			"Model":        "Test Disk",
			"Caption":      "Test Disk",
			"Partitions":   1,
			"Size":         1000204886016,
			"Status":       status,
			"Availability": 0,
		})
		require.NoError(t, err)

		rows = append(rows, row)
	}

	t.Cleanup(mi.SetQueryHook(mitest.NewReplay(&mitest.Data{Queries: []mitest.Query{{
		Namespace: "root/CIMv2",
		Query:     "SELECT DeviceID, Model, Caption, Partitions, Size, Status, Availability FROM WIN32_DiskDrive",
		// TestCollector collects twice.
		Results: []mitest.Result{{Rows: rows}, {Rows: rows}},
	}}})))

	families := testutils.TestCollector(t, diskdrive.New, nil)

	// The status whose series is 1, by device.
	current := make(map[string]string, len(drives))

	for _, metric := range families["windows_diskdrive_status"].GetMetric() {
		if metric.GetGauge().GetValue() == 0 {
			continue
		}

		var device, status string

		for _, label := range metric.GetLabel() {
			switch label.GetName() {
			case "device_id":
				device = label.GetValue()
			case "status":
				status = label.GetValue()
			}
		}

		require.NotContains(t, current, device, "more than one status is set for %s", device)

		current[device] = status
	}

	require.Equal(t, drives, current)
}
