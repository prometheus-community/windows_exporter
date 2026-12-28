// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package textfile

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/alecthomas/kingpin/v2"
	"github.com/prometheus-community/windows_exporter/internal/headers/win32"
	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/internal/types"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

const Name = "textfile"

// maxFileSize is the size in bytes up to which a file is read.
const maxFileSize = 32 << 20

// fallbackHelp is the HELP text of a metric family that no file documents.
const fallbackHelp = "Metric read from textfile collector"

type Config struct {
	TextFileDirectories []string `yaml:"directories"`
}

//nolint:gochecknoglobals
var ConfigDefaults = Config{
	TextFileDirectories: []string{getDefaultPath()},
}

type Collector struct {
	config Config
	logger *slog.Logger

	// Only set for testing to get predictable output.
	mTime *float64

	modTimeDesc *prometheus.Desc
}

func New(config *Config) *Collector {
	if config == nil {
		config = &ConfigDefaults
	}

	if config.TextFileDirectories == nil {
		config.TextFileDirectories = ConfigDefaults.TextFileDirectories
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

	var textFileDirectories string

	app.Flag(
		"collector.textfile.directories",
		"Directory or Directories to read text files with metrics from.",
	).Default(strings.Join(ConfigDefaults.TextFileDirectories, ",")).StringVar(&textFileDirectories)

	app.Action(func(*kingpin.ParseContext) error {
		c.config.TextFileDirectories = strings.Split(textFileDirectories, ",")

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

	c.logger.Info("textfile directories: " + strings.Join(c.config.TextFileDirectories, ","))

	c.modTimeDesc = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, "textfile", "mtime_seconds"),
		"Unixtime mtime of textfiles successfully read.",
		[]string{"file"},
		nil,
	)

	return nil
}

// Given a slice of metric families, determine if any two entries are duplicates.
// Duplicates will be detected where the metric name, labels and label values are identical.
// Labels with an empty value are ignored, because convertMetricFamily adds missing labels
// with an empty value, and Prometheus treats them as absent.
func duplicateMetricEntry(metricFamilies []*dto.MetricFamily) bool {
	seen := make(map[string]struct{})

	for _, metricFamily := range metricFamilies {
		for _, metric := range metricFamily.GetMetric() {
			key := seriesKey(metricFamily.GetName(), metric.GetLabel())

			if _, ok := seen[key]; ok {
				return true
			}

			seen[key] = struct{}{}
		}
	}

	return false
}

// seriesKey returns a key that identifies a series by its metric name and its non-empty labels,
// independent of the label order.
func seriesKey(metricName string, labelPairs []*dto.LabelPair) string {
	labels := make(map[string]string, len(labelPairs))

	for _, label := range labelPairs {
		if label.GetValue() != "" {
			labels[label.GetName()] = label.GetValue()
		}
	}

	var sb strings.Builder

	sb.WriteString(metricName)

	// The separator byte is not valid UTF-8, so it can't be part of a label name or value.
	for _, name := range slices.Sorted(maps.Keys(labels)) {
		sb.WriteByte(model.SeparatorByte)
		sb.WriteString(name)
		sb.WriteByte(model.SeparatorByte)
		sb.WriteString(labels[name])
	}

	return sb.String()
}

// convertMetricFamily converts all metrics of a family, or none of them. The parser accepts names that
// client_golang rejects, such as label names that start with two underscores.
func convertMetricFamily(metricFamily *dto.MetricFamily) ([]prometheus.Metric, error) {
	metrics := make([]prometheus.Metric, 0, len(metricFamily.GetMetric()))

	allLabelNames := map[string]struct{}{}

	for _, metric := range metricFamily.GetMetric() {
		labels := metric.GetLabel()
		for _, label := range labels {
			if _, ok := allLabelNames[label.GetName()]; !ok {
				allLabelNames[label.GetName()] = struct{}{}
			}
		}
	}

	for _, metric := range metricFamily.GetMetric() {
		labels := metric.GetLabel()

		var names []string

		var values []string

		for _, label := range labels {
			names = append(names, label.GetName())
			values = append(values, label.GetValue())
		}

		for k := range allLabelNames {
			if !slices.Contains(names, k) {
				names = append(names, k)
				values = append(values, "")
			}
		}

		desc := prometheus.NewDesc(metricFamily.GetName(), metricFamily.GetHelp(), names, nil)

		var (
			constMetric prometheus.Metric
			err         error
		)

		switch metricFamily.GetType() {
		case dto.MetricType_COUNTER:
			constMetric, err = prometheus.NewConstMetric(desc, prometheus.CounterValue, metric.GetCounter().GetValue(), values...)
		case dto.MetricType_GAUGE:
			constMetric, err = prometheus.NewConstMetric(desc, prometheus.GaugeValue, metric.GetGauge().GetValue(), values...)
		case dto.MetricType_UNTYPED:
			constMetric, err = prometheus.NewConstMetric(desc, prometheus.UntypedValue, metric.GetUntyped().GetValue(), values...)
		case dto.MetricType_SUMMARY:
			quantiles := map[float64]float64{}
			for _, q := range metric.GetSummary().GetQuantile() {
				quantiles[q.GetQuantile()] = q.GetValue()
			}

			constMetric, err = prometheus.NewConstSummary(
				desc,
				metric.GetSummary().GetSampleCount(),
				metric.GetSummary().GetSampleSum(),
				quantiles, values...,
			)
		case dto.MetricType_HISTOGRAM:
			buckets := map[float64]uint64{}
			for _, b := range metric.GetHistogram().GetBucket() {
				buckets[b.GetUpperBound()] = b.GetCumulativeCount()
			}

			constMetric, err = prometheus.NewConstHistogram(
				desc,
				metric.GetHistogram().GetSampleCount(),
				metric.GetHistogram().GetSampleSum(),
				buckets, values...,
			)
		default:
			err = fmt.Errorf("unknown metric type %s", metricFamily.GetType())
		}

		if err != nil {
			return nil, err
		}

		metrics = append(metrics, constMetric)
	}

	return metrics, nil
}

func (c *Collector) exportMTimes(modTimes map[string]time.Time, ch chan<- prometheus.Metric) {
	// Export the mtimes of the successful files.
	if len(modTimes) > 0 {
		// Sorting is needed for predictable output comparison in tests.
		filenames := make([]string, 0, len(modTimes))
		for filename := range modTimes {
			filenames = append(filenames, filename)
		}

		sort.Strings(filenames)

		for _, filename := range filenames {
			modTime := float64(modTimes[filename].UnixNano() / 1e9)
			if c.mTime != nil {
				modTime = *c.mTime
			}

			ch <- prometheus.MustNewConstMetric(c.modTimeDesc, prometheus.GaugeValue, modTime, filename)
		}
	}
}

// maxSizeReader returns an error as soon as r has more than the remaining bytes. It counts what it reads,
// because a file can grow after its size was checked.
type maxSizeReader struct {
	r         io.Reader
	remaining int64
}

func (m *maxSizeReader) Read(p []byte) (int, error) {
	if m.remaining <= 0 {
		var probe [1]byte

		n, err := m.r.Read(probe[:])
		if n > 0 {
			return 0, fmt.Errorf("file is larger than %d bytes", maxFileSize)
		}

		return 0, err
	}

	if int64(len(p)) > m.remaining {
		p = p[:m.remaining]
	}

	n, err := m.r.Read(p)
	m.remaining -= int64(n)

	return n, err
}

type carriageReturnFilteringReader struct {
	r io.Reader
}

// Read returns data from the underlying io.Reader, but with \r filtered out.
func (cr carriageReturnFilteringReader) Read(p []byte) (int, error) {
	buf := make([]byte, len(p))

	n, err := cr.r.Read(buf)
	if err != nil && err != io.EOF {
		return n, err
	}

	pi := 0

	for i := range n {
		if buf[i] != '\r' {
			p[pi] = buf[i]
			pi++
		}
	}

	return pi, err
}

// Collect implements the Collector interface.
func (c *Collector) Collect(ch chan<- prometheus.Metric, _ time.Duration) error {
	mTimes := map[string]time.Time{}

	var families []convertedFamily

	seriesFiles := make(map[string]string)
	metadata := make(map[string]*familyMetadata)

	errs := make([]error, 0)

	// Iterate over files and accumulate their metrics.
	for _, directory := range c.config.TextFileDirectories {
		// WalkDir does not follow a link as root, such as a junction or a mounted
		// folder, unless the path ends with a separator.
		root := directory
		if isDirectoryLink(directory) {
			root += string(filepath.Separator)
		}

		err := filepath.WalkDir(root, func(path string, dirEntry os.DirEntry, err error) error {
			if err != nil {
				// Without an entry, the configured directory itself is not available.
				if dirEntry == nil {
					return fmt.Errorf("error reading directory: %w", err)
				}

				// Go on with the files that can be read.
				errs = append(errs, fmt.Errorf("error reading directory %q: %w", path, err))

				return nil
			}

			if dirEntry.IsDir() || !strings.HasSuffix(dirEntry.Name(), ".prom") {
				return nil
			}

			c.logger.Debug("Processing file: " + path)

			families_array, err := scrapeFile(path, c.logger)
			if err != nil {
				errs = append(errs, fmt.Errorf("error scraping file %q: %w", path, err))

				return nil
			}

			fileInfo, err := os.Stat(path)
			if err != nil {
				errs = append(errs, fmt.Errorf("error reading file info %q: %w", path, err))

				return nil
			}

			fileName := win32.ValidString(fileInfo.Name())

			if _, hasName := mTimes[fileName]; hasName {
				errs = append(errs, fmt.Errorf("duplicate filename detected: %q", path))

				return nil
			}

			fileHasErrors := false

			for _, family := range families_array {
				if first, exists := metadata[family.GetName()]; exists && first.metricType != family.GetType() {
					errs = append(errs, fmt.Errorf("conflicting types of metric %q: %s in %q and %s in %q",
						family.GetName(), first.metricType, first.typeFile, family.GetType(), path,
					))
					fileHasErrors = true

					continue
				}

				uniqueMetrics := family.GetMetric()[:0]

				for _, metric := range family.GetMetric() {
					if previousFile, exists := seriesFiles[seriesKey(family.GetName(), metric.GetLabel())]; exists {
						errs = append(errs, fmt.Errorf("duplicate metric %q with labels %v in %q and %q", family.GetName(), metric.GetLabel(), previousFile, path))
						fileHasErrors = true

						continue
					}

					uniqueMetrics = append(uniqueMetrics, metric)
				}

				if len(uniqueMetrics) == 0 {
					continue
				}

				family.Metric = uniqueMetrics

				help := family.GetHelp()
				if help == "" {
					family.Help = new(fallbackHelp)
				}

				familyMetrics, err := convertMetricFamily(family)
				if err != nil {
					errs = append(errs, fmt.Errorf("error converting metric %q in %q: %w", family.GetName(), path, err))
					fileHasErrors = true

					continue
				}

				// Only exported series count as duplicates, so a skipped family does not block another file.
				for _, metric := range uniqueMetrics {
					seriesFiles[seriesKey(family.GetName(), metric.GetLabel())] = path
				}

				if err := mergeMetadata(metadata, family, help, path); err != nil {
					errs = append(errs, err)
				}

				families = append(families, convertedFamily{family: family, metrics: familyMetrics})
			}

			if !fileHasErrors {
				mTimes[fileName] = fileInfo.ModTime()
			}

			return nil
		})
		if err != nil && directory != "" {
			errs = append(errs, fmt.Errorf("error reading textfile directory %q: %w", directory, err))
		}
	}

	c.exportMTimes(mTimes, ch)

	for _, converted := range families {
		family, familyMetrics := converted.family, converted.metrics

		// Another file can determine the HELP text, even one that was read later.
		if help := cmp.Or(metadata[family.GetName()].help, fallbackHelp); help != family.GetHelp() {
			family.Help = &help

			var err error

			familyMetrics, err = convertMetricFamily(family)
			if err != nil {
				errs = append(errs, fmt.Errorf("error converting metric %q: %w", family.GetName(), err))

				continue
			}
		}

		for _, metric := range familyMetrics {
			ch <- metric
		}
	}

	return errors.Join(errs...)
}

// isDirectoryLink reports whether path itself is a link to a directory or to a
// target that is not available, so that reading it returns an error.
func isDirectoryLink(path string) bool {
	entry, err := os.Lstat(path)
	if err != nil || entry.IsDir() {
		return false
	}

	target, err := os.Stat(path)

	return err != nil || target.IsDir()
}

// convertedFamily is a metric family of one file and its converted metrics.
type convertedFamily struct {
	family  *dto.MetricFamily
	metrics []prometheus.Metric
}

// familyMetadata is the metadata that all files of a metric family share. The
// registry drops samples whose HELP or type differs from the first ones.
type familyMetadata struct {
	metricType dto.MetricType
	typeFile   string
	// help is empty until a file with a HELP line is read.
	help     string
	helpFile string
}

// mergeMetadata records the metadata of a family read from path. help is the text
// of that file, or empty if it has none; such a file uses the HELP of the other
// files. If the HELP texts differ, the first one is used for all samples, and the
// conflict is returned as error.
func mergeMetadata(metadata map[string]*familyMetadata, family *dto.MetricFamily, help, path string) error {
	merged, exists := metadata[family.GetName()]
	if !exists {
		merged = &familyMetadata{metricType: family.GetType(), typeFile: path}
		metadata[family.GetName()] = merged
	}

	switch {
	case help == "" || help == merged.help:
		return nil
	case merged.help == "":
		merged.help, merged.helpFile = help, path

		return nil
	default:
		return fmt.Errorf("conflicting HELP of metric %q in %q and %q, using the first one", family.GetName(), merged.helpFile, path)
	}
}

func scrapeFile(path string, logger *slog.Logger) ([]*dto.MetricFamily, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}

	defer func() {
		if err := file.Close(); err != nil {
			logger.Warn("error closing file "+path,
				slog.Any("err", err),
			)
		}
	}()

	r := bufio.NewReader(carriageReturnFilteringReader{r: &maxSizeReader{r: file, remaining: maxFileSize}})
	if err := skipUTF8BOM(r); err != nil {
		return nil, err
	}

	parsedFamilies, err := parseMetricFamilies(r)
	if err != nil {
		return nil, err
	}

	// Use temporary array to check for duplicates
	families_array := make([]*dto.MetricFamily, 0, len(parsedFamilies))

	for _, mf := range parsedFamilies {
		families_array = append(families_array, mf)

		for _, m := range mf.GetMetric() {
			if m.TimestampMs != nil {
				return nil, errors.New("textfile contains unsupported client-side timestamps")
			}
		}
	}

	// If duplicate metrics are detected in a *single* file, skip processing of file metrics
	if duplicateMetricEntry(families_array) {
		return nil, errors.New("duplicate metrics detected")
	}

	return families_array, nil
}

// parseMetricFamilies parses the text format. The parser panics on some malformed input, which must not stop
// the collection of the other files.
func parseMetricFamilies(r io.Reader) (_ map[string]*dto.MetricFamily, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic while parsing: %v", p)
		}
	}()

	parser := expfmt.NewTextParser(model.UTF8Validation)

	return parser.TextToMetricFamilies(r)
}

func getDefaultPath() string {
	execPath, _ := os.Executable()

	return filepath.Join(filepath.Dir(execPath), "textfile_inputs")
}
