// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package time

import (
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/prometheus-community/windows_exporter/internal/headers/w32time"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows/registry"
)

var fqNamePattern = regexp.MustCompile(`fqName: "([^"]+)"`)

// sample is one emitted series: its name, its peer label and its value.
type sample struct {
	name  string
	peer  string
	value float64
}

// newTestCollector builds the sub-collectors that read w32time.dll. Build only
// checks the exports, so no service call is made.
func newTestCollector(t *testing.T) *Collector {
	t.Helper()

	c := New(&Config{CollectorsEnabled: []string{collectorNTPPeers, collectorConfig}})
	require.NoError(t, c.Build(slog.New(slog.DiscardHandler), nil))
	t.Cleanup(func() { require.NoError(t, c.Close()) })

	return c
}

func gather(t *testing.T, publish func(ch chan<- prometheus.Metric)) []sample {
	t.Helper()

	ch := make(chan prometheus.Metric, 128)
	publish(ch)
	close(ch)

	samples := make([]sample, 0, len(ch))

	for metric := range ch {
		var m dto.Metric
		require.NoError(t, metric.Write(&m))

		name := fqNamePattern.FindStringSubmatch(metric.Desc().String())
		require.Len(t, name, 2)

		s := sample{name: name[1], value: m.GetGauge().GetValue()}

		for _, label := range m.GetLabel() {
			require.Equal(t, "peer", label.GetName())
			s.peer = label.GetValue()
		}

		samples = append(samples, s)
	}

	return samples
}

func TestPublishNTPPeers(t *testing.T) {
	t.Parallel()

	c := newTestCollector(t)
	lastSync := time.Date(2026, 12, 9, 23, 6, 1, 500000000, time.UTC)

	samples := gather(t, func(ch chan<- prometheus.Metric) {
		c.publishNTPPeers(ch, []w32time.Peer{
			{
				Name:               "ntp1.example.net,0x1",
				ValidSamples:       8,
				Mode:               3,
				Stratum:            2,
				Reachability:       255,
				HostPollInterval:   1024 * time.Second,
				LastSuccessfulSync: lastSync,
			},
			{
				// Never synchronized: no poll interval, no last success.
				Name:            "ntp2.example.net,0x2",
				ResolveAttempts: 4,
				LastSyncError:   0x80072af9,
			},
			// The domain hierarchy slot of a forest root PDC.
			{LastSyncError: 0x800706e1},
		})
	})

	require.ElementsMatch(t, []sample{
		{"windows_time_ntp_peer_stratum", "ntp1.example.net,0x1", 2},
		{"windows_time_ntp_peer_reachability", "ntp1.example.net,0x1", 255},
		{"windows_time_ntp_peer_valid_samples", "ntp1.example.net,0x1", 8},
		{"windows_time_ntp_peer_last_sync_error", "ntp1.example.net,0x1", 0},
		{"windows_time_ntp_peer_resolve_failures", "ntp1.example.net,0x1", 0},
		{"windows_time_ntp_peer_poll_interval_seconds", "ntp1.example.net,0x1", 1024},
		{"windows_time_ntp_peer_last_success_timestamp_seconds", "ntp1.example.net,0x1", float64(lastSync.UnixMilli()) / 1e3},
		{"windows_time_ntp_peer_stratum", "ntp2.example.net,0x2", 0},
		{"windows_time_ntp_peer_reachability", "ntp2.example.net,0x2", 0},
		{"windows_time_ntp_peer_valid_samples", "ntp2.example.net,0x2", 0},
		{"windows_time_ntp_peer_last_sync_error", "ntp2.example.net,0x2", 0x80072af9},
		{"windows_time_ntp_peer_resolve_failures", "ntp2.example.net,0x2", 4},
	}, samples)
}

