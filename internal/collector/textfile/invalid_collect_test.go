// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package textfile

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestInvalidFamilyPreservesOtherMetrics(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		family string
	}{
		{name: "untyped", family: "probe{source=\"a\"} 1\nprobe{__x=\"1\"} 1\n"},
		{name: "gauge", family: "# TYPE probe gauge\nprobe{__x=\"1\"} 1\n"},
		{name: "counter", family: "# TYPE probe counter\nprobe{__x=\"1\"} 1\n"},
		{name: "summary", family: "# TYPE probe summary\nprobe{__x=\"1\",quantile=\"0.5\"} 1\nprobe_sum{__x=\"1\"} 1\nprobe_count{__x=\"1\"} 1\n"},
		{name: "histogram", family: "# TYPE probe histogram\nprobe_bucket{__x=\"1\",le=\"+Inf\"} 1\nprobe_sum{__x=\"1\"} 1\nprobe_count{__x=\"1\"} 1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			values, err := collectFiles(t, map[string]string{
				"a.prom": tc.family + "same_file 2\n",
				"b.prom": "other_file 3\n",
			})
			require.ErrorContains(t, err, `"probe"`)
			require.ErrorContains(t, err, "a.prom")
			require.ErrorContains(t, err, "__x")
			require.Equal(t, map[string]float64{
				"same_file":                             2,
				"other_file":                            3,
				"windows_textfile_mtime_seconds/b.prom": 1,
			}, values)
		})
	}
}

func TestInvalidFamilyIsNoDuplicate(t *testing.T) {
	t.Parallel()

	values, err := collectFiles(t, map[string]string{
		"a.prom": "probe{source=\"a\"} 1\nprobe{__x=\"1\"} 1\n",
		"b.prom": "probe{source=\"a\"} 2\n",
	})
	require.ErrorContains(t, err, "a.prom")
	require.NotContains(t, err.Error(), "duplicate")
	require.Equal(t, map[string]float64{
		"probe/a":                               2,
		"windows_textfile_mtime_seconds/b.prom": 1,
	}, values)
}

func TestParserPanicPreservesOtherFiles(t *testing.T) {
	t.Parallel()

	values, err := collectFiles(t, map[string]string{
		"a.prom": "# TYPE s summary\n# HELP g x\n{\"s\",a=\"b\"} 1\n",
		"b.prom": "other_file 3\n",
	})
	require.ErrorContains(t, err, "a.prom")
	require.Equal(t, map[string]float64{
		"other_file":                            3,
		"windows_textfile_mtime_seconds/b.prom": 1,
	}, values)
}

func TestTooLargeFilePreservesOtherFiles(t *testing.T) {
	t.Parallel()

	values, err := collectFiles(t, map[string]string{
		"a.prom": "too_large 1\n" + strings.Repeat("#\n", maxFileSize/2),
		"b.prom": "other_file 3\n",
	})
	require.ErrorContains(t, err, "a.prom")
	require.ErrorContains(t, err, "file is larger than")
	require.Equal(t, map[string]float64{
		"other_file":                            3,
		"windows_textfile_mtime_seconds/b.prom": 1,
	}, values)
}

func TestMaxSizeReader(t *testing.T) {
	t.Parallel()

	content := []byte("0123456789")

	for _, limit := range []int64{10, 11} {
		got, err := io.ReadAll(&maxSizeReader{r: iotest.OneByteReader(bytes.NewReader(content)), remaining: limit})
		require.NoError(t, err)
		require.Equal(t, content, got)
	}

	got, err := io.ReadAll(&maxSizeReader{r: bytes.NewReader(content), remaining: 9})
	require.ErrorContains(t, err, "file is larger than")
	require.Equal(t, content[:9], got)
}

// collectFiles returns the values of all collected series, by metric name and first label value.
func collectFiles(t *testing.T, files map[string]string) (map[string]float64, error) {
	t.Helper()

	directory := t.TempDir()
	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(directory, name), []byte(content), 0o600))
	}

	mTime := 1.0

	c := New(&Config{TextFileDirectories: []string{directory}})
	c.mTime = &mTime
	require.NoError(t, c.Build(slog.New(slog.DiscardHandler), nil))

	wrapper := &duplicateTestCollector{collector: c}
	registry := prometheus.NewRegistry()
	registry.MustRegister(wrapper)

	families, err := registry.Gather()
	require.NoError(t, err)

	values := make(map[string]float64)

	for _, family := range families {
		for _, metric := range family.GetMetric() {
			key := family.GetName()
			if labels := metric.GetLabel(); len(labels) > 0 {
				key += "/" + labels[0].GetValue()
			}

			values[key] = metric.GetUntyped().GetValue() + metric.GetGauge().GetValue()
		}
	}

	return values, wrapper.err
}
