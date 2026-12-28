// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package update_test

import (
	"log/slog"
	"testing"

	"github.com/alecthomas/kingpin/v2"
	"github.com/prometheus-community/windows_exporter/internal/collector/update"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
	"github.com/stretchr/testify/require"
)

func BenchmarkCollector(b *testing.B) {
	testutils.FuncBenchmarkCollector(b, update.Name, update.NewWithFlags)
}

func TestCollector(t *testing.T) {
	testutils.TestCollector(t, update.New, nil)
}

// TestScrapeIntervalMustBePositive checks that an invalid interval stops the
// build instead of starting a worker that searches without a pause.
func TestScrapeIntervalMustBePositive(t *testing.T) {
	t.Parallel()

	for _, interval := range []string{"0s", "-1s"} {
		t.Run(interval, func(t *testing.T) {
			t.Parallel()

			app := kingpin.New("test", "")
			c := update.NewWithFlags(app)

			_, err := app.Parse([]string{"--collector.update.scrape-interval=" + interval})
			require.NoError(t, err)
			require.ErrorContains(t, c.Build(slog.New(slog.DiscardHandler), nil), "scrape-interval must be positive")
			require.NoError(t, c.Close())
		})
	}
}

// TestNewDefaultScrapeInterval checks that a config without an interval uses
// the default.
func TestNewDefaultScrapeInterval(t *testing.T) {
	t.Parallel()

	config := &update.Config{Online: true}
	update.New(config)

	require.Equal(t, update.ConfigDefaults.ScrapeInterval, config.ScrapeInterval)
}
