// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package file

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alecthomas/kingpin/v2"
	"github.com/bmatcuk/doublestar/v4"
	"github.com/prometheus-community/windows_exporter/internal/headers/win32"
	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/internal/types"
	"github.com/prometheus-community/windows_exporter/internal/utils/recovery"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sys/windows"
)

const Name = "file"

type Config struct {
	FilePatterns []string `yaml:"file-patterns"`
}

//nolint:gochecknoglobals
var ConfigDefaults = Config{
	FilePatterns: []string{},
}

// A Collector is a Prometheus Collector for collecting file times.
type Collector struct {
	config Config

	// filePatterns are the configured patterns without repetitions.
	filePatterns []string

	logger    *slog.Logger
	fileMTime *prometheus.Desc
	fileSize  *prometheus.Desc
}

func New(config *Config) *Collector {
	if config == nil {
		config = &ConfigDefaults
	}

	if config.FilePatterns == nil {
		config.FilePatterns = ConfigDefaults.FilePatterns
	}

	c := &Collector{
		config: *config,
	}

	return c
}

func NewWithFlags(app *kingpin.Application) *Collector {
	c := &Collector{
		config: ConfigDefaults,
	}

	var filePatterns string

	app.Flag(
		"collector.file.file-patterns",
		"Comma-separated list of file patterns. Commas inside of braces, like in `*.{log,txt}`, belong to the pattern. Each pattern is a glob pattern that can contain `*`, `?`, and `**` (recursive). See https://github.com/bmatcuk/doublestar#patterns",
	).Default(strings.Join(ConfigDefaults.FilePatterns, ",")).StringVar(&filePatterns)

	app.Action(func(*kingpin.ParseContext) error {
		c.config.FilePatterns = append(c.config.FilePatterns, splitPatterns(filePatterns)...)

		return nil
	})

	return c
}

// splitPatterns splits a comma-separated list of patterns and drops empty ones.
// A comma inside of {alternatives} or a [character class] belongs to the pattern.
func splitPatterns(list string) []string {
	var (
		patterns []string
		start    int
		depth    int
	)

	add := func(pattern string) {
		if pattern != "" {
			patterns = append(patterns, pattern)
		}
	}

	for i := 0; i < len(list); i++ {
		switch list[i] {
		case '[':
			// A ] directly after the opening bracket or its negation is a literal.
			first := i + 1
			if first < len(list) && (list[first] == '!' || list[first] == '^') {
				first++
			}

			// Without a closing bracket the pattern is invalid, so its extent doesn't matter.
			if first < len(list) {
				if end := strings.IndexByte(list[first+1:], ']'); end >= 0 {
					i = first + 1 + end
				}
			}
		case '{':
			depth++
		case '}':
			// Like for doublestar, a brace without an opening one is a literal.
			depth = max(depth-1, 0)
		case ',':
			if depth == 0 {
				add(list[start:i])

				start = i + 1
			}
		}
	}

	add(list[start:])

	return patterns
}

func (c *Collector) GetName() string {
	return Name
}

func (c *Collector) Close() error {
	return nil
}

func (c *Collector) Build(logger *slog.Logger, _ *mi.Session) error {
	c.logger = logger.With(slog.String("collector", Name))

	c.logger.Info("file collector is in an experimental state! It may subject to change.")

	c.fileMTime = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "mtime_timestamp_seconds"),
		"File modification time",
		[]string{"file", "pattern"},
		nil,
	)

	c.fileSize = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "size_bytes"),
		"File size",
		[]string{"file", "pattern"},
		nil,
	)

	c.filePatterns = make([]string, 0, len(c.config.FilePatterns))

	for _, filePattern := range c.config.FilePatterns {
		if filePattern == "" || slices.Contains(c.filePatterns, filePattern) {
			continue
		}

		if !doublestar.ValidatePattern(filepath.ToSlash(filePattern)) {
			return fmt.Errorf("invalid glob pattern: %s", filePattern)
		}

		c.filePatterns = append(c.filePatterns, filePattern)
	}

	return nil
}

// Collect sends the metric values for each metric
// to the provided prometheus Metric channel.
func (c *Collector) Collect(ch chan<- prometheus.Metric, _ time.Duration) error {
	var g recovery.Group

	for _, filePattern := range c.filePatterns {
		g.Go(func() error {
			if err := c.collectGlobFilePath(ch, filePattern); err != nil {
				return fmt.Errorf("failed collecting metrics for file pattern %s: %w", filePattern, err)
			}

			return nil
		})
	}

	return g.Wait()
}

