// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package performancecounter_test

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/prometheus-community/windows_exporter/internal/collector/performancecounter"
	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

type collectorAdapter struct {
	performancecounter.Collector
}

// Describe implements the prometheus.Collector interface.
func (a collectorAdapter) Describe(_ chan<- *prometheus.Desc) {}

// Collect implements the prometheus.Collector interface.
func (a collectorAdapter) Collect(ch chan<- prometheus.Metric) {
	if err := a.Collector.Collect(ch, 0); err != nil {
		panic(fmt.Sprintf("failed to update collector: %v", err))
	}
}

func TestCollector(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name            string
		object          string
		counterType     pdh.CounterType
		instances       []string
		instanceLabel   string
		buildErr        string
		counters        []performancecounter.Counter
		expectedMetrics *regexp.Regexp
	}{
		{
			name:        "memory",
			object:      "Memory",
			counterType: pdh.CounterTypeRaw,
			instances:   nil,
			buildErr:    "",
			counters:    []performancecounter.Counter{{Name: "Available Bytes", Type: "gauge"}},
			expectedMetrics: regexp.MustCompile(`^# HELP windows_performancecounter_collector_duration_seconds windows_exporter: Duration of an performancecounter child collection.
# TYPE windows_performancecounter_collector_duration_seconds gauge
windows_performancecounter_collector_duration_seconds\{collector="memory"} [0-9.e+-]+
# HELP windows_performancecounter_collector_success windows_exporter: Whether a performancecounter child collector was successful.
# TYPE windows_performancecounter_collector_success gauge
windows_performancecounter_collector_success\{collector="memory"} 1
# HELP windows_performancecounter_memory_available_bytes windows_exporter: custom Performance Counter metric
# TYPE windows_performancecounter_memory_available_bytes gauge
windows_performancecounter_memory_available_bytes [0-9.e+-]+`),
		},
		{
			name:        "process",
			object:      "Process",
			counterType: "",
			instances:   []string{"*"},
			buildErr:    "",
			counters:    []performancecounter.Counter{{Name: "Thread Count", Type: "counter"}},
			expectedMetrics: regexp.MustCompile(`^# HELP windows_performancecounter_collector_duration_seconds windows_exporter: Duration of an performancecounter child collection.
# TYPE windows_performancecounter_collector_duration_seconds gauge
windows_performancecounter_collector_duration_seconds\{collector="process"} [0-9.e+-]+
# HELP windows_performancecounter_collector_success windows_exporter: Whether a performancecounter child collector was successful.
# TYPE windows_performancecounter_collector_success gauge
windows_performancecounter_collector_success\{collector="process"} 1
# HELP windows_performancecounter_process_thread_count windows_exporter: custom Performance Counter metric
# TYPE windows_performancecounter_process_thread_count counter
windows_performancecounter_process_thread_count\{object_instance=".+"} [0-9.e+-]+
.*`),
		},
		{
			name:          "processor_information",
			object:        "Processor Information",
			counterType:   pdh.CounterTypeRaw,
			instances:     []string{"*"},
			instanceLabel: "core",
			buildErr:      "",
			counters:      []performancecounter.Counter{{Name: "% Processor Time", Metric: "windows_performancecounter_processor_information_processor_time", Labels: map[string]string{"state": "active"}}, {Name: "% Idle Time", Metric: "windows_performancecounter_processor_information_processor_time", Labels: map[string]string{"state": "idle"}}},
			expectedMetrics: regexp.MustCompile(`^# HELP windows_performancecounter_collector_duration_seconds windows_exporter: Duration of an performancecounter child collection.
# TYPE windows_performancecounter_collector_duration_seconds gauge
windows_performancecounter_collector_duration_seconds\{collector="processor_information"} [0-9.e+-]+
# HELP windows_performancecounter_collector_success windows_exporter: Whether a performancecounter child collector was successful.
# TYPE windows_performancecounter_collector_success gauge
windows_performancecounter_collector_success\{collector="processor_information"} 1
# HELP windows_performancecounter_processor_information_processor_time windows_exporter: custom Performance Counter metric
# TYPE windows_performancecounter_processor_information_processor_time counter
windows_performancecounter_processor_information_processor_time\{core="0,0",state="active"} [0-9.e+-]+
windows_performancecounter_processor_information_processor_time\{core="0,0",state="idle"} [0-9.e+-]+
.*`),
		},
		{
			name:          "processor_information_formatted",
			object:        "Processor Information",
			counterType:   pdh.CounterTypeFormatted,
			instances:     []string{"*"},
			instanceLabel: "core",
			buildErr:      "",
			counters:      []performancecounter.Counter{{Name: "% Processor Time", Metric: "windows_performancecounter_processor_information_processor_time", Labels: map[string]string{"state": "active"}}, {Name: "% Idle Time", Metric: "windows_performancecounter_processor_information_processor_time", Labels: map[string]string{"state": "idle"}}},
			expectedMetrics: regexp.MustCompile(`^# HELP windows_performancecounter_collector_duration_seconds windows_exporter: Duration of an performancecounter child collection.
# TYPE windows_performancecounter_collector_duration_seconds gauge
windows_performancecounter_collector_duration_seconds\{collector="processor_information_formatted"} [0-9.e+-]+
# HELP windows_performancecounter_collector_success windows_exporter: Whether a performancecounter child collector was successful.
# TYPE windows_performancecounter_collector_success gauge
windows_performancecounter_collector_success\{collector="processor_information_formatted"} 1
# HELP windows_performancecounter_processor_information_processor_time windows_exporter: custom Performance Counter metric
# TYPE windows_performancecounter_processor_information_processor_time gauge
windows_performancecounter_processor_information_processor_time\{core="0,0",state="active"} [0-9.e+-]+
windows_performancecounter_processor_information_processor_time\{core="0,0",state="idle"} [0-9.e+-]+
.*`),
		},
		{
			// A const label of the same name takes precedence over the instance label.
			name:          "instance_label_overridden",
			object:        "Processor Information",
			counterType:   pdh.CounterTypeRaw,
			instances:     []string{"_Total"},
			instanceLabel: "core",
			buildErr:      "",
			counters:      []performancecounter.Counter{{Name: "% Processor Time", Metric: "windows_performancecounter_processor_information_processor_time", Labels: map[string]string{"core": "all"}}},
			expectedMetrics: regexp.MustCompile(`^# HELP windows_performancecounter_collector_duration_seconds windows_exporter: Duration of an performancecounter child collection.
# TYPE windows_performancecounter_collector_duration_seconds gauge
windows_performancecounter_collector_duration_seconds\{collector="instance_label_overridden"} [0-9.e+-]+
# HELP windows_performancecounter_collector_success windows_exporter: Whether a performancecounter child collector was successful.
# TYPE windows_performancecounter_collector_success gauge
windows_performancecounter_collector_success\{collector="instance_label_overridden"} 1
# HELP windows_performancecounter_processor_information_processor_time windows_exporter: custom Performance Counter metric
# TYPE windows_performancecounter_processor_information_processor_time counter
windows_performancecounter_processor_information_processor_time\{core="all"} [0-9.e+-]+
`),
		},
		{
			name:            "",
			object:          "Processor Information",
			counterType:     pdh.CounterTypeRaw,
			instances:       nil,
			instanceLabel:   "",
			buildErr:        "object name is required",
			counters:        nil,
			expectedMetrics: nil,
		},
		{
			name:            "double_counter",
			object:          "Memory",
			counterType:     pdh.CounterTypeRaw,
			instances:       nil,
			buildErr:        "counter name Available Bytes is duplicated",
			counters:        []performancecounter.Counter{{Name: "Available Bytes", Type: "gauge"}, {Name: "Available Bytes", Type: "gauge"}},
			expectedMetrics: nil,
		},
		{
			// PDH counter names are case-insensitive, but both names sanitize to the same Go identifier.
			name:        "counter names with the same sanitized name",
			object:      "Memory",
			counterType: pdh.CounterTypeRaw,
			instances:   nil,
			buildErr:    "",
			counters: []performancecounter.Counter{
				{Name: "Available Bytes", Type: "gauge", Metric: "windows_performancecounter_memory_available_bytes"},
				{Name: "available bytes", Type: "gauge", Metric: "windows_performancecounter_memory_available_bytes_lowercase"},
			},
			expectedMetrics: regexp.MustCompile(`^# HELP windows_performancecounter_collector_duration_seconds windows_exporter: Duration of an performancecounter child collection.
# TYPE windows_performancecounter_collector_duration_seconds gauge
windows_performancecounter_collector_duration_seconds\{collector="counter names with the same sanitized name"} [0-9.e+-]+
# HELP windows_performancecounter_collector_success windows_exporter: Whether a performancecounter child collector was successful.
# TYPE windows_performancecounter_collector_success gauge
windows_performancecounter_collector_success\{collector="counter names with the same sanitized name"} 1
# HELP windows_performancecounter_memory_available_bytes windows_exporter: custom Performance Counter metric
# TYPE windows_performancecounter_memory_available_bytes gauge
windows_performancecounter_memory_available_bytes [0-9.e+-]+
# HELP windows_performancecounter_memory_available_bytes_lowercase windows_exporter: custom Performance Counter metric
# TYPE windows_performancecounter_memory_available_bytes_lowercase gauge
windows_performancecounter_memory_available_bytes_lowercase [0-9.e+-]+`),
		},
		{
			name:            "counter with spaces and brackets",
			object:          "invalid",
			counterType:     pdh.CounterTypeRaw,
			instances:       nil,
			buildErr:        pdh.NewPdhError(pdh.CstatusNoObject).Error(),
			counters:        []performancecounter.Counter{{Name: "Total Memory Usage --- Non-Paged Pool", Type: "counter"}, {Name: "Max Session Input Delay (ms)", Type: "counter"}},
			expectedMetrics: nil,
		},
		{
			name:            "invalid counter type",
			object:          "invalid",
			counterType:     "invalid",
			instances:       nil,
			buildErr:        "invalid result type: ",
			counters:        []performancecounter.Counter{{Name: "Total Memory Usage --- Non-Paged Pool", Type: "counter"}, {Name: "Max Session Input Delay (ms)", Type: "counter"}},
			expectedMetrics: nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			perfDataCollector := performancecounter.New(&performancecounter.Config{
				Objects: []performancecounter.Object{
					{
						Name:          tc.name,
						Object:        tc.object,
						Type:          tc.counterType,
						Instances:     tc.instances,
						InstanceLabel: tc.instanceLabel,
						Counters:      tc.counters,
					},
				},
			})

			t.Cleanup(func() { require.NoError(t, perfDataCollector.Close()) })

			logger := slog.New(slog.DiscardHandler)
			err := perfDataCollector.Build(logger, nil)

			if tc.buildErr != "" {
				require.ErrorContains(t, err, tc.buildErr)

				return
			}

			require.NoError(t, err)

			if tc.counterType == pdh.CounterTypeFormatted {
				// Formatted rate counters are computed from the last two samples. Right
				// after Build, the interval can be too short for a valid value, and
				// invalid values are omitted instead of being reported as zero.
				time.Sleep(time.Second)
			}

			registry := prometheus.NewRegistry()
			registry.MustRegister(collectorAdapter{*perfDataCollector})

			rw := httptest.NewRecorder()
			promhttp.HandlerFor(registry, promhttp.HandlerOpts{}).ServeHTTP(rw, &http.Request{})
			require.Equal(t, http.StatusOK, rw.Code)
			got := rw.Body.String()

			require.NotEmpty(t, got)
			require.NotEmpty(t, tc.expectedMetrics)
			require.Regexp(t, tc.expectedMetrics, got)
		})
	}
}

