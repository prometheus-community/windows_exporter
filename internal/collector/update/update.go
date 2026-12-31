// SPDX-License-Identifier: Apache-2.0
//
// Copyright The Prometheus Authors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//go:build windows

package update

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alecthomas/kingpin/v2"
	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/internal/types"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	Name              = "update"
	maxHistoryEntries = 100
	minRetryInterval  = time.Minute
	maxRetryInterval  = 30 * time.Minute
)

type Config struct {
	Online         bool          `yaml:"online"`
	ScrapeInterval time.Duration `yaml:"scrape_interval"`
}

var ConfigDefaults = Config{
	Online:         false,
	ScrapeInterval: 6 * time.Hour,
}

var (
	ErrNoUpdates             = errors.New("pending gather update metrics")
	ErrUpdateServiceDisabled = errors.New("windows updates service is disabled")
)

type Collector struct {
	config Config

	mu          sync.RWMutex
	ctxCancelFn context.CancelFunc
	logger      *slog.Logger
	metricsBuf  []prometheus.Metric

	pendingUpdate              *prometheus.Desc
	pendingUpdateLastPublished *prometheus.Desc
	queryDurationSeconds       *prometheus.Desc
	lastScrapeMetric           *prometheus.Desc

	pendingKBInfo        *prometheus.Desc
	pendingDriverInfo    *prometheus.Desc
	installedInfo        *prometheus.Desc
	historyInfo          *prometheus.Desc
	historyTimestamp     *prometheus.Desc
	rebootRequired       *prometheus.Desc
	querySuccess         *prometheus.Desc
	lastSuccessTimestamp *prometheus.Desc
}

func New(config *Config) *Collector {
	if config == nil {
		config = &ConfigDefaults
	}
	return &Collector{config: *config}
}

func NewWithFlags(app *kingpin.Application) *Collector {
	c := &Collector{config: ConfigDefaults}
	app.Flag(
		"collector.update.online",
		"Whether to search for updates online.",
	).Default(strconv.FormatBool(ConfigDefaults.Online)).BoolVar(&c.config.Online)
	app.Flag(
		"collector.update.scrape-interval",
		"Define the interval of scraping Windows Update information.",
	).Default(ConfigDefaults.ScrapeInterval.String()).DurationVar(&c.config.ScrapeInterval)
	return c
}

func (c *Collector) Close() error {
	if c.ctxCancelFn != nil {
		c.ctxCancelFn()
	}
	return nil
}

func (c *Collector) Build(logger *slog.Logger, _ *mi.Session) error {
	c.logger = logger.With(slog.String("collector", Name))
	c.logger.Info("update collector is in an experimental state; extended Windows Update metrics are enabled")

	// Create descriptors before starting the COM worker. The worker can complete
	// its first query immediately after initialization.
	c.pendingUpdate = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "pending_info"),
		"Expose information for a single pending update item",
		[]string{"id", "revision", "category", "severity", "title"}, nil,
	)
	c.pendingUpdateLastPublished = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "pending_published_timestamp"),
		"Last deployment change timestamp for a pending update item",
		[]string{"id", "revision"}, nil,
	)
	c.queryDurationSeconds = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "scrape_query_duration_seconds"),
		"Duration of the last Windows Update API query",
		nil, nil,
	)
	c.lastScrapeMetric = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "scrape_timestamp_seconds"),
		"Timestamp of the last Windows Update collector refresh",
		nil, nil,
	)
	c.pendingKBInfo = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "pending_kb_info"),
		"KB article associated with a pending update",
		[]string{"id", "revision", "kb", "title"}, nil,
	)
	c.pendingDriverInfo = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "pending_driver_info"),
		"Driver metadata for a pending driver update",
		[]string{"id", "revision", "title", "manufacturer", "model", "provider", "hardware_id", "driver_class"}, nil,
	)
	c.installedInfo = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "installed_info"),
		"Information for an installed Windows Update",
		[]string{"id", "revision", "category", "title"}, nil,
	)
	c.historyInfo = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "history_info"),
		"Information for a recent Windows Update history entry",
		[]string{"id", "revision", "title", "operation", "result_code", "client_application"}, nil,
	)
	c.historyTimestamp = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "history_timestamp_seconds"),
		"Timestamp of a Windows Update history entry",
		[]string{"id", "revision", "operation", "result_code"}, nil,
	)
	c.rebootRequired = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "reboot_required"),
		"Whether Windows Update reports that a reboot is required",
		nil, nil,
	)
	c.querySuccess = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "query_success"),
		"Whether the most recent Windows Update collection cycle succeeded",
		nil, nil,
	)
	c.lastSuccessTimestamp = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "last_success_timestamp_seconds"),
		"Unix timestamp of the last successful Windows Update collection cycle",
		nil, nil,
	)

	ctx, cancel := context.WithCancel(context.Background())
	c.ctxCancelFn = cancel
	initErrCh := make(chan error, 1)
	go c.scheduleUpdateStatus(ctx, initErrCh)

	if err := <-initErrCh; err != nil {
		cancel()
		return fmt.Errorf("failed to initialize Windows Update collector: %w", err)
	}
	return nil
}

