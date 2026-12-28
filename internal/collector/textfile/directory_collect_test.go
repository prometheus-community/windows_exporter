// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package textfile

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// collectProbes reads directory and returns the values of the file label of
// the mtime metric, which has one series for each file that was read.
func collectProbes(t *testing.T, directory string) ([]string, error) {
	t.Helper()

	c := New(&Config{TextFileDirectories: []string{directory}})
	require.NoError(t, c.Build(slog.New(slog.DiscardHandler), nil))

	wrapper := &helpTestCollector{collector: c}
	registry := prometheus.NewRegistry()
	registry.MustRegister(wrapper)

	families, err := registry.Gather()
	require.NoError(t, err)

	var files []string

	for _, family := range families {
		if family.GetName() != "windows_textfile_mtime_seconds" {
			continue
		}

		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "file" {
					files = append(files, label.GetValue())
				}
			}
		}
	}

	return files, wrapper.err
}

func TestCollectJunctionDirectory(t *testing.T) {
	t.Parallel()

	target := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(target, "a.prom"), []byte("probe 1\n"), 0o600))

	junction := filepath.Join(t.TempDir(), "junction")
	output, err := exec.CommandContext(t.Context(), "cmd.exe", "/c", "mklink", "/J", junction, target).CombinedOutput()
	require.NoError(t, err, string(output))

	for _, directory := range []string{target, junction, junction + `\`} {
		files, err := collectProbes(t, directory)
		require.NoError(t, err, directory)
		require.Equal(t, []string{"a.prom"}, files, directory)
	}

	require.NoError(t, os.RemoveAll(target))

	_, err = collectProbes(t, junction)
	require.ErrorIs(t, err, os.ErrNotExist, "a link without its target must not look like an empty directory")
}
