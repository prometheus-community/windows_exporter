// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package file_test

import (
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/collector/file"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func BenchmarkCollector(b *testing.B) {
	testutils.FuncBenchmarkCollector(b, file.Name, file.NewWithFlags)
}

func TestCollector(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.txt")
	content := []byte("windows_exporter test")
	require.NoError(t, os.WriteFile(path, content, 0o600))

	metrics := testutils.TestCollector(t, file.New, &file.Config{
		FilePatterns: []string{path},
	})
	require.Contains(t, metrics, "windows_file_size_bytes")
	require.Len(t, metrics["windows_file_size_bytes"].GetMetric(), 1)
	require.InDelta(t, len(content), metrics["windows_file_size_bytes"].GetMetric()[0].GetGauge().GetValue(), 0)
	require.Contains(t, metrics, "windows_file_mtime_timestamp_seconds")
	require.Positive(t, metrics["windows_file_mtime_timestamp_seconds"].GetMetric()[0].GetGauge().GetValue())
}

// TestCollectorDuplicateMatches checks that a file is exported once per pattern,
// even if the pattern matches it in several ways or is configured repeatedly.
func TestCollectorDuplicateMatches(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	nested := filepath.Join(directory, "s", "s")
	require.NoError(t, os.MkdirAll(nested, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(nested, "f.log"), []byte("content"), 0o600))

	for _, tc := range []struct {
		name     string
		patterns []string
		count    int
	}{
		{name: "two recursive wildcards", patterns: []string{"**/s/**/*.log"}, count: 1},
		{name: "overlapping alternatives", patterns: []string{"{s,**}/**/*.log"}, count: 1},
		{name: "repeated pattern", patterns: []string{"**/*.log", "**/*.log"}, count: 1},
		{name: "different patterns", patterns: []string{"**/*.log", "**/f.*"}, count: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			patterns := make([]string, 0, len(tc.patterns))
			for _, pattern := range tc.patterns {
				patterns = append(patterns, filepath.Join(directory, pattern))
			}

			metrics := testutils.TestCollector(t, file.New, &file.Config{FilePatterns: patterns})
			require.Contains(t, metrics, "windows_file_size_bytes")
			require.Len(t, metrics["windows_file_size_bytes"].GetMetric(), tc.count)
		})
	}
}

func TestCollectorPatterns(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(directory, "first.txt"), []byte("first"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(directory, "second.log"), []byte("second"), 0o600))

	for _, tc := range []struct {
		name    string
		pattern string
		count   int
	}{
		{name: "all files", pattern: "*", count: 2},
		{name: "extension", pattern: "*.txt", count: 1},
		{name: "case insensitive", pattern: "FIRST.TXT", count: 1},
		{name: "missing file", pattern: "missing.txt", count: 0},
		{name: "missing directory", pattern: filepath.Join("missing", "*.txt"), count: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			metrics := testutils.TestCollector(t, file.New, &file.Config{
				FilePatterns: []string{filepath.Join(directory, tc.pattern)},
			})
			if tc.count == 0 {
				require.Empty(t, metrics)

				return
			}

			require.Contains(t, metrics, "windows_file_size_bytes")
			require.Len(t, metrics["windows_file_size_bytes"].GetMetric(), tc.count)
		})
	}
}

// TestCollectorDriveRoot checks patterns directly below a drive root. The
// temporary directory is mapped to a free drive letter to control its content.
func TestCollectorDriveRoot(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(directory, "sub"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(directory, "first.txt"), []byte("first"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(directory, "sub", "second.txt"), []byte("second"), 0o600))

	drive := mapFreeDrive(t, directory)

	for _, tc := range []struct {
		name    string
		pattern string
		files   []string
	}{
		{name: "literal", pattern: `\first.txt`, files: []string{`\first.txt`}},
		{name: "wildcard", pattern: `\*.txt`, files: []string{`\first.txt`}},
		{name: "recursive", pattern: `\**\*.txt`, files: []string{`\first.txt`, `\sub\second.txt`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			metrics := testutils.TestCollector(t, file.New, &file.Config{
				FilePatterns: []string{drive + tc.pattern},
			})
			require.Contains(t, metrics, "windows_file_size_bytes")

			var files []string

			for _, metric := range metrics["windows_file_size_bytes"].GetMetric() {
				for _, label := range metric.GetLabel() {
					if label.GetName() == "file" {
						files = append(files, strings.TrimPrefix(label.GetValue(), drive))
					}
				}
			}

			require.ElementsMatch(t, tc.files, files)
		})
	}
}

// mapFreeDrive maps directory to an unused drive letter for the duration of
// the test, like the subst command, and returns the drive, for example "Z:".
func mapFreeDrive(t *testing.T, directory string) string {
	t.Helper()

	used, err := windows.GetLogicalDrives()
	require.NoError(t, err)

	target, err := windows.UTF16PtrFromString(directory)
	require.NoError(t, err)

	for letter := 'Z'; letter >= 'D'; letter-- {
		if used&(1<<(letter-'A')) != 0 {
			continue
		}

		drive := string(letter) + ":"

		device, err := windows.UTF16PtrFromString(drive)
		require.NoError(t, err)
		require.NoError(t, windows.DefineDosDevice(0, device, target))

		t.Cleanup(func() {
			require.NoError(t, windows.DefineDosDevice(windows.DDD_REMOVE_DEFINITION, device, target))
		})

		return drive
	}

	t.Skip("no free drive letter")

	return ""
}

// TestCollectUnreadableDirectory verifies that a pattern whose directory cannot
// be read makes Collect return an error, so the collector is reported as failed
// instead of silently exporting nothing, while other patterns are still collected.
func TestCollectUnreadableDirectory(t *testing.T) {
	t.Parallel()

	unreadable := t.TempDir()
	denyAllAccess(t, unreadable)

	readable := filepath.Join(t.TempDir(), "readable.txt")
	require.NoError(t, os.WriteFile(readable, []byte("readable"), 0o600))

	c := file.New(&file.Config{
		FilePatterns: []string{filepath.Join(unreadable, "*.txt"), readable},
	})
	require.NoError(t, c.Build(slog.New(slog.DiscardHandler), nil))

	ch := make(chan prometheus.Metric, 10)
	err := c.Collect(ch, 0)
	close(ch)

	require.ErrorIs(t, err, fs.ErrPermission)
	require.ErrorContains(t, err, unreadable)
	require.Len(t, ch, 2, "metrics of the readable pattern must still be exported")
}

// denyAllAccess replaces the DACL of path with an empty, protected one, so it
// can no longer be read. As the owner, the test keeps the right to change the
// DACL, which the cleanup uses to restore access so the directory can be removed.
func denyAllAccess(t *testing.T, path string) {
	t.Helper()

	original, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	require.NoError(t, err)

	originalDACL, _, err := original.DACL()
	require.NoError(t, err)

	denyAll, err := windows.SecurityDescriptorFromString("D:P")
	require.NoError(t, err)

	denyAllDACL, _, err := denyAll.DACL()
	require.NoError(t, err)

	require.NoError(t, windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, denyAllDACL, nil))

	t.Cleanup(func() {
		require.NoError(t, windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION, nil, nil, originalDACL, nil))
	})

	if _, err := os.ReadDir(path); err == nil {
		t.Skip("directory is still readable with an empty DACL, e.g. because the backup privilege is enabled")
	}
}
