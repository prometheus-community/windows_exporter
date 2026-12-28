// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package textfile

import (
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/utils/testutils/testacl"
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

// TestCollectUnreadableSubdirectory checks that a subdirectory without read
// access is reported but does not hide the files that follow it.
func TestCollectUnreadableSubdirectory(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(directory, "a.prom"), []byte("probe{source=\"a\"} 1\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(directory, "z.prom"), []byte("probe{source=\"z\"} 1\n"), 0o600))

	unreadable := filepath.Join(directory, "m")
	require.NoError(t, os.Mkdir(unreadable, 0o700))
	testacl.DenyAll(t, unreadable)

	files, err := collectProbes(t, directory)
	require.ErrorIs(t, err, fs.ErrPermission)
	require.ErrorContains(t, err, strconv.Quote(unreadable))
	require.ElementsMatch(t, []string{"a.prom", "z.prom"}, files)
}

// TestCollectMissingDirectory checks that a missing directory is an error.
func TestCollectMissingDirectory(t *testing.T) {
	t.Parallel()

	files, err := collectProbes(t, filepath.Join(t.TempDir(), "missing"))
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.Empty(t, files)
}

// TestCollectInvalidUTF16FileName checks that a file name with an unpaired
// surrogate, which NTFS accepts, does not stop the collector.
func TestCollectInvalidUTF16FileName(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	// An unpaired high surrogate, 0xD83D, as Go decodes it.
	require.NoError(t, os.WriteFile(filepath.Join(directory, "a\xed\xa0\xbd.prom"), []byte("probe_a 1\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(directory, "b.prom"), []byte("probe_b 1\n"), 0o600))

	files, err := collectProbes(t, directory)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"a\uFFFD.prom", "b.prom"}, files)
}