// TestBuildInvalidConfig verifies that invalid configurations are reported as
// errors. Build runs in a goroutine without recover during exporter startup,
// so a panic here would crash the exporter.
func TestBuildInvalidConfig(t *testing.T) {
	t.Parallel()

	// Build writes default metric names into the config, so every case needs its own objects.
	availableBytes := func() performancecounter.Object {
		return performancecounter.Object{
			Name:     "available_bytes",
			Object:   "Memory",
			Counters: []performancecounter.Counter{{Name: "Available Bytes"}},
		}
	}
	committedBytes := func() performancecounter.Object {
		return performancecounter.Object{
			Name:     "committed_bytes",
			Object:   "Memory",
			Counters: []performancecounter.Counter{{Name: "Committed Bytes"}},
		}
	}

	for _, tc := range []struct {
		name     string
		objects  []performancecounter.Object
		buildErr string
	}{
		{
			name: "empty counter name in first object",
			objects: []performancecounter.Object{
				{Name: "memory", Object: "Memory", Counters: []performancecounter.Counter{{Name: ""}, {Name: "Available Bytes"}}},
				committedBytes(),
			},
			buildErr: "object memory: counter name is required",
		},
		{
			name: "empty counter name in third object",
			objects: []performancecounter.Object{
				availableBytes(),
				committedBytes(),
				{Name: "memory", Object: "Memory", Counters: []performancecounter.Counter{{Name: ""}}},
			},
			buildErr: "object memory: counter name is required",
		},
		{
			name: "counter name starting with a digit",
			objects: []performancecounter.Object{
				{Name: "memory", Object: "Memory", Counters: []performancecounter.Counter{{Name: "1 Available Bytes"}}},
			},
			buildErr: pdh.NewPdhError(pdh.CstatusNoCounter).Error(),
		},
		{
			name: "counter names with the same default metric name",
			objects: []performancecounter.Object{
				{Name: "memory", Object: "Memory", Counters: []performancecounter.Counter{{Name: "Available Bytes"}, {Name: "available bytes"}}},
			},
			buildErr: "object memory: counters Available Bytes and available bytes produce identical series windows_performancecounter_memory_available_bytes",
		},
		{
			name: "counters with the same metric name",
			objects: []performancecounter.Object{
				{Name: "memory", Object: "Memory", Counters: []performancecounter.Counter{
					{Name: "Available Bytes", Metric: "windows_memory_bytes"},
					{Name: "Committed Bytes", Metric: "windows_memory_bytes"},
				}},
			},
			buildErr: "object memory: counters Available Bytes and Committed Bytes produce identical series windows_memory_bytes",
		},
		{
			name: "counters with the same metric name and labels",
			objects: []performancecounter.Object{
				{Name: "processor", Object: "Processor Information", Instances: pdh.InstancesAll, Counters: []performancecounter.Counter{
					{Name: "% Processor Time", Metric: "windows_processor_time", Labels: map[string]string{"state": "active"}},
					{Name: "% Idle Time", Metric: "windows_processor_time", Labels: map[string]string{"state": "idle"}},
					{Name: "% User Time", Metric: "windows_processor_time", Labels: map[string]string{"state": "active"}},
				}},
			},
			buildErr: "object processor: counters % Processor Time and % User Time produce identical series windows_processor_time",
		},
		{
			name: "invalid counter type",
			objects: []performancecounter.Object{
				{Name: "memory", Object: "Memory", Counters: []performancecounter.Counter{
					{Name: "Available Bytes", Type: "Counter"},
				}},
			},
			buildErr: `object memory: counter Available Bytes has invalid type "Counter"`,
		},
		{
			name: "objects without instances with the same series",
			objects: []performancecounter.Object{
				{Name: "memory_a", Object: "Memory", Counters: []performancecounter.Counter{{Name: "Available Bytes"}}},
				{Name: "memory_b", Object: "Memory", Counters: []performancecounter.Counter{{Name: "Available Bytes"}}},
			},
			buildErr: "object memory_b: counter Available Bytes produces the same series windows_performancecounter_memory_available_bytes as counter Available Bytes of object memory_a",
		},
		{
			name: "objects with overlapping instances",
			objects: []performancecounter.Object{
				{Name: "processor_all", Object: "Processor Information", Instances: pdh.InstancesAll, Counters: []performancecounter.Counter{{Name: "% Processor Time"}}},
				{Name: "processor_first", Object: "Processor Information", Instances: []string{"0,0"}, Counters: []performancecounter.Counter{{Name: "% Processor Time"}}},
			},
			buildErr: "object processor_first: counter % Processor Time produces the same series",
		},
		{
			name: "shared metric name with different types",
			objects: []performancecounter.Object{
				{Name: "memory", Object: "Memory", Counters: []performancecounter.Counter{
					{Name: "Available Bytes", Metric: "windows_memory_bytes", Type: "gauge", Labels: map[string]string{"state": "available"}},
				}},
				{Name: "memory_committed", Object: "Memory", Counters: []performancecounter.Counter{
					{Name: "Committed Bytes", Metric: "windows_memory_bytes", Type: "counter", Labels: map[string]string{"state": "committed"}},
				}},
			},
			buildErr: "object memory_committed: counter Committed Bytes: metric windows_memory_bytes must have the same type",
		},
		{
			name: "invalid instance label",
			objects: []performancecounter.Object{
				{Name: "processor", Object: "Processor Information", Instances: pdh.InstancesAll, InstanceLabel: "__core", Counters: []performancecounter.Counter{
					{Name: "% Processor Time"},
				}},
			},
			buildErr: `object processor: "__core" is not a valid instance label`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := performancecounter.New(&performancecounter.Config{Objects: tc.objects})

			t.Cleanup(func() { require.NoError(t, c.Close()) })

			var err error

			require.NotPanics(t, func() { err = c.Build(slog.New(slog.DiscardHandler), nil) })
			require.ErrorContains(t, err, tc.buildErr)
		})
	}
}