func (c *Collector) GetName() string { return Name }

func (c *Collector) Collect(ch chan<- prometheus.Metric) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.metricsBuf == nil {
		return ErrNoUpdates
	}
	for _, metric := range c.metricsBuf {
		ch <- metric
	}
	return nil
}

func (c *Collector) setMetrics(metrics []prometheus.Metric) {
	c.mu.Lock()
	c.metricsBuf = metrics
	c.mu.Unlock()
}

func (c *Collector) scheduleUpdateStatus(ctx context.Context, initErrCh chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED|ole.COINIT_DISABLE_OLE1DDE); err != nil {
		var oleErr *ole.OleError
		if !errors.As(err, &oleErr) || (oleErr.Code() != ole.S_OK && oleErr.Code() != 0x00000001) {
			initErrCh <- fmt.Errorf("CoInitializeEx: %w", err)
			return
		}
	}
	defer ole.CoUninitialize()

	sessionObj, err := oleutil.CreateObject("Microsoft.Update.Session")
	if err != nil {
		initErrCh <- fmt.Errorf("create Microsoft.Update.Session: %w", err)
		return
	}
	defer sessionObj.Release()

	sessionDispatch, err := sessionObj.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		initErrCh <- fmt.Errorf("query Microsoft.Update.Session IDispatch: %w", err)
		return
	}
	defer sessionDispatch.Release()

	if _, err = oleutil.PutProperty(sessionDispatch, "UserLocale", 1033); err != nil {
		initErrCh <- fmt.Errorf("set UserLocale: %w", err)
		return
	}
	if _, err = oleutil.PutProperty(sessionDispatch, "ClientApplicationID", "windows_exporter"); err != nil {
		initErrCh <- fmt.Errorf("set ClientApplicationID: %w", err)
		return
	}

	searcherVariant, err := oleutil.CallMethod(sessionDispatch, "CreateUpdateSearcher")
	if err != nil {
		initErrCh <- fmt.Errorf("create update searcher: %w", err)
		return
	}
	searcher := searcherVariant.ToIDispatch()
	if searcher == nil {
		_ = searcherVariant.Clear()
		initErrCh <- errors.New("CreateUpdateSearcher returned nil IDispatch")
		return
	}
	searcher.AddRef()
	_ = searcherVariant.Clear()
	defer searcher.Release()

	if _, err = oleutil.PutProperty(searcher, "Online", c.config.Online); err != nil {
		initErrCh <- fmt.Errorf("set UpdateSearcher.Online: %w", err)
		return
	}

	historyCount, err := oleutil.CallMethod(searcher, "GetTotalHistoryCount")
	if historyCount != nil {
		defer historyCount.Clear()
	}
	if err != nil {
		initErrCh <- fmt.Errorf("%w: %v", ErrUpdateServiceDisabled, err)
		return
	}

	// Initialization is complete. All subsequent WUA calls remain on this
	// locked OS thread because COM apartment objects are thread-affine.
	close(initErrCh)

	retryDelay := minRetryInterval
	for {
		started := time.Now()
		metrics, fetchErr := c.fetchUpdates(searcher)
		if fetchErr != nil {
			c.logger.ErrorContext(ctx, "Windows Update collection failed",
				slog.Any("err", fetchErr),
				slog.Duration("retry_in", retryDelay),
			)
			c.setMetrics(c.failureMetrics(time.Since(started)))
			if !waitContext(ctx, retryDelay) {
				return
			}
			retryDelay *= 2
			if retryDelay > maxRetryInterval {
				retryDelay = maxRetryInterval
			}
			continue
		}

		c.setMetrics(metrics)
		retryDelay = minRetryInterval
		if !waitContext(ctx, c.config.ScrapeInterval) {
			return
		}
	}
}

