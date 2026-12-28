// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package adcs_test

import (
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/collector/adcs"
	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/prometheus-community/windows_exporter/internal/pdh/pdhtest"
	"github.com/prometheus-community/windows_exporter/internal/testfixture"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
	"github.com/stretchr/testify/require"
)

func BenchmarkCollector(b *testing.B) {
	testutils.FuncBenchmarkCollector(b, adcs.Name, adcs.NewWithFlags)
}

func TestCollector(t *testing.T) {
	testutils.TestCollector(t, adcs.New, nil)
}

// TestCollectorFixture checks the metrics of data recorded on a real host.
// To record it again, set WINDOWS_EXPORTER_UPDATE_FIXTURES=1 and run this
// test on Windows.
func TestCollectorFixture(t *testing.T) {
	testfixture.Run(t, "testdata", func(t *testing.T) {
		t.Helper()

		families := testutils.TestCollector(t, adcs.New, nil)
		testutils.RequireGolden(t, families)
	}, testfixture.PDH(pdhtest.KeepInstances("WebServer", "User", "_Total")))
}

// TestCollectorInstances checks that a standalone CA, whose only instance is _Total, has metrics,
// and that _Total is not published next to the templates of an enterprise CA.
//
//nolint:paralleltest // SetNativeAPI changes the PDH implementation of the process.
func TestCollectorInstances(t *testing.T) {
	// Without metrics, the test must fail instead of being skipped.
	t.Setenv("WINDOWS_EXPORTER_TEST_COLLECTORS", adcs.Name)

	for _, tc := range []struct {
		name  string
		items []pdhtest.Item
		want  map[string]float64
	}{
		{
			name:  "standalone CA",
			items: []pdhtest.Item{{Name: "_Total", First: 5}},
			want:  map[string]float64{"_Total": 5},
		},
		{
			name:  "enterprise CA",
			items: []pdhtest.Item{{Name: "_Total", First: 5}, {Name: "User", First: 2}, {Name: "WebServer", First: 3}},
			want:  map[string]float64{"User": 2, "WebServer": 3},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(pdh.SetNativeAPI(pdhtest.NewFake(certificationAuthority(tc.items))))

			families := testutils.TestCollector(t, adcs.New, nil)
			require.Len(t, families, 13)

			for name := range families {
				require.Len(t, testutils.MetricValuesByLabel(families, name, "cert_template"), len(tc.want), name)
			}

			require.Equal(t, tc.want, testutils.MetricValuesByLabel(families, "windows_adcs_requests_total", "cert_template"))
		})
	}
}

// certificationAuthority returns samples in which every counter has the same items.
func certificationAuthority(items []pdhtest.Item) *pdhtest.Data {
	object := pdhtest.Object{Name: "Certification Authority"}

	for name, counterType := range map[string]uint32{
		"Challenge Response processing time (ms)":                pdh.PERF_COUNTER_RAWCOUNT,
		"Challenge Responses/sec":                                pdh.PERF_COUNTER_COUNTER,
		"Failed Requests/sec":                                    pdh.PERF_COUNTER_COUNTER,
		"Issued Requests/sec":                                    pdh.PERF_COUNTER_COUNTER,
		"Pending Requests/sec":                                   pdh.PERF_COUNTER_COUNTER,
		"Request cryptographic signing time (ms)":                pdh.PERF_COUNTER_RAWCOUNT,
		"Request policy module processing time (ms)":             pdh.PERF_COUNTER_RAWCOUNT,
		"Request processing time (ms)":                           pdh.PERF_COUNTER_RAWCOUNT,
		"Requests/sec":                                           pdh.PERF_COUNTER_COUNTER,
		"Retrieval processing time (ms)":                         pdh.PERF_COUNTER_RAWCOUNT,
		"Retrievals/sec":                                         pdh.PERF_COUNTER_COUNTER,
		"Signed Certificate Timestamp List processing time (ms)": pdh.PERF_COUNTER_RAWCOUNT,
		"Signed Certificate Timestamp Lists/sec":                 pdh.PERF_COUNTER_COUNTER,
	} {
		object.Counters = append(object.Counters, pdhtest.Counter{
			Name: name, Instance: "*", Type: counterType, Raw: [][]pdhtest.Item{items, items, items},
		})
	}

	return &pdhtest.Data{Objects: []pdhtest.Object{object}}
}
