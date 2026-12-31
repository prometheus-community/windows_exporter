// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package collector_test

import (
	"log/slog"
	"testing"
	"time"

	"github.com/prometheus-community/windows_exporter/internal/collector/cache"
	"github.com/prometheus-community/windows_exporter/internal/collector/memory"
	"github.com/prometheus-community/windows_exporter/internal/collector/system"
	"github.com/prometheus-community/windows_exporter/internal/collector/tcp"
	"github.com/prometheus-community/windows_exporter/internal/collector/udp"
	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/prometheus-community/windows_exporter/pkg/collector"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// emptyAPI returns no data for every counter while empty is true.
type emptyAPI struct {
	pdh.NativeAPI

	empty bool
}

func (a *emptyAPI) GetRawCounterArray(counter pdh.CounterHandle, bufferSize, itemCount *uint32, buffer *byte) uint32 {
	if a.empty {
		return pdh.NoData
	}

	return a.NativeAPI.GetRawCounterArray(counter, bufferSize, itemCount, buffer)
}

// TestMissingPerformanceData checks that collectors whose performance counter
// objects have data on every host fail without it.
//
//nolint:paralleltest // SetNativeAPI replaces the API of the whole process.
func TestMissingPerformanceData(t *testing.T) {
	for _, tc := range []struct {
		collector collector.Collector
		// kept is a metric that doesn't come from performance counters.
		kept string
	}{
		{collector: cache.New(nil)},
		{collector: memory.New(nil), kept: "windows_memory_physical_total_bytes"},
		{collector: system.New(nil), kept: "windows_system_boot_time_timestamp"},
		{collector: tcp.New(&tcp.Config{CollectorsEnabled: []string{"metrics"}})},
		{collector: udp.New(nil), kept: "windows_udp_dynamic_port_range_size"},
	} {
		name := tc.collector.GetName()

		t.Run(name, func(t *testing.T) {
			api := &emptyAPI{NativeAPI: pdh.DefaultNativeAPI()}
			t.Cleanup(pdh.SetNativeAPI(api))

			logger := slog.New(slog.DiscardHandler)
			collection := collector.New(collector.Map{name: tc.collector})

			require.NoError(t, collection.Build(t.Context(), logger))
			t.Cleanup(func() { require.NoError(t, collection.Close()) })

			handler, err := collection.NewHandler(time.Minute, logger, nil)
			require.NoError(t, err)

			registry := prometheus.NewRegistry()
			registry.MustRegister(handler)

			for _, empty := range []bool{false, true, false} {
				api.empty = empty

				families, err := registry.Gather()
				require.NoError(t, err)

				metrics := map[string]float64{}
				for _, family := range families {
					metrics[family.GetName()] = family.GetMetric()[0].GetGauge().GetValue()
				}

				if empty {
					require.Zero(t, metrics["windows_exporter_collector_success"])
				} else {
					require.InDelta(t, 1, metrics["windows_exporter_collector_success"], 0)
				}

				if tc.kept != "" {
					require.Contains(t, metrics, tc.kept)
				}
			}
		})
	}
}
