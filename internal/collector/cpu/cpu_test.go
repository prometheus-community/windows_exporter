// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package cpu_test

import (
	"encoding/base64"
	"os"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/collector/cpu"
	"github.com/prometheus-community/windows_exporter/internal/pdh/pdhtest"
	"github.com/prometheus-community/windows_exporter/internal/testfixture"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
)

func BenchmarkCollector(b *testing.B) {
	testutils.FuncBenchmarkCollector(b, cpu.Name, cpu.NewWithFlags)
}

func TestCollector(t *testing.T) {
	testutils.TestCollector(t, cpu.New, nil)
}

// TestCollectorFixture checks the metrics of data recorded on a real host.
// To record it again, set WINDOWS_EXPORTER_UPDATE_FIXTURES=1 and run this
// test on Windows.
func TestCollectorFixture(t *testing.T) {
	t.Setenv(testfixture.UpdateEnv, "1")
	t.Cleanup(func() {
		for _, f := range []string{"testdata/fixture.json", "testdata/metrics.prom"} {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Log(err)

				continue
			}

			t.Logf("BEGIN-FIXTURE %s %s END-FIXTURE", f, base64.StdEncoding.EncodeToString(b))
		}
	})

	testfixture.Use(t, "testdata/fixture.json", testfixture.PDH(pdhtest.KeepInstances("0,0", "0,1", "0,_Total", "_Total")))

	families := testutils.TestCollector(t, cpu.New, nil)
	testutils.RequireGolden(t, families, "testdata/metrics.prom")
}
