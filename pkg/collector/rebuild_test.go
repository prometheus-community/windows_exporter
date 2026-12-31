// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package collector_test

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/alecthomas/kingpin/v2"
	"github.com/prometheus-community/windows_exporter/internal/collector/update"
	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/prometheus-community/windows_exporter/pkg/collector"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// queryCounter counts the open PDH queries.
type queryCounter struct {
	pdh.NativeAPI

	open map[pdh.QueryHandle]struct{}
}

func (a *queryCounter) OpenQuery(query *pdh.QueryHandle) uint32 {
	ret := a.NativeAPI.OpenQuery(query)
	if ret == pdh.ErrorSuccess {
		a.open[*query] = struct{}{}
	}

	return ret
}

func (a *queryCounter) CloseQuery(query pdh.QueryHandle) uint32 {
	delete(a.open, query)

	return a.NativeAPI.CloseQuery(query)
}

// TestRebuild builds every collector twice. The second Build must release the
// PDH queries of the first one, and must succeed and collect like the first one.
//
//nolint:paralleltest // SetNativeAPI replaces the API of the whole process.
func TestRebuild(t *testing.T) {
	for _, name := range collector.Available() {
		t.Run(name, func(t *testing.T) {
			if name == update.Name {
				t.Skip("the update worker finishes a running Windows Update search before it exits")
			}

			api := &queryCounter{NativeAPI: pdh.DefaultNativeAPI(), open: map[pdh.QueryHandle]struct{}{}}
			t.Cleanup(pdh.SetNativeAPI(api))

			app := kingpin.New("windows_exporter", "").UsageWriter(io.Discard)
			c := collector.BuildersWithFlags[name](app)

			_, err := app.Parse(nil)
			require.NoError(t, err)

			logger := slog.New(slog.DiscardHandler)
			collection := collector.New(collector.Map{name: c})

			// Collectors of roles that this host doesn't have fail to build both times.
			firstErr := collection.Build(t.Context(), logger)
			firstSuccess := gatherSuccess(t, collection)
			queries := len(api.open)

			secondErr := collection.Build(t.Context(), logger)

			require.Equal(t, firstErr == nil, secondErr == nil, "first: %v, second: %v", firstErr, secondErr)
			require.Len(t, api.open, queries)
			require.InDelta(t, firstSuccess, gatherSuccess(t, collection), 0)

			require.NoError(t, collection.Close())
			require.Empty(t, api.open)
		})
	}
}

func gatherSuccess(t *testing.T, collection *collector.Collection) float64 {
	t.Helper()

	handler, err := collection.NewHandler(time.Minute, slog.New(slog.DiscardHandler), nil)
	require.NoError(t, err)

	registry := prometheus.NewRegistry()
	registry.MustRegister(handler)

	families, err := registry.Gather()
	require.NoError(t, err)

	for _, family := range families {
		if family.GetName() == "windows_exporter_collector_success" {
			return family.GetMetric()[0].GetGauge().GetValue()
		}
	}

	require.Fail(t, "windows_exporter_collector_success is missing")

	return 0
}