// TestCollectorDuplicateInstances checks that the svchost processes, which the
// Process object reports with the same name, are published with suffixes.
func TestCollectorDuplicateInstances(t *testing.T) {
	t.Parallel()

	c := performancecounter.New(&performancecounter.Config{
		Objects: []performancecounter.Object{{
			Name: "process", Object: "Process", Instances: []string{"*"},
			Counters: []performancecounter.Counter{{Name: "ID Process", Type: "gauge"}},
		}},
	})
	require.NoError(t, c.Build(slog.New(slog.DiscardHandler), nil))
	t.Cleanup(func() { require.NoError(t, c.Close()) })

	registry := prometheus.NewRegistry()
	registry.MustRegister(collectorAdapter{*c})

	families, err := registry.Gather()
	require.NoError(t, err, "every series is unique")

	instances := map[string]bool{}

	for _, family := range families {
		if family.GetName() != "windows_performancecounter_process_id_process" {
			continue
		}

		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "object_instance" {
					instances[label.GetValue()] = true
				}
			}
		}
	}

	require.True(t, instances["svchost"], "svchost")
	require.True(t, instances["svchost#1"], "svchost#1")
}

func TestCollectorClose(t *testing.T) {
	t.Parallel()

	c := performancecounter.New(&performancecounter.Config{
		Objects: []performancecounter.Object{{
			Name: "memory", Object: "Memory",
			Counters: []performancecounter.Counter{{Name: "Available Bytes", Type: "gauge"}},
		}},
	})
	require.NoError(t, c.Build(slog.New(slog.DiscardHandler), nil))
	t.Cleanup(func() { require.NoError(t, c.Close()) })

	metrics := make(chan prometheus.Metric, 10)
	require.NoError(t, c.Collect(metrics, 0))
	require.NoError(t, c.Close())

	// A closed collector must no longer hold usable native counter queries.
	require.ErrorIs(t, c.Collect(metrics, 0), pdh.ErrPerformanceCounterNotInitialized)
}

