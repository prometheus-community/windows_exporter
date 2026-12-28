// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package smb_test

import (
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/collector/smb"
	"github.com/prometheus-community/windows_exporter/internal/pdh/pdhtest"
	"github.com/prometheus-community/windows_exporter/internal/testfixture"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

func BenchmarkCollector(b *testing.B) {
	testutils.FuncBenchmarkCollector(b, smb.Name, smb.NewWithFlags)
}

func TestCollector(t *testing.T) {
	metrics := testutils.TestCollector(t, smb.New, nil)
	if testutils.RequireFixtureMetric(t, metrics, smb.Name, "windows_smb_server_shares_received_bytes_total", prometheus.Labels{"share": `\\*\CIShare`}) == nil {
		return
	}

	for _, name := range []string{
		"windows_smb_server_shares_open_files",
		"windows_smb_server_shares_tree_connects",
	} {
		require.Contains(t, metrics, name)
		require.Equal(t, dto.MetricType_GAUGE, metrics[name].GetType(), name)
	}
}

// TestCollectorFixture checks the metrics of data recorded on a real host.
// To record it again, set WINDOWS_EXPORTER_UPDATE_FIXTURES=1 and run this
// test on Windows. The host needs a share named "Fixture". Read and write files
// on it from another host while the test runs, because Windows does not count
// earlier traffic.
func TestCollectorFixture(t *testing.T) {
	testfixture.Run(t, "testdata/fixture.json", func(t *testing.T) {
		t.Helper()

		families := testutils.TestCollector(t, smb.New, nil)
		testutils.RequireGolden(t, families, "testdata/metrics.prom")
	}, testfixture.PDH(pdhtest.KeepInstances(`\\*\Fixture`, `\\*\IPC$`, "_Total")))
}
