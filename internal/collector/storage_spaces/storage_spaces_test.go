// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package storage_spaces_test

import (
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/collector/storage_spaces"
	"github.com/prometheus-community/windows_exporter/internal/testfixture"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func BenchmarkCollector(b *testing.B) {
	testutils.FuncBenchmarkCollector(b, storage_spaces.Name, storage_spaces.NewWithFlags)
}

func TestCollector(t *testing.T) {
	metrics := testutils.TestCollector(t, storage_spaces.New, nil)

	pool := prometheus.Labels{"pool": "GitHubActions"}
	virtualDisk := prometheus.Labels{"virtual_disk": "CIVirtualDisk"}

	testutils.RequireFixtureMetric(t, metrics, storage_spaces.Name, "windows_storage_spaces_pool_info", prometheus.Labels{"pool": "GitHubActions", "primordial": "false"})
	testutils.RequireFixtureMetric(t, metrics, storage_spaces.Name, "windows_storage_spaces_virtual_disk_info", virtualDisk)

	for _, tc := range []struct {
		metric string
		labels prometheus.Labels
	}{
		{"windows_storage_spaces_pool_health_status", pool},
		{"windows_storage_spaces_virtual_disk_health_status", virtualDisk},
	} {
		if metric := testutils.RequireFixtureMetric(t, metrics, storage_spaces.Name, tc.metric, tc.labels); metric != nil {
			require.InDelta(t, 0, metric.GetGauge().GetValue(), 0, "%s: expected healthy", tc.metric)
		}
	}

	// OK (2) is the operational status of a healthy virtual disk.
	if metric := testutils.RequireFixtureMetric(t, metrics, storage_spaces.Name, "windows_storage_spaces_virtual_disk_operational_status", prometheus.Labels{"virtual_disk": "CIVirtualDisk", "status": "2"}); metric != nil {
		require.InDelta(t, 1, metric.GetGauge().GetValue(), 0)
	}

	// The fixture pool consists of two 10 GiB disks.
	if metric := testutils.RequireFixtureMetric(t, metrics, storage_spaces.Name, "windows_storage_spaces_pool_size_bytes", pool); metric != nil {
		require.Greater(t, metric.GetGauge().GetValue(), float64(10<<30))
	}

	// Storage Spaces rounds the requested 1 GiB up to whole slabs per column.
	if metric := testutils.RequireFixtureMetric(t, metrics, storage_spaces.Name, "windows_storage_spaces_virtual_disk_size_bytes", virtualDisk); metric != nil {
		require.GreaterOrEqual(t, metric.GetGauge().GetValue(), float64(1<<30))
	}

	if metric := testutils.RequireFixtureMetric(t, metrics, storage_spaces.Name, "windows_storage_spaces_virtual_disk_storage_efficiency_ratio", virtualDisk); metric != nil {
		value := metric.GetGauge().GetValue()
		require.Greater(t, value, 0.0)
		require.LessOrEqual(t, value, 1.0)
	}

	// Every pool, including the built-in primordial pool, must carry a boolean primordial label.
	for _, metric := range metrics["windows_storage_spaces_pool_info"].GetMetric() {
		var primordial []string

		for _, label := range metric.GetLabel() {
			if label.GetName() == "primordial" {
				primordial = append(primordial, label.GetValue())
			}
		}

		require.Len(t, primordial, 1, "pool info metric %s", metric)
		require.Contains(t, []string{"true", "false"}, primordial[0], "pool info metric %s", metric)
	}
}

// TestCollectorFixture checks the metrics of data recorded on a real host.
// To record it again, set WINDOWS_EXPORTER_UPDATE_FIXTURES=1 and run this
// test on a host with a storage pool and a virtual disk.
//
// windows11-degraded is a pool like the one of the CI fixture, with a third
// disk and the two-way mirror CIMirror. It was recorded after one of the three
// disks was detached, so both virtual disks report two operational status
// values.
func TestCollectorFixture(t *testing.T) {
	testfixture.Run(t, "testdata", func(t *testing.T) {
		t.Helper()

		families := testutils.TestCollector(t, storage_spaces.New, nil)
		testutils.RequireGolden(t, families)
	})
}