func waitContext(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (c *Collector) failureMetrics(duration time.Duration) []prometheus.Metric {
	return []prometheus.Metric{
		prometheus.MustNewConstMetric(c.queryDurationSeconds, prometheus.GaugeValue, duration.Seconds()),
		prometheus.MustNewConstMetric(c.querySuccess, prometheus.GaugeValue, 0),
		prometheus.MustNewConstMetric(c.lastScrapeMetric, prometheus.GaugeValue, float64(time.Now().Unix())),
		prometheus.MustNewConstMetric(c.rebootRequired, prometheus.GaugeValue, 0),
	}
}

func (c *Collector) fetchUpdates(searcher *ole.IDispatch) ([]prometheus.Metric, error) {
	started := time.Now()
	metrics := make([]prometheus.Metric, 0, 256)

	c.logger.Info("DEBUG: starting pending Windows Update search")

	pending, err := searchUpdates(searcher, "IsInstalled=0 and IsHidden=0")

	c.logger.Info("DEBUG: pending Windows Update search returned",
		slog.Bool("success", err == nil),
		slog.Any("err", err),
	)

	if err != nil {
		return nil, fmt.Errorf("search pending updates: %w", err)
	}
	defer pending.Release()
	c.logger.Info("DEBUG: pending search completed", slog.Int64("count", pending.count))

	for i := int64(0); i < pending.count; i++ {
		item, itemErr := pending.item(i)
		if itemErr != nil {
			c.logger.Warn("failed to read pending update", slog.Int64("index", i), slog.Any("err", itemErr))
			continue
		}
		update, itemErr := readUpdate(item)
		item.Release()
		if itemErr != nil {
			c.logger.Warn("failed to read pending update properties", slog.Int64("index", i), slog.Any("err", itemErr))
			continue
		}

		metrics = append(metrics, prometheus.MustNewConstMetric(
			c.pendingUpdate, prometheus.GaugeValue, 1,
			update.id, update.revision, update.category, update.severity, update.title,
		))
		if !update.lastPublished.IsZero() {
			metrics = append(metrics, prometheus.MustNewConstMetric(
				c.pendingUpdateLastPublished, prometheus.GaugeValue,
				float64(update.lastPublished.Unix()), update.id, update.revision,
			))
		}
		for _, kb := range update.kbIDs {
			metrics = append(metrics, prometheus.MustNewConstMetric(
				c.pendingKBInfo, prometheus.GaugeValue, 1,
				update.id, update.revision, kb, update.title,
			))
		}
		if update.isDriver {
			metrics = append(metrics, prometheus.MustNewConstMetric(
				c.pendingDriverInfo, prometheus.GaugeValue, 1,
				update.id, update.revision, update.title, update.driverManufacturer,
				update.driverModel, update.driverProvider, update.driverHardwareID, update.driverClass,
			))
		}
	}

	// Search installed updates.
	installed, err := searchUpdates(searcher, "IsInstalled=1 and IsHidden=0")
	if err != nil {
		return nil, fmt.Errorf("search installed updates: %w", err)
	}
	defer installed.Release()

	c.logger.Info("DEBUG: installed search completed",
		slog.Int64("count", installed.count),
	)

	// Read installed update details.
	for i := int64(0); i < installed.count; i++ {
		item, itemErr := installed.item(i)
		if itemErr != nil {
			c.logger.Warn("failed to read installed update",
				slog.Int64("index", i),
				slog.Any("err", itemErr),
			)
			continue
		}

		update, itemErr := readUpdate(item)
		item.Release()

		if itemErr != nil {
			c.logger.Warn("failed to read installed update properties",
				slog.Int64("index", i),
				slog.Any("err", itemErr),
			)
			continue
		}

		metrics = append(metrics, prometheus.MustNewConstMetric(
			c.installedInfo,
			prometheus.GaugeValue,
			1,
			update.id,
			update.revision,
			update.category,
			update.title,
		))
	}

	c.logger.Info("DEBUG: installed processing completed",
		slog.Int("metrics", len(metrics)),
	)

	// Read Windows Update history.
	c.logger.Info("DEBUG: starting update history")

	historyMetrics, err := c.readHistory(searcher)
	if err != nil {
		return nil, fmt.Errorf("query update history: %w", err)
	}

	metrics = append(metrics, historyMetrics...)

	c.logger.Info("DEBUG: update history completed",
		slog.Int("history_metrics", len(historyMetrics)),
	)

	// Read reboot-required status.
	reboot, err := readRebootRequired()
	if err != nil {
		c.logger.Warn("failed to read Windows Update reboot status",
			slog.Any("err", err),
		)
	} else {
		value := 0.0
		if reboot {
			value = 1
		}

		metrics = append(metrics, prometheus.MustNewConstMetric(
			c.rebootRequired,
			prometheus.GaugeValue,
			value,
		))
	}

	c.logger.Info("DEBUG: reboot status completed")
	duration := time.Since(started)
	now := float64(time.Now().Unix())
	metrics = append(metrics,
		prometheus.MustNewConstMetric(c.queryDurationSeconds, prometheus.GaugeValue, duration.Seconds()),
		prometheus.MustNewConstMetric(c.lastScrapeMetric, prometheus.GaugeValue, now),
		prometheus.MustNewConstMetric(c.querySuccess, prometheus.GaugeValue, 1),
		prometheus.MustNewConstMetric(c.lastSuccessTimestamp, prometheus.GaugeValue, now),
	)
	return metrics, nil
}

type updateCollection struct {
	dispatch *ole.IDispatch
	count    int64
}

func searchUpdates(searcher *ole.IDispatch, criteria string) (*updateCollection, error) {
	result, err := oleutil.CallMethod(searcher, "Search", criteria)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.New("Windows Update Search returned nil")
	}

	resultDispatch := result.ToIDispatch()
	if resultDispatch == nil {
		_ = result.Clear()
		return nil, errors.New("Windows Update Search returned nil IDispatch")
	}
	resultDispatch.AddRef()
	_ = result.Clear()
	defer resultDispatch.Release()

	updatesVariant, err := oleutil.GetProperty(resultDispatch, "Updates")
	if err != nil {
		return nil, err
	}
	if updatesVariant == nil {
		return nil, errors.New("Windows Update Search returned nil Updates")
	}

	updates := updatesVariant.ToIDispatch()
	if updates == nil {
		_ = updatesVariant.Clear()
		return nil, errors.New("Windows Update returned nil Updates IDispatch")
	}
	updates.AddRef()
	_ = updatesVariant.Clear()

	countVariant, err := oleutil.GetProperty(updates, "Count")
	if err != nil {
		updates.Release()
		return nil, err
	}
	if countVariant == nil {
		updates.Release()
		return nil, errors.New("Windows Update returned nil Count")
	}

	count := countVariant.Val
	_ = countVariant.Clear()

	return &updateCollection{
		dispatch: updates,
		count:    count,
	}, nil
}