// TestCollectorMetricTypePerCounter checks that each counter keeps its own
// metric type on every scrape. The type used to be taken from whichever
// counter created the instance row first, in random map order.
func TestCollectorMetricTypePerCounter(t *testing.T) {
	t.Parallel()

	c := performancecounter.New(&performancecounter.Config{
		Objects: []performancecounter.Object{{
			Name:      "process",
			Object:    "Process",
			Instances: []string{"*"},
			Counters: []performancecounter.Counter{
				{Name: "Thread Count"},
				{Name: "IO Read Bytes/sec"},
			},
		}},
	})
	require.NoError(t, c.Build(slog.New(slog.DiscardHandler), nil))
	t.Cleanup(func() { require.NoError(t, c.Close()) })

	registry := prometheus.NewRegistry()
	registry.MustRegister(collectorAdapter{*c})

	for range 20 {
		families, err := registry.Gather()
		require.NoError(t, err)

		types := make(map[string]dto.MetricType, len(families))
		for _, family := range families {
			types[family.GetName()] = family.GetType()
		}

		require.Equal(t, dto.MetricType_GAUGE, types["windows_performancecounter_process_thread_count"])
		require.Equal(t, dto.MetricType_COUNTER, types["windows_performancecounter_process_io_read_bytes_sec"])
	}
}

