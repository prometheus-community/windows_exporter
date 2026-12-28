// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package registry_test

import (
	"log/slog"
	"testing"

	"github.com/alecthomas/kingpin/v2"
	"github.com/prometheus-community/windows_exporter/internal/collector/registry"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
	"github.com/stretchr/testify/require"
)

func BenchmarkCollector(b *testing.B) {
	keys := `[{"name":"windows_nt","key":"HKLM\\SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion","values":[{"name":"CurrentMajorVersionNumber"}]}]`

	testutils.FuncBenchmarkCollector(b, registry.Name, registry.NewWithFlags, func(app *kingpin.Application) {
		// The keys are only read by the application action, which runs on parse.
		_, err := app.Parse([]string{"--collector.registry.keys", keys})
		require.NoError(b, err)
	})
}

func TestCollector(t *testing.T) {
	t.Parallel()

	testutils.TestCollector(t, registry.New, &registry.Config{
		Keys: []registry.Key{
			{
				Name:   "windows_nt",
				Key:    `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`,
				Values: []registry.Value{{Name: "CurrentMajorVersionNumber"}},
			},
			{
				Name:   "memory_management",
				Key:    `HKEY_LOCAL_MACHINE\SYSTEM\CurrentControlSet\Control\Session Manager\Memory Management`,
				Values: []registry.Value{{Name: "ClearPageFileAtShutdown", Type: "gauge"}},
			},
		},
	})
}

func TestCollectorBuildErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		config registry.Config
	}{
		{
			name:   "unknown hive",
			config: registry.Config{Keys: []registry.Key{{Key: `BOGUS\Foo`}}},
		},
		{
			name:   "empty key",
			config: registry.Config{Keys: []registry.Key{{Key: ""}}},
		},
		{
			name: "key with no values",
			config: registry.Config{Keys: []registry.Key{
				{Name: "windows_nt", Key: `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`},
			}},
		},
		{
			name: "duplicate key",
			config: registry.Config{Keys: []registry.Key{
				{Name: "nt_a", Key: `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`},
				{Name: "nt_b", Key: `HKEY_LOCAL_MACHINE/SOFTWARE/Microsoft/Windows NT/CurrentVersion`},
			}},
		},
		{
			name: "duplicate key differing only by case",
			config: registry.Config{Keys: []registry.Key{
				{Name: "nt_a", Key: `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`},
				{Name: "nt_b", Key: `hklm\software\microsoft\windows nt\currentversion`},
			}},
		},
		{
			name: "duplicate value differing only by case",
			config: registry.Config{Keys: []registry.Key{
				{
					Name:   "windows_nt",
					Key:    `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`,
					Values: []registry.Value{{Name: "CurrentMajorVersionNumber"}, {Name: "currentmajorversionnumber"}},
				},
			}},
		},
		{
			name: "missing value name",
			config: registry.Config{Keys: []registry.Key{
				{
					Name:   "windows_nt",
					Key:    `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`,
					Values: []registry.Value{{Name: ""}},
				},
			}},
		},
		{
			name: "invalid value type",
			config: registry.Config{Keys: []registry.Key{
				{
					Name:   "windows_nt",
					Key:    `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`,
					Values: []registry.Value{{Name: "CurrentMajorVersionNumber", Type: "histogram"}},
				},
			}},
		},
		{
			name: "invalid multiplier",
			config: registry.Config{Keys: []registry.Key{
				{
					Name:   "windows_nt",
					Key:    `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`,
					Values: []registry.Value{{Name: "CurrentMajorVersionNumber", Multiplier: new(0.0)}},
				},
			}},
		},
		{
			name: "reserved label name",
			config: registry.Config{Keys: []registry.Key{
				{
					Name:   "windows_nt",
					Key:    `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`,
					Values: []registry.Value{{Name: "CurrentMajorVersionNumber", Labels: map[string]string{"__team": "x"}}},
				},
			}},
		},
		{
			name: "empty label name",
			config: registry.Config{Keys: []registry.Key{
				{
					Name:   "windows_nt",
					Key:    `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`,
					Values: []registry.Value{{Name: "CurrentMajorVersionNumber", Labels: map[string]string{"": "x"}}},
				},
			}},
		},
		{
			name: "shared metric name with inconsistent help text",
			config: registry.Config{Keys: []registry.Key{
				{
					Name: "windows_nt",
					Key:  `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`,
					Values: []registry.Value{
						{Name: "CurrentMajorVersionNumber", Metric: "windows_version", Help: "version help a"},
						{Name: "CurrentMinorVersionNumber", Metric: "windows_version", Help: "version help b"},
					},
				},
			}},
		},
		{
			name: "shared metric name with inconsistent type",
			config: registry.Config{Keys: []registry.Key{
				{
					Name: "windows_nt",
					Key:  `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`,
					Values: []registry.Value{
						{Name: "CurrentMajorVersionNumber", Metric: "windows_version", Type: "gauge"},
						{Name: "CurrentMinorVersionNumber", Metric: "windows_version", Type: "counter"},
					},
				},
			}},
		},
		{
			name: "shared metric name without labels",
			config: registry.Config{Keys: []registry.Key{
				{
					Name: "crash_control",
					Key:  `HKLM\SYSTEM\CurrentControlSet\Control\CrashControl`,
					Values: []registry.Value{
						{Name: "AutoReboot", Metric: "dup"},
						{Name: "CrashDumpEnabled", Metric: "dup"},
					},
				},
			}},
		},
		{
			name: "shared metric name with identical labels across keys",
			config: registry.Config{Keys: []registry.Key{
				{
					Name:   "crash_control",
					Key:    `HKLM\SYSTEM\CurrentControlSet\Control\CrashControl`,
					Values: []registry.Value{{Name: "AutoReboot", Metric: "dup", Labels: map[string]string{"a": "1", "b": "2"}}},
				},
				{
					Name:   "windows_nt",
					Key:    `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`,
					Values: []registry.Value{{Name: "CurrentMajorVersionNumber", Metric: "dup", Labels: map[string]string{"b": "2", "a": "1"}}},
				},
			}},
		},
		{
			name: "missing name",
			config: registry.Config{Keys: []registry.Key{
				{
					Key:    `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`,
					Values: []registry.Value{{Name: "CurrentMajorVersionNumber"}},
				},
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := registry.New(&tc.config)
			require.Error(t, c.Build(slog.New(slog.DiscardHandler), nil))
		})
	}
}