func (c *Collector) collectGlobFilePath(ch chan<- prometheus.Metric, filePattern string) error {
	basePath, pattern := doublestar.SplitPattern(filepath.ToSlash(filePattern))

	// SplitPattern returns "C:" for C:\*.log. Joined with a file name, that is
	// a path relative to the current directory of the drive, not to its root.
	if strings.HasSuffix(basePath, ":") && filepath.VolumeName(basePath) == basePath {
		basePath += "/"
	}

	basePathFS := dirFS{FS: os.DirFS(basePath), root: basePath, logger: c.logger}

	// GlobWalk visits a file once for every way the pattern matches it, which
	// can be more than one with several `**` or overlapping alternatives.
	seen := make(map[string]string)

	options := []doublestar.GlobOption{doublestar.WithFilesOnly(), doublestar.WithCaseInsensitive(), doublestar.WithFailOnIOErrors()}

	// A link can point to a directory above it, so a recursive walk that follows
	// links can visit the same files again and again. Windows itself has such
	// junctions, for example C:\ProgramData\Application Data, and denies to list
	// them. Links before the first wildcard are still followed.
	if strings.Contains(pattern, "**") {
		options = append(options, doublestar.WithNoFollow())
	}

	// WithFailOnIOErrors reports unreadable directories instead of silently
	// skipping them, so the collector is marked as failed. Paths that do not
	// exist still count as patterns without matches.
	err := doublestar.GlobWalk(basePathFS, pattern, func(path string, d fs.DirEntry) error {
		filePath := filepath.Join(basePath, path)

		fileLabel := win32.ValidString(filePath)

		if seenPath, ok := seen[fileLabel]; ok {
			if seenPath != filePath {
				c.logger.Warn("skipping file, its name can't be told apart from another file",
					slog.String("file", fileLabel),
				)
			}

			return nil
		}

		seen[fileLabel] = filePath

		fileInfo, err := os.Stat(filePath)
		if err != nil {
			c.logger.Warn("failed to stat file",
				slog.String("file", filePath),
				slog.Any("err", err),
			)

			return nil
		}

		// With WithNoFollow, WithFilesOnly doesn't leave out links to directories.
		if fileInfo.IsDir() {
			return nil
		}

		ch <- prometheus.MustNewConstMetric(
			c.fileMTime,
			prometheus.GaugeValue,
			float64(fileInfo.ModTime().UTC().UnixMicro())/1e6,
			fileLabel,
			filePattern,
		)

		ch <- prometheus.MustNewConstMetric(
			c.fileSize,
			prometheus.GaugeValue,
			float64(fileInfo.Size()),
			fileLabel,
			filePattern,
		)

		return nil
	}, options...)
	if err != nil {
		return fmt.Errorf("failed to glob: %w", err)
	}

	return nil
}

// dirFS is [os.DirFS] that also reads directories and files whose name is not
// valid UTF-8, see [win32.ValidString]. The io/fs functions reject such paths,
// which would end the walk at the first of them.
//
// Links that deny access are skipped. Windows denies to list its compatibility
// junctions, for example C:\Users\Default User.
type dirFS struct {
	fs.FS

	root   string
	logger *slog.Logger
}

func (d dirFS) ReadDir(name string) ([]fs.DirEntry, error) {
	var (
		entries []fs.DirEntry
		err     error
	)

	path := filepath.Join(d.root, name)

	if utf8.ValidString(name) {
		entries, err = fs.ReadDir(d.FS, name)
	} else {
		entries, err = os.ReadDir(path)
	}

	if d.isDeniedLink(name, err) {
		return nil, nil
	}

	return entries, err
}

// isLink reports whether path is a symbolic link, a junction or a mounted folder.
// It reads the entry of the parent directory, because os.Lstat opens the link,
// which can be denied as well.
func isLink(path string) bool {
	// Set in the reparse tag if the file stands for another one, see
	// IsReparseTagNameSurrogate.
	const nameSurrogate = 0x20000000

	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}

	var data windows.Win32finddata

	handle, err := windows.FindFirstFile(pathPtr, &data)
	if err != nil {
		return false
	}

	_ = windows.FindClose(handle)

	return data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && data.Reserved0&nameSurrogate != 0
}

func (d dirFS) Stat(name string) (fs.FileInfo, error) {
	var (
		info fs.FileInfo
		err  error
	)

	if utf8.ValidString(name) {
		info, err = fs.Stat(d.FS, name)
	} else {
		info, err = os.Stat(filepath.Join(d.root, name))
	}

	if d.isDeniedLink(name, err) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}

	return info, err
}

// isDeniedLink reports whether err is a denied access to a link. The directory
// that the pattern starts with is named by the user, so its error is kept.
func (d dirFS) isDeniedLink(name string, err error) bool {
	if name == "." || !errors.Is(err, fs.ErrPermission) {
		return false
	}

	path := filepath.Join(d.root, name)
	if !isLink(path) {
		return false
	}

	d.logger.Debug("skipping link, access denied",
		slog.String("path", win32.ValidString(path)),
		slog.Any("err", err),
	)

	return true
}
