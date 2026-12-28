// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package file

import (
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
		"Comma-separated list of file patterns. Each pattern is a glob pattern that can contain `*`, `?`, and `**` (recursive). See https://github.com/bmatcuk/doublestar#patterns",
	).Default(strings.Join(ConfigDefaults.FilePatterns, ",")).StringVar(&filePatterns)

	app.Action(func(*kingpin.ParseContext) error {
		for p := range strings.SplitSeq(filePatterns, ",") {
			if p != "" {
				c.config.FilePatterns = append(c.config.FilePatterns, p)
			}
		}

		return nil
	})

	return c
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

	basePathFS := dirFS{FS: os.DirFS(basePath), root: basePath}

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
type dirFS struct {
	fs.FS

	root string
}

func (d dirFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if utf8.ValidString(name) {
		return fs.ReadDir(d.FS, name)
	}

	return os.ReadDir(filepath.Join(d.root, name))
}

func (d dirFS) Stat(name string) (fs.FileInfo, error) {
	if utf8.ValidString(name) {
		return fs.Stat(d.FS, name)
	}

	return os.Stat(filepath.Join(d.root, name))
}
