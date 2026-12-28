// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package performancecounter_test

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/prometheus-community/windows_exporter/internal/collector/performancecounter"
	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/prometheus-community/windows_exporter/internal/pdh/pdhtest"
	"github.com/prometheus-community/windows_exporter/pkg/collector"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/expfmt"
	"github.com/stretchr/testify/require"
)

// An object that Windows doesn't provide must not hide the other objects. The
// test scrapes through the collection, which skips a collector whose Build fails.
//
//nolint:paralleltest // SetNativeAPI changes the PDH implementation of the process.
func TestUnavailableObjectKeepsOtherObjects(t *testing.T) {
	sample := []pdhtest.Item{{Name: "", First: 1024}}

	t.Cleanup(pdh.SetNativeAPI(pdhtest.NewFake(&pdhtest.Data{Objects: []pdhtest.Object{{
		Name: "Memory",
		Counters: []pdhtest.Counter{{
			Name:     "Available Bytes",
			Instance: pdh.InstanceEmpty,
			Type:     pdh.PERF_COUNTER_LARGE_RAWCOUNT,
			Raw:      [][]pdhtest.Item{sample, sample, sample},
		}},
	}}})))

	memory := func() performancecounter.Object {
		return performancecounter.Object{
			Name: "memory", Object: "Memory",
			Counters: []performancecounter.Counter{{Name: "Available Bytes", Metric: "test_available_bytes"}},
		}
	}
	missingObject := func() performancecounter.Object {
		return performancecounter.Object{
			Name: "missing", Object: "Not Installed",
			Counters: []performancecounter.Counter{{Name: "Requests", Metric: "test_requests"}},
		}
	}
	missingCounter := func() performancecounter.Object {
		return performancecounter.Object{
			Name: "missing", Object: "Memory",
			Counters: []performancecounter.Counter{{Name: "Not a Counter", Metric: "test_requests"}},
		}
	}

	build := func(t *testing.T, objects ...performancecounter.Object) (*collector.Collection, error) {
		t.Helper()

		c := performancecounter.New(&performancecounter.Config{Objects: objects})
		collection := collector.New(collector.Map{performancecounter.Name: c})

		t.Cleanup(func() { require.NoError(t, collection.Close()) })

		return collection, collection.Build(t.Context(), slog.New(slog.DiscardHandler))
	}

	scrape := func(t *testing.T, collection *collector.Collection) string {
		t.Helper()

		handler, err := collection.NewHandler(time.Minute, slog.New(slog.DiscardHandler), nil)
		require.NoError(t, err)

		registry := prometheus.NewRegistry()
		require.NoError(t, registry.Register(handler))

		families, err := registry.Gather()
		require.NoError(t, err)

		var out strings.Builder

		for _, family := range families {
			_, err := expfmt.MetricFamilyToText(&out, family)
			require.NoError(t, err)
		}

		return out.String()
	}

	for _, tc := range []struct {
		name    string
		objects []performancecounter.Object
	}{
		{"available object first", []performancecounter.Object{memory(), missingObject()}},
		{"missing object first", []performancecounter.Object{missingObject(), memory()}},
		{"missing counter", []performancecounter.Object{missingCounter(), memory()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			collection, err := build(t, tc.objects...)
			require.NoError(t, err)

			out := scrape(t, collection)
			require.Contains(t, out, "\ntest_available_bytes 1024\n")
			require.Contains(t, out, `windows_performancecounter_collector_success{collector="memory"} 1`)
			require.Contains(t, out, `windows_performancecounter_collector_success{collector="missing"} 0`)
			require.Contains(t, out, `windows_exporter_collector_success{collector="performancecounter"} 0`)
			require.NotContains(t, out, "test_requests")
		})
	}

	t.Run("alternative object for the same metric", func(t *testing.T) {
		alternative := missingObject()
		alternative.Counters = memory().Counters

		collection, err := build(t, memory(), alternative)
		require.NoError(t, err)
		require.Contains(t, scrape(t, collection), "\ntest_available_bytes 1024\n")
	})

	t.Run("invalid configuration stays fatal", func(t *testing.T) {
		_, err := build(t, memory(), missingObject(), performancecounter.Object{Name: "invalid"})
		require.ErrorContains(t, err, "object is required")
	})

	t.Run("no available object", func(t *testing.T) {
		collection, err := build(t, missingObject())
		require.NoError(t, err, "the collection tolerates a missing optional role")
		require.Contains(t, scrape(t, collection), `windows_exporter_collector_success{collector="performancecounter"} 0`)
	})
}
