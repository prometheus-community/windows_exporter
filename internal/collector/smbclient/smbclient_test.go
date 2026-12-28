// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package smbclient_test

import (
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/collector/smbclient"
	"github.com/prometheus-community/windows_exporter/internal/testfixture"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
	"github.com/prometheus/client_golang/prometheus"
)

func BenchmarkCollector(b *testing.B) {
	testutils.FuncBenchmarkCollector(b, smbclient.Name, smbclient.NewWithFlags)
}

func TestCollector(t *testing.T) {
	metrics := testutils.TestCollector(t, smbclient.New, nil)
	testutils.RequireFixtureMetric(t, metrics, smbclient.Name, "windows_smbclient_data_queue_seconds_total", prometheus.Labels{"share": "CIShare"})
}

// TestCollectorFixture checks the metrics of data recorded on a real host.
// To record it again, set WINDOWS_EXPORTER_UPDATE_FIXTURES=1 and run this
// test on Windows. Read and write files on a share of another host while the
// test runs, because Windows does not count earlier traffic. The recording has
// every share the host is connected to, so disconnect the others first.
func TestCollectorFixture(t *testing.T) {
	testfixture.Run(t, "testdata/fixture.json", func(t *testing.T) {
		t.Helper()

		families := testutils.TestCollector(t, smbclient.New, nil)
		testutils.RequireGolden(t, families, "testdata/metrics.prom")
	})
}