func (collection *updateCollection) item(index int64) (*ole.IDispatch, error) {
	itemVariant, err := oleutil.GetProperty(collection.dispatch, "Item", index)
	if err != nil {
		return nil, err
	}
	if itemVariant == nil {
		return nil, errors.New("Windows Update returned nil item")
	}

	item := itemVariant.ToIDispatch()
	if item == nil {
		_ = itemVariant.Clear()
		return nil, errors.New("Windows Update returned nil item IDispatch")
	}

	item.AddRef()
	_ = itemVariant.Clear()
	return item, nil
}

func (collection *updateCollection) Release() {
	if collection != nil && collection.dispatch != nil {
		collection.dispatch.Release()
		collection.dispatch = nil
	}
}

type windowsUpdate struct {
	id                 string
	revision           string
	category           string
	severity           string
	title              string
	lastPublished      time.Time
	kbIDs              []string
	isDriver           bool
	driverManufacturer string
	driverModel        string
	driverProvider     string
	driverHardwareID   string
	driverClass        string
}

func readUpdate(item *ole.IDispatch) (windowsUpdate, error) {
	var update windowsUpdate
	var err error

	update.title, err = getStringProperty(item, "Title")
	if err != nil {
		return update, fmt.Errorf("get Title: %w", err)
	}
	update.severity, _ = getOptionalStringProperty(item, "MsrcSeverity")

	identityVariant, err := oleutil.GetProperty(item, "Identity")
	if err != nil {
		return update, fmt.Errorf("get Identity: %w", err)
	}
	identity := identityVariant.ToIDispatch()
	if identity == nil {
		_ = identityVariant.Clear()
		return update, errors.New("Identity returned nil IDispatch")
	}
	identity.AddRef()
	_ = identityVariant.Clear()
	defer identity.Release()

	update.id, err = getStringProperty(identity, "UpdateID")
	if err != nil {
		return update, fmt.Errorf("get UpdateID: %w", err)
	}
	revisionVariant, err := oleutil.GetProperty(identity, "RevisionNumber")
	if err != nil {
		return update, fmt.Errorf("get RevisionNumber: %w", err)
	}
	update.revision = strconv.FormatInt(revisionVariant.Val, 10)
	_ = revisionVariant.Clear()

	categoriesVariant, err := oleutil.GetProperty(item, "Categories")
	if err == nil && categoriesVariant != nil {
		categories := categoriesVariant.ToIDispatch()
		if categories != nil {
			categories.AddRef()
			_ = categoriesVariant.Clear()
			update.category, _ = getUpdateCategory(categories)
			categories.Release()
		} else {
			_ = categoriesVariant.Clear()
		}
	}
	publishedVariant, err := oleutil.GetProperty(item, "LastDeploymentChangeTime")
	if err == nil {
		update.lastPublished, _ = ole.GetVariantDate(uint64(publishedVariant.Val))
		_ = publishedVariant.Clear()
	}

	update.kbIDs = getKBArticleIDs(item)
	update.driverManufacturer, _ = getOptionalStringProperty(item, "DriverManufacturer")
	update.driverModel, _ = getOptionalStringProperty(item, "DriverModel")
	update.driverProvider, _ = getOptionalStringProperty(item, "DriverProvider")
	update.driverHardwareID, _ = getOptionalStringProperty(item, "DriverHardwareID")
	update.driverClass, _ = getOptionalStringProperty(item, "DriverClass")
	update.isDriver = update.driverManufacturer != "" || update.driverModel != "" ||
		update.driverProvider != "" || strings.Contains(strings.ToLower(update.category), "driver")

	return update, nil
}