// TestCollectorMultiplier checks that the multiplier scales the exported value.
// Commit Limit only changes when a page file grows or is resized, which is
// unlikely between the two reads, so both objects read the same value.
func TestCollectorMultiplier(t *testing.T) {
	t.Parallel()

	c := performancecounter.New(&performancecounter.Config{
		Objects: []performancecounter.Object{
			{
				Name:     "bytes",
				Object:   "Memory",
				Counters: []performancecounter.Counter{{Name: "Commit Limit", Metric: "windows_test_commit_limit_bytes"}},
			},
			{
				Name:     "kibibytes",
				Object:   "Memory",
				Counters: []performancecounter.Counter{{Name: "Commit Limit", Metric: "windows_test_commit_limit_kibibytes", Multiplier: new(1.0 / 1024)}},
			},
		},
	})
	require.NoError(t, c.Build(slog.New(slog.DiscardHandler), nil))
	t.Cleanup(func() { require.NoError(t, c.Close()) })

	registry := prometheus.NewRegistry()
	registry.MustRegister(collectorAdapter{*c})

	families, err := registry.Gather()
	require.NoError(t, err)

	values := make(map[string]float64, len(families))
	for _, family := range families {
		values[family.GetName()] = family.GetMetric()[0].GetGauge().GetValue()
	}

	require.Positive(t, values["windows_test_commit_limit_bytes"])
	require.Equal(t, values["windows_test_commit_limit_bytes"]/1024, values["windows_test_commit_limit_kibibytes"]) //nolint:testifylint // The result must be exact.
}

