// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package cpu_test

import (
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/collector/cpu"
	"github.com/prometheus-community/windows_exporter/internal/pdh/pdhtest"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
)

func BenchmarkCollector(b *testing.B) {
	testutils.FuncBenchmarkCollector(b, cpu.Name, cpu.NewWithFlags)
}

func TestCollector(t *testing.T) {
	testutils.TestCollector(t, cpu.New, nil)
}

// TestCollectorFixture checks the metrics of counter data recorded on a real
// host. To record it again, set WINDOWS_EXPORTER_UPDATE_FIXTURES=1 and run
// this test on Windows.
func TestCollectorFixture(t *testing.T) {
	pdhtest.Use(t, "testdata/processor_information.json", pdhtest.KeepInstances("0,0", "0,1", "0,_Total", "_Total"))

	families := testutils.TestCollector(t, cpu.New, nil)
	testutils.RequireGolden(t, families, "testdata/metrics.prom")
}