func getKBArticleIDs(item *ole.IDispatch) []string {
	variant, err := oleutil.GetProperty(item, "KBArticleIDs")
	if err != nil {
		return nil
	}
	collection := variant.ToIDispatch()
	if collection == nil {
		_ = variant.Clear()
		return nil
	}
	collection.AddRef()
	_ = variant.Clear()
	defer collection.Release()

	countVariant, err := oleutil.GetProperty(collection, "Count")
	if err != nil {
		return nil
	}
	count := countVariant.Val
	_ = countVariant.Clear()

	ids := make([]string, 0, count)
	for i := int64(0); i < count; i++ {
		value, itemErr := oleutil.GetProperty(collection, "Item", i)
		if itemErr != nil {
			continue
		}
		id := strings.TrimSpace(value.ToString())
		_ = value.Clear()
		if id != "" {
			if !strings.HasPrefix(strings.ToUpper(id), "KB") {
				id = "KB" + id
			}
			ids = append(ids, id)
		}
	}
	return ids
}

func (c *Collector) readHistory(searcher *ole.IDispatch) ([]prometheus.Metric, error) {
	countVariant, err := oleutil.CallMethod(searcher, "GetTotalHistoryCount")
	if err != nil {
		return nil, fmt.Errorf("GetTotalHistoryCount: %w", err)
	}
	if countVariant == nil {
		return nil, errors.New("GetTotalHistoryCount returned nil")
	}
	count := countVariant.Val
	_ = countVariant.Clear()
	if count <= 0 {
		return nil, nil
	}
	if count > maxHistoryEntries {
		count = maxHistoryEntries
	}
	historyVariant, err := oleutil.CallMethod(searcher, "QueryHistory", int32(0), int32(count))
	if err != nil {
		return nil, fmt.Errorf("QueryHistory: %w", err)
	}
	if historyVariant == nil {
		return nil, errors.New("QueryHistory returned nil")
	}
	history := historyVariant.ToIDispatch()
	if history == nil {
		_ = historyVariant.Clear()
		return nil, errors.New("QueryHistory returned nil IDispatch")
	}
	history.AddRef()
	_ = historyVariant.Clear()
	defer history.Release()
	historyCountVariant, err := oleutil.GetProperty(history, "Count")
	if err != nil {
		return nil, fmt.Errorf("get history Count: %w", err)
	}
	if historyCountVariant == nil {
		return nil, errors.New("history returned nil Count")
	}
	historyCount := historyCountVariant.Val
	_ = historyCountVariant.Clear()
	metrics := make([]prometheus.Metric, 0, historyCount*2)
	seenInfo := make(map[string]struct{}, historyCount)
	seenTimestamp := make(map[string]struct{}, historyCount)
	for i := int64(0); i < historyCount; i++ {
		entryVariant, entryErr := oleutil.GetProperty(history, "Item", i)
		if entryErr != nil {
			c.logger.Warn("failed to read update history entry", slog.Int64("index", i), slog.Any("err", entryErr))
			continue
		}
		if entryVariant == nil {
			continue
		}
		entry := entryVariant.ToIDispatch()
		if entry == nil {
			_ = entryVariant.Clear()
			continue
		}
		entry.AddRef()
		_ = entryVariant.Clear()
		title, _ := getOptionalStringProperty(entry, "Title")
		client, _ := getOptionalStringProperty(entry, "ClientApplicationID")
		operation := strconv.FormatInt(getOptionalIntProperty(entry, "Operation"), 10)
		resultCode := strconv.FormatInt(getOptionalIntProperty(entry, "ResultCode"), 10)
		date := getOptionalDateProperty(entry, "Date")
		id, revision := getHistoryIdentity(entry)
		entry.Release()
		infoKey := strings.Join([]string{id, revision, title, operation, resultCode, client}, "\x00")
		if _, exists := seenInfo[infoKey]; !exists {
			seenInfo[infoKey] = struct{}{}
			metrics = append(metrics, prometheus.MustNewConstMetric(c.historyInfo, prometheus.GaugeValue, 1, id, revision, title, operation, resultCode, client))
		}
		if !date.IsZero() {
			timestampKey := strings.Join([]string{id, revision, operation, resultCode}, "\x00")
			if _, exists := seenTimestamp[timestampKey]; !exists {
				seenTimestamp[timestampKey] = struct{}{}
				metrics = append(metrics, prometheus.MustNewConstMetric(c.historyTimestamp, prometheus.GaugeValue, float64(date.Unix()), id, revision, operation, resultCode))
			}
		}
	}
	return metrics, nil
}

