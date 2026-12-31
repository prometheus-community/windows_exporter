// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package collector_test

import (
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus-community/windows_exporter/pkg/collector"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// TestExpiredScrapeWithoutQueue checks that a scrape whose time was used up before
// it started, with no earlier scrape running, doesn't report a queue timeout.
func TestExpiredScrapeWithoutQueue(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := &fakeCollector{name: "test"}
		collection := collector.New(collector.Map{"test": c})

		handler, err := collection.NewHandlerWithContext(t.Context(), time.Second, slog.New(slog.DiscardHandler), nil)
		require.NoError(t, err)

		time.Sleep(2 * time.Second)

		registry := prometheus.NewRegistry()
		registry.MustRegister(handler)

		families, err := registry.Gather()
		require.NoError(t, err)

		metrics := map[string]float64{}
		for _, family := range families {
			metrics[family.GetName()] = family.GetMetric()[0].GetGauge().GetValue()
		}

		require.Equal(t, map[string]float64{
			"windows_exporter_collector_success":       0,
			"windows_exporter_collector_timeout":       1,
			"windows_exporter_scrape_duration_seconds": 0,
			"windows_exporter_scrape_queue_timeout":    0,
		}, metrics)
	})
}
