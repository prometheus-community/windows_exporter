// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package file_test

import (
	"context"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/kingpin/v2"
	"github.com/prometheus-community/windows_exporter/internal/collector/file"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils/testacl"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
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
	testacl.DenyAll(t, unreadable)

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

// TestCollectorDirectoryLinks checks that a recursive pattern does not follow a
// junction to a directory above it, while other patterns still follow links.
func TestCollectorDirectoryLinks(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	loop := filepath.Join(logs, "loop.log")

	require.NoError(t, os.Mkdir(logs, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(logs, "a.log"), []byte("test"), 0o600))

	output, err := exec.CommandContext(t.Context(), "cmd.exe", "/c", "mklink", "/J", loop, dir).CombinedOutput()
	require.NoError(t, err, string(output))

	for _, tc := range []struct {
		pattern  string
		expected string
	}{
		{pattern: filepath.Join(dir, "**", "*.log"), expected: filepath.Join(logs, "a.log")},
		{pattern: filepath.Join(loop, "**", "*.log"), expected: filepath.Join(loop, "logs", "a.log")},
		{pattern: filepath.Join(logs, "*", "logs", "a.log"), expected: filepath.Join(loop, "logs", "a.log")},
	} {
		metrics := testutils.TestCollector(t, file.New, &file.Config{FilePatterns: []string{tc.pattern}})

		var files []string

		for _, metric := range metrics["windows_file_size_bytes"].GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "file" {
					files = append(files, label.GetValue())
				}
			}
		}

		require.Equal(t, []string{tc.expected}, files, tc.pattern)
	}
}

// TestCollectorInvalidUTF16Names checks that names with an unpaired surrogate,
// which NTFS accepts, neither stop the walk nor hide other files.
func TestCollectorInvalidUTF16Names(t *testing.T) {
	dir := t.TempDir()
	// An unpaired high surrogate, 0xD83D, as Go decodes it.
	const surrogate = "\xed\xa0\xbd"

	broken := filepath.Join(dir, "dir"+surrogate)
	require.NoError(t, os.Mkdir(broken, 0o700))

	for _, path := range []string{
		filepath.Join(dir, "a"+surrogate+".log"),
		filepath.Join(broken, "b.log"),
		filepath.Join(dir, "z.log"),
	} {
		require.NoError(t, os.WriteFile(path, []byte("test"), 0o600))
	}

	metrics := testutils.TestCollector(t, file.New, &file.Config{FilePatterns: []string{filepath.Join(dir, "**", "*.log")}})

	var files []string

	for _, metric := range metrics["windows_file_size_bytes"].GetMetric() {
		for _, label := range metric.GetLabel() {
			if label.GetName() == "file" {
				files = append(files, label.GetValue())
			}
		}
	}

	require.ElementsMatch(t, []string{
		filepath.Join(dir, "a\uFFFD.log"),
		filepath.Join(dir, "dir\uFFFD", "b.log"),
		filepath.Join(dir, "z.log"),
	}, files)
}

// TestCollectorDeniedLink checks that a junction that denies access, such as
// C:\Users\Default User, does not stop the walk.
func TestCollectorDeniedLink(t *testing.T) {
	testacl.DisableBackupPrivileges(t)

	// List only, and list with SYNCHRONIZE, without which it can't be opened.
	// The test name is part of the temporary path, and cmd.exe splits at a comma.
	for name, rights := range map[string]string{"list": "(RD)", "open": "(S,RD)"} {
		t.Run(name, func(t *testing.T) {
			target := t.TempDir()
			users := t.TempDir()
			link := filepath.Join(users, "a link")

			require.NoError(t, os.Mkdir(filepath.Join(users, "user"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(users, "user", "a.log"), []byte("test"), 0o600))

			output, err := exec.CommandContext(t.Context(), "cmd.exe", "/c", "mklink", "/J", link, target).CombinedOutput()
			require.NoError(t, err, string(output))

			// Everyone, on the junction itself and not on its target.
			output, err = exec.CommandContext(t.Context(), "icacls.exe", link, "/deny", "*S-1-1-0:"+rights, "/L").CombinedOutput()
			require.NoError(t, err, string(output))

			t.Cleanup(func() {
				output, err := exec.CommandContext(context.WithoutCancel(t.Context()), "icacls.exe", link, "/remove:d", "*S-1-1-0", "/L").CombinedOutput()
				require.NoError(t, err, string(output))
			})

			_, err = os.ReadDir(link)
			require.ErrorIs(t, err, os.ErrPermission)

			metrics := testutils.TestCollector(t, file.New, &file.Config{FilePatterns: []string{filepath.Join(users, "*", "*.log")}})
			require.Len(t, metrics["windows_file_size_bytes"].GetMetric(), 1)
		})
	}
}

// TestFilePatternsFlag checks how the flag separates patterns.
func TestFilePatternsFlag(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	for _, name := range []string{"a.log", "b.txt", "c.csv", "d,e.dat"} {
		require.NoError(t, os.WriteFile(filepath.Join(directory, name), []byte("content"), 0o600))
	}

	for _, tc := range []struct {
		name     string
		patterns []string
		files    []string
	}{
		{name: "list", patterns: []string{"*.log", "", "*.txt"}, files: []string{"a.log", "b.txt"}},
		{name: "alternatives", patterns: []string{"*.{log,txt}"}, files: []string{"a.log", "b.txt"}},
		{name: "alternatives in a list", patterns: []string{"*.{log,txt}", "*.csv"}, files: []string{"a.log", "b.txt", "c.csv"}},
		{name: "nested alternatives", patterns: []string{"{a.{log,x},b.txt}", "*.csv"}, files: []string{"a.log", "b.txt", "c.csv"}},
		{name: "comma in a class", patterns: []string{"d[],]e.dat", "*.csv"}, files: []string{"c.csv", "d,e.dat"}},
		{name: "brace in a class", patterns: []string{"[{]*", "*.csv"}, files: []string{"c.csv"}},
		{name: "closing brace", patterns: []string{"}*", "*.csv"}, files: []string{"c.csv"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			patterns := make([]string, 0, len(tc.patterns))
			for _, pattern := range tc.patterns {
				if pattern != "" {
					pattern = filepath.Join(directory, pattern)
				}

				patterns = append(patterns, pattern)
			}

			app := kingpin.New("windows_exporter", "")
			c := file.NewWithFlags(app)

			_, err := app.Parse([]string{"--collector.file.file-patterns=" + strings.Join(patterns, ",")})
			require.NoError(t, err)
			require.NoError(t, c.Build(slog.New(slog.DiscardHandler), nil))

			ch := make(chan prometheus.Metric, 100)

			require.NoError(t, c.Collect(ch, time.Minute))
			close(ch)

			files := map[string]struct{}{}

			for metric := range ch {
				var m dto.Metric

				require.NoError(t, metric.Write(&m))

				for _, label := range m.GetLabel() {
					if label.GetName() == "file" {
						files[filepath.Base(label.GetValue())] = struct{}{}
					}
				}
			}

			require.Equal(t, tc.files, slices.Sorted(maps.Keys(files)))
		})
	}
}