func TestPublishConfig(t *testing.T) {
	t.Parallel()

	c := newTestCollector(t)
	config := w32time.Configuration{
		AnnounceFlags:         10,
		MinPollInterval:       64 * time.Second,
		MaxPollInterval:       1024 * time.Second,
		MaxNegPhaseCorrection: 0xFFFFFFFF,
		MaxPosPhaseCorrection: 54000,
		MaxAllowedPhaseOffset: 300,
		LargePhaseOffset:      720 * time.Microsecond,
		SpikeWatchPeriod:      900,
		SpecialPollInterval:   3600,
		HasNTPClient:          true,
	}

	withoutSpecial := []sample{
		{name: "windows_time_config_announce_flags", value: 10},
		{name: "windows_time_config_min_poll_interval_seconds", value: 64},
		{name: "windows_time_config_max_poll_interval_seconds", value: 1024},
		{name: "windows_time_config_max_neg_phase_correction_seconds", value: 4294967295},
		{name: "windows_time_config_max_pos_phase_correction_seconds", value: 54000},
		{name: "windows_time_config_max_allowed_phase_offset_seconds", value: 300},
		{name: "windows_time_config_large_phase_offset_seconds", value: 0.00072},
		{name: "windows_time_config_spike_watch_period_seconds", value: 900},
	}
	withSpecial := make([]sample, 0, len(withoutSpecial)+1)
	withSpecial = append(withSpecial, withoutSpecial...)
	withSpecial = append(withSpecial, sample{name: "windows_time_config_special_poll_interval_seconds", value: 3600})

	samples := gather(t, func(ch chan<- prometheus.Metric) { c.publishConfig(ch, config) })
	require.ElementsMatch(t, withSpecial, samples)

	// Without an NtpClient provider there is no special poll interval.
	config.HasNTPClient = false
	config.SpecialPollInterval = 0

	samples = gather(t, func(ch chan<- prometheus.Metric) { c.publishConfig(ch, config) })
	require.ElementsMatch(t, withoutSpecial, samples)
}

func TestPublishSyncStatusLocalClock(t *testing.T) {
	t.Parallel()

	c := newTestCollector(t)

	for _, tc := range []struct {
		name     string
		status   w32time.Status
		expected float64
	}{
		{
			name:     "local clock on Windows with another display language",
			status:   w32time.Status{Stratum: 1, ReferenceID: [4]byte{'L', 'O', 'C', 'L'}, Source: "localized name"},
			expected: 1,
		},
		{
			name:     "time server",
			status:   w32time.Status{Stratum: 3, ReferenceID: [4]byte{192, 0, 2, 1}, Source: "dc.example.com"},
			expected: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ch := make(chan prometheus.Metric, 128)
			c.publishSyncStatus(ch, tc.status)
			close(ch)

			var values []float64

			for metric := range ch {
				if metric.Desc() != c.syncLocalClock {
					continue
				}

				var m dto.Metric
				require.NoError(t, metric.Write(&m))
				require.Empty(t, m.GetLabel())

				values = append(values, m.GetGauge().GetValue())
			}

			require.Equal(t, []float64{tc.expected}, values)
		})
	}
}

func TestReadClockSourceType(t *testing.T) {
	t.Parallel()

	base := fmt.Sprintf(`Software\windows_exporter_test_time_%d`, os.Getpid())
	policy, service, noValue := base+`\policy`, base+`\service`, base+`\empty`

	t.Cleanup(func() {
		for _, path := range []string{policy, service, noValue, base} {
			_ = registry.DeleteKey(registry.CURRENT_USER, path)
		}
	})

	for path, value := range map[string]string{policy: "NTP", service: "NT5DS", noValue: ""} {
		key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
		require.NoError(t, err)

		if value != "" {
			require.NoError(t, key.SetStringValue("Type", value))
		}

		require.NoError(t, key.Close())
	}

	for _, tc := range []struct {
		name     string
		policy   string
		expected string
	}{
		{name: "policy", policy: policy, expected: "NTP"},
		{name: "policy without the value", policy: noValue, expected: "NT5DS"},
		{name: "no policy", policy: base + `\missing`, expected: "NT5DS"},
	} {
		value, err := readClockSourceType(registry.CURRENT_USER, tc.policy, service)
		require.NoError(t, err, tc.name)
		require.Equal(t, tc.expected, value, tc.name)
	}

	_, err := readClockSourceType(registry.CURRENT_USER, noValue, base+`\missing`)
	require.ErrorIs(t, err, registry.ErrNotExist)
}
