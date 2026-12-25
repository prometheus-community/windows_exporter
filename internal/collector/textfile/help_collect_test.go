// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package textfile

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestSplitFamilyWithoutHelp(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()

	for _, source := range []string{"a", "b"} {
		content := fmt.Sprintf("probe{source=%q} 1\n", source)
		require.NoError(t, os.WriteFile(filepath.Join(directory, source+".prom"), []byte(content), 0o600))
	}

	c := New(&Config{TextFileDirectories: []string{directory}})
	require.NoError(t, c.Build(slog.New(slog.DiscardHandler), nil))
	wrapper := &helpTestCollector{collector: c}
	registry := prometheus.NewRegistry()
	registry.MustRegister(wrapper)
	families, err := registry.Gather()
	require.NoError(t, err)
	require.NoError(t, wrapper.err)

	found := false

	for _, family := range families {
		if family.GetName() == "probe" {
			found = true

			require.Len(t, family.GetMetric(), 2)
			require.NotContains(t, family.GetHelp(), directory)
		}
	}

	require.True(t, found)
}

// Metadata has to agree for all files of a family: the registry drops the
// samples of a family whose HELP or type differs, after Collect succeeded.
func TestSplitFamilyMetadata(t *testing.T) {
	t.Parallel()

	const (
		withHelp    = "# HELP probe Probe result\n# TYPE probe gauge\nprobe{source=%q} 1\n"
		withoutHelp = "# TYPE probe gauge\nprobe{source=%q} 1\n"
		otherHelp   = "# HELP probe Other text\n# TYPE probe gauge\nprobe{source=%q} 1\n"
		counter     = "# HELP probe Probe result\n# TYPE probe counter\nprobe{source=%q} 1\nunrelated 1\n"
	)

	for _, tc := range []struct {
		name string
		// a and b are the contents of a.prom and b.prom, which are read in this order.
		a, b        string
		wantHelp    string
		wantSources []string
		wantMTimes  []string
		wantErr     string
	}{
		{name: "HELP first", a: withHelp, b: withoutHelp, wantHelp: "Probe result", wantSources: []string{"a", "b"}, wantMTimes: []string{"a.prom", "b.prom"}},
		{name: "HELP last", a: withoutHelp, b: withHelp, wantHelp: "Probe result", wantSources: []string{"a", "b"}, wantMTimes: []string{"a.prom", "b.prom"}},
		{name: "same HELP", a: withHelp, b: withHelp, wantHelp: "Probe result", wantSources: []string{"a", "b"}, wantMTimes: []string{"a.prom", "b.prom"}},
		{name: "no HELP", a: withoutHelp, b: withoutHelp, wantHelp: fallbackHelp, wantSources: []string{"a", "b"}, wantMTimes: []string{"a.prom", "b.prom"}},
		{name: "conflicting HELP", a: withHelp, b: otherHelp, wantHelp: "Probe result", wantSources: []string{"a", "b"}, wantMTimes: []string{"a.prom", "b.prom"}, wantErr: "conflicting HELP"},
		{name: "conflicting HELP, reversed", a: otherHelp, b: withHelp, wantHelp: "Other text", wantSources: []string{"a", "b"}, wantMTimes: []string{"a.prom", "b.prom"}, wantErr: "conflicting HELP"},
		{name: "conflicting type", a: withHelp, b: counter, wantHelp: "Probe result", wantSources: []string{"a"}, wantMTimes: []string{"a.prom"}, wantErr: "conflicting types"},
		{name: "conflicting type, reversed", a: counter, b: withHelp, wantHelp: "Probe result", wantSources: []string{"a"}, wantMTimes: []string{"a.prom"}, wantErr: "conflicting types"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			directory := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(directory, "a.prom"), []byte(fmt.Sprintf(tc.a, "a")), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(directory, "b.prom"), []byte(fmt.Sprintf(tc.b, "b")), 0o600))

			c := New(&Config{TextFileDirectories: []string{directory}})
			require.NoError(t, c.Build(slog.New(slog.DiscardHandler), nil))

			wrapper := &helpTestCollector{collector: c}
			registry := prometheus.NewRegistry()
			registry.MustRegister(wrapper)

			families, err := registry.Gather()
			require.NoError(t, err)

			if tc.wantErr == "" {
				require.NoError(t, wrapper.err)
			} else {
				require.ErrorContains(t, wrapper.err, tc.wantErr)
				require.ErrorContains(t, wrapper.err, "a.prom")
				require.ErrorContains(t, wrapper.err, "b.prom")
			}

			labelValues := map[string][]string{}
			help := ""

			for _, family := range families {
				if family.GetName() == "probe" {
					help = family.GetHelp()
				}

				for _, metric := range family.GetMetric() {
					for _, label := range metric.GetLabel() {
						labelValues[family.GetName()] = append(labelValues[family.GetName()], label.GetValue())
					}
				}
			}

			require.Equal(t, tc.wantHelp, help)
			require.Equal(t, tc.wantSources, labelValues["probe"])
			require.Equal(t, tc.wantMTimes, labelValues["windows_textfile_mtime_seconds"])
		})
	}
}

// A family that is skipped must not decide the type or HELP of other files.
func TestInvalidFamilyMetadataIsIgnored(t *testing.T) {
	t.Parallel()

	values, err := collectFiles(t, map[string]string{
		"a.prom": "# HELP probe Invalid\n# TYPE probe counter\nprobe{__x=\"1\"} 1\n",
		"b.prom": "# HELP probe Probe result\n# TYPE probe gauge\nprobe{source=\"b\"} 2\n",
	})
	require.ErrorContains(t, err, "a.prom")
	require.NotContains(t, err.Error(), "conflicting")
	require.Equal(t, map[string]float64{
		"probe/b":                               2,
		"windows_textfile_mtime_seconds/b.prom": 1,
	}, values)
}

type helpTestCollector struct {
	collector *Collector
	err       error
}

func (c *helpTestCollector) Describe(_ chan<- *prometheus.Desc) {}

func (c *helpTestCollector) Collect(ch chan<- prometheus.Metric) {
	c.err = c.collector.Collect(ch, 0)
}