func getHistoryIdentity(entry *ole.IDispatch) (string, string) {
	variant, err := oleutil.GetProperty(entry, "UpdateIdentity")
	if err != nil {
		return "", ""
	}
	identity := variant.ToIDispatch()
	if identity == nil {
		_ = variant.Clear()
		return "", ""
	}
	identity.AddRef()
	_ = variant.Clear()
	defer identity.Release()
	id, _ := getOptionalStringProperty(identity, "UpdateID")
	revision := getOptionalIntProperty(identity, "RevisionNumber")
	return id, strconv.FormatInt(revision, 10)
}

func readRebootRequired() (bool, error) {
	object, err := oleutil.CreateObject("Microsoft.Update.SystemInfo")
	if err != nil {
		return false, err
	}
	defer object.Release()
	dispatch, err := object.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return false, err
	}
	defer dispatch.Release()
	value, err := oleutil.GetProperty(dispatch, "RebootRequired")
	if err != nil {
		return false, err
	}
	defer value.Clear()
	return value.Val != 0, nil
}

func getStringProperty(dispatch *ole.IDispatch, name string) (string, error) {
	value, err := oleutil.GetProperty(dispatch, name)
	if err != nil {
		return "", err
	}
	defer value.Clear()
	return value.ToString(), nil
}