func TestBuildInvalidMultiplier(t *testing.T) {
	t.Parallel()

	c := performancecounter.New(&performancecounter.Config{
		Objects: []performancecounter.Object{{
			Name:     "memory",
			Object:   "Memory",
			Counters: []performancecounter.Counter{{Name: "Commit Limit", Multiplier: new(-1.0)}},
		}},
	})

	t.Cleanup(func() { require.NoError(t, c.Close()) })

	require.ErrorContains(t, c.Build(slog.New(slog.DiscardHandler), nil), "object memory: counter Commit Limit: multiplier must be a positive finite number, got -1")
}

// TestCollectorObjectsWithSharedMetric checks that objects can publish the same
// metric as long as their series differ.
func TestCollectorObjectsWithSharedMetric(t *testing.T) {
	t.Parallel()

	counters := func(labels map[string]string) []performancecounter.Counter {
		return []performancecounter.Counter{{Name: "% Processor Time", Metric: "windows_processor_time", Labels: labels}}
	}

	for _, total := range []string{"_Total", "_total"} {
		c := performancecounter.New(&performancecounter.Config{Objects: []performancecounter.Object{
			{Name: "all", Object: "Processor Information", Instances: pdh.InstancesAll, Counters: counters(nil)},
			{Name: "total", Object: "Processor Information", Instances: []string{total}, Counters: counters(nil)},
			{Name: "labeled", Object: "Processor Information", Instances: []string{total}, Counters: counters(map[string]string{"source": "labeled"})},
		}})

		t.Cleanup(func() { require.NoError(t, c.Close()) })

		require.NoError(t, c.Build(slog.New(slog.DiscardHandler), nil))
	}
}
