// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package msmq_test

import (
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/collector/msmq"
	"github.com/prometheus-community/windows_exporter/internal/testfixture"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
)

func BenchmarkCollector(b *testing.B) {
	// No context name required as Collector source is WMI
	testutils.FuncBenchmarkCollector(b, msmq.Name, msmq.NewWithFlags)
}

func TestCollector(t *testing.T) {
	testutils.TestCollector(t, msmq.New, nil)
}

// TestCollectorFixture checks the metrics of data recorded on a real host.
// To record it again, set WINDOWS_EXPORTER_UPDATE_FIXTURES=1 and run this
// test on Windows.
func TestCollectorFixture(t *testing.T) {
	testfixture.Run(t, "testdata/fixture.json", func(t *testing.T) {
		t.Helper()

		families := testutils.TestCollector(t, msmq.New, nil)
		testutils.RequireGolden(t, families, "testdata/metrics.prom")
	})
}