func getOptionalStringProperty(dispatch *ole.IDispatch, name string) (string, error) {
	value, err := oleutil.GetProperty(dispatch, name)
	if err != nil {
		return "", err
	}
	defer value.Clear()
	return value.ToString(), nil
}

func getOptionalIntProperty(dispatch *ole.IDispatch, name string) int64 {
	value, err := oleutil.GetProperty(dispatch, name)
	if err != nil {
		return 0
	}
	defer value.Clear()
	return value.Val
}

func getOptionalDateProperty(dispatch *ole.IDispatch, name string) time.Time {
	value, err := oleutil.GetProperty(dispatch, name)
	if err != nil {
		return time.Time{}
	}
	defer value.Clear()
	date, err := ole.GetVariantDate(uint64(value.Val))
	if err != nil {
		return time.Time{}
	}
	return date
}

func getUpdateCategory(categories *ole.IDispatch) (string, error) {
	var categoryName string

	countVariant, err := oleutil.GetProperty(categories, "Count")
	if err != nil {
		return categoryName, fmt.Errorf("get Categories count: %w", err)
	}
	if countVariant == nil {
		return categoryName, errors.New("Categories returned nil Count")
	}

	count := countVariant.Val
	_ = countVariant.Clear()

	order := int64(math.MaxInt64)

	for i := int64(0); i < count; i++ {
		categoryRaw, itemErr := oleutil.GetProperty(categories, "Item", i)
		if itemErr != nil {
			return "", fmt.Errorf("get Category item: %w", itemErr)
		}
		if categoryRaw == nil {
			continue
		}

		category := categoryRaw.ToIDispatch()
		if category == nil {
			_ = categoryRaw.Clear()
			continue
		}

		category.AddRef()
		_ = categoryRaw.Clear()

		name, nameErr := getStringProperty(category, "Name")
		itemOrder := getOptionalIntProperty(category, "Order")
		category.Release()

		if nameErr != nil {
			return "", fmt.Errorf("get Category item Name: %w", nameErr)
		}

		if itemOrder < order {
			order = itemOrder
			categoryName = name
		}
	}

	return categoryName, nil
}
