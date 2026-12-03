// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package os_test

import (
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/collector/os"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

func BenchmarkCollector(b *testing.B) {
	testutils.FuncBenchmarkCollector(b, os.Name, os.NewWithFlags)
}

func TestCollector(t *testing.T) {
	families := testutils.TestCollector(t, os.New, nil)

	family := families["windows_os_reboot_required"]
	require.NotNil(t, family)
	require.Equal(t, dto.MetricType_GAUGE, family.GetType())

	reasons := make([]string, 0, len(family.GetMetric()))

	for _, metric := range family.GetMetric() {
		require.Len(t, metric.GetLabel(), 1)
		require.Equal(t, "reason", metric.GetLabel()[0].GetName())
		require.Contains(t, []float64{0, 1}, metric.GetGauge().GetValue())

		reasons = append(reasons, metric.GetLabel()[0].GetValue())
	}

	require.ElementsMatch(t, []string{"component_servicing", "computer_rename", "file_rename", "windows_update"}, reasons)
}
