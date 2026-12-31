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
	"github.com/prometheus-community/windows_exporter/internal/testfixture"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
	"github.com/stretchr/testify/require"
)

func BenchmarkCollector(b *testing.B) {
	testutils.FuncBenchmarkCollector(b, update.Name, update.NewWithFlags)
}

func TestCollector(t *testing.T) {
	testutils.TestCollector(t, update.New, nil)
}

// TestCollectorFixture checks the metrics of data recorded on a real host.
// To record it again, set WINDOWS_EXPORTER_UPDATE_FIXTURES=1 and run this
// test on a host with pending updates. The search is offline, so let Windows
// Update search for updates before.
func TestCollectorFixture(t *testing.T) {
	testfixture.Run(t, "testdata", func(t *testing.T) {
		t.Helper()

		families := testutils.TestCollector(t, update.New, nil)
		require.Contains(t, families, "windows_update_pending_info", "the host has no pending updates")

		// These two depend on the time of the test, not on the recording.
		for _, name := range []string{"windows_update_scrape_query_duration_seconds", "windows_update_scrape_timestamp_seconds"} {
			require.Contains(t, families, name)
			delete(families, name)
		}

		testutils.RequireGolden(t, families)
	})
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
