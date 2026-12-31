// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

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
	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/internal/ole"
	"github.com/prometheus-community/windows_exporter/internal/ole/wuapi"
	"github.com/prometheus-community/windows_exporter/internal/types"
	"github.com/prometheus-community/windows_exporter/internal/utils/recovery"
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
	ScrapeInterval time.Duration `yaml:"scrape-interval"`
}

//nolint:gochecknoglobals
var ConfigDefaults = Config{
	Online:         false,
	ScrapeInterval: 6 * time.Hour,
}

// searchCriteria finds pending updates of both deployment actions. Criteria
// without a DeploymentAction clause imply DeploymentAction='Installation' and
// miss optional updates, such as the monthly non-security preview update.
// OR is only allowed at the top level of a WUA criteria string.
const searchCriteria = "IsInstalled=0 and IsHidden=0 and DeploymentAction='Installation'" +
	" or IsInstalled=0 and IsHidden=0 and DeploymentAction='OptionalInstallation'"

var (
	ErrNoUpdates = errors.New("pending gather update metrics")
	// ErrUpdateServiceDisabled has [errors.ErrUnsupported] as its only cause, so
	// the exporter skips the collector instead of stopping.
	ErrUpdateServiceDisabled = fmt.Errorf("windows updates service is disabled: %w", errors.ErrUnsupported)
)

type Collector struct {
	config Config

	mu          sync.RWMutex
	ctxCancelFn context.CancelFunc
	// workerDone is closed when the Windows Update worker returned and released its COM objects.
	workerDone chan struct{}

	logger *slog.Logger

	metricsBuf []prometheus.Metric
	// searchErr is the error of the last search, reported while metricsBuf is nil.
	searchErr error

	pendingUpdate              *prometheus.Desc
	pendingUpdateLastPublished *prometheus.Desc
	queryDurationSeconds       *prometheus.Desc
	lastScrapeMetric           *prometheus.Desc
	lastSearchSuccess          *prometheus.Desc
	lastInstallationSuccess    *prometheus.Desc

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

	if config.ScrapeInterval == 0 {
		config.ScrapeInterval = ConfigDefaults.ScrapeInterval
	}

	return &Collector{
		config: *config,
	}
}

func NewWithFlags(app *kingpin.Application) *Collector {
	c := &Collector{
		config: ConfigDefaults,
	}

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

// closeTimeout bounds how long Close waits for the Windows Update worker. It
// stays below the 5 seconds that the collection waits for its collectors to close.
const closeTimeout = 3 * time.Second

func (c *Collector) Close() error {
	if c.ctxCancelFn == nil {
		return nil
	}

	c.ctxCancelFn()
	c.ctxCancelFn = nil

	timer := time.NewTimer(closeTimeout)
	defer timer.Stop()

	select {
	case <-c.workerDone:
	case <-timer.C:
		c.logger.Warn("Windows Update search still running at close, it finishes in the background",
			slog.Duration("waited", closeTimeout),
		)
	}

	return nil
}

func (c *Collector) Build(logger *slog.Logger, _ *mi.Session) error {
	if c.config.ScrapeInterval <= 0 {
		return fmt.Errorf("collector.update.scrape-interval must be positive, got %s", c.config.ScrapeInterval)
	}

	if c.ctxCancelFn != nil {
		if err := c.Close(); err != nil {
			return err
		}
	}

	c.logger = logger.With(slog.String("collector", Name))
	c.logger.Info("update collector is in an experimental state! The configuration and metrics may change in future. Please report any issues.")

	c.pendingUpdate = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "pending_info"),
		"Expose information for a single pending update item",
		[]string{"id", "revision", "category", "severity", "title", "deployment_action"},
		nil,
	)

	c.pendingUpdateLastPublished = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "pending_published_timestamp"),
		"Expose last published timestamp for a single pending update item",
		[]string{"id", "revision"},
		nil,
	)

	c.queryDurationSeconds = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "scrape_query_duration_seconds"),
		"Duration of the last scrape query to the Windows Update API",
		nil,
		nil,
	)

	c.lastScrapeMetric = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "scrape_timestamp_seconds"),
		"Timestamp of the last scrape",
		nil,
		nil,
	)

	c.lastSearchSuccess = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "last_search_success_timestamp_seconds"),
		"Time of the last successful update search of Windows Automatic Updates. Searches of the update collector do not change it.",
		nil,
		nil,
	)

	c.lastInstallationSuccess = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "last_installation_success_timestamp_seconds"),
		"Time of the last successful update installation of Windows Automatic Updates",
		nil,
		nil,
	)

	c.pendingKBInfo = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "pending_kb_info"),
		"KB article associated with a pending update",
		[]string{"id", "revision", "kb", "title"},
		nil,
	)

	c.pendingDriverInfo = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "pending_driver_info"),
		"Driver metadata for a pending driver update",
		[]string{"id", "revision", "title", "manufacturer", "model", "provider", "hardware_id", "driver_class"},
		nil,
	)

	c.installedInfo = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "installed_info"),
		"Information for an installed Windows Update",
		[]string{"id", "revision", "category", "title"},
		nil,
	)

	c.historyInfo = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "history_info"),
		"Information for a recent Windows Update history entry",
		[]string{"id", "revision", "title", "operation", "result_code", "client_application"},
		nil,
	)

	c.historyTimestamp = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "history_timestamp_seconds"),
		"Timestamp of a Windows Update history entry",
		[]string{"id", "revision", "operation", "result_code"},
		nil,
	)

	c.rebootRequired = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "reboot_required"),
		"Whether Windows Update reports that a reboot is required",
		nil,
		nil,
	)

	c.querySuccess = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "query_success"),
		"Whether the most recent Windows Update collection cycle succeeded",
		nil,
		nil,
	)

	c.lastSuccessTimestamp = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "last_success_timestamp_seconds"),
		"Unix timestamp of the last successful Windows Update collection cycle",
		nil,
		nil,
	)

	ctx, cancel := context.WithCancel(context.Background())

	initErrCh := make(chan error, 1)
	workerDone := make(chan struct{})

	go func() {
		defer close(workerDone)

		err := recovery.Run(func() error {
			c.scheduleUpdateStatus(ctx, logger, initErrCh, c.config.Online)

			return nil
		})
		if err != nil {
			logger.Error("Windows Update worker stopped",
				slog.Any("err", err),
			)

			select {
			case initErrCh <- err:
			default:
			}
		}
	}()

	c.ctxCancelFn = cancel
	c.workerDone = workerDone

	if err := <-initErrCh; err != nil {
		return fmt.Errorf("failed to initialize Windows Update collector: %w", err)
	}

	return nil
}

func (c *Collector) GetName() string { return Name }

func (c *Collector) Collect(ch chan<- prometheus.Metric, _ time.Duration) error {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if c.metricsBuf == nil {
		if c.searchErr != nil {
			return fmt.Errorf("%w: last Windows Update search failed: %w", ErrNoUpdates, c.searchErr)
		}

		return ErrNoUpdates
	}

	for _, m := range c.metricsBuf {
		ch <- m
	}

	return nil
}

func (c *Collector) scheduleUpdateStatus(ctx context.Context, logger *slog.Logger, initErrCh chan<- error, online bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := ole.Initialize(); err != nil {
		initErrCh <- err

		return
	}
	defer ole.Uninitialize()

	session, err := wuapi.NewUpdateSession()
	if err != nil {
		initErrCh <- fmt.Errorf("create Microsoft.Update.Session: %w", err)

		return
	}
	defer session.Release()

	if err := session.SetUserLocale(1033); err != nil {
		initErrCh <- fmt.Errorf("set UserLocale: %w", err)

		return
	}

	if err := session.SetClientApplicationID("windows_exporter"); err != nil {
		initErrCh <- fmt.Errorf("set ClientApplicationID: %w", err)

		return
	}

	searcher, err := session.CreateUpdateSearcher()
	if err != nil {
		initErrCh <- fmt.Errorf("create update searcher: %w", err)

		return
	}
	defer searcher.Release()

	if err := searcher.SetOnline(online); err != nil {
		initErrCh <- fmt.Errorf("set Online: %w", err)

		return
	}

	if _, err := searcher.GetTotalHistoryCount(); err != nil {
		initErrCh <- historyCountError(err)

		return
	}

	autoUpdates, err := wuapi.NewAutomaticUpdates()
	if err != nil {
		logger.WarnContext(ctx, "failed to create Microsoft.Update.AutoUpdate, the last search and installation times are not published",
			slog.Any("err", err),
		)

		autoUpdates = nil
	} else {
		defer autoUpdates.Release()
	}

	initErrCh <- nil

	var metricsBuf []prometheus.Metric

	retryDelay := minRetryInterval

	for {
		started := time.Now()

		err = recovery.Run(func() error {
			var err error

			metricsBuf, err = c.fetchUpdates(logger, searcher, len(metricsBuf))

			return err
		})

		if err == nil && autoUpdates != nil {
			if auErr := recovery.Run(func() error {
				metricsBuf = c.appendAutomaticUpdatesResults(logger, autoUpdates, metricsBuf)

				return nil
			}); auErr != nil {
				logger.WarnContext(ctx, "failed to read Automatic Updates results",
					slog.Any("err", auErr),
				)
			}
		}

		if ctx.Err() != nil {
			return
		}

		if err != nil {
			logger.ErrorContext(ctx, "failed to fetch updates",
				slog.Any("err", err),
				slog.Duration("retry_in", retryDelay),
			)

			c.mu.Lock()
			c.metricsBuf = c.failureMetrics(time.Since(started))
			c.searchErr = err
			c.mu.Unlock()

			if !waitContext(ctx, retryDelay) {
				return
			}

			retryDelay *= 2
			if retryDelay > maxRetryInterval {
				retryDelay = maxRetryInterval
			}

			continue
		}

		c.mu.Lock()
		c.metricsBuf = metricsBuf
		c.searchErr = nil
		c.mu.Unlock()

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

func historyCountError(err error) error {
	// HRESULT_FROM_WIN32(ERROR_SERVICE_DISABLED)
	if errors.Is(err, ole.HRESULT(0x80070422)) {
		return ErrUpdateServiceDisabled
	}

	return fmt.Errorf("get update history count: %w", err)
}

func (c *Collector) fetchUpdates(logger *slog.Logger, searcher *wuapi.UpdateSearcher, previousLen int) ([]prometheus.Metric, error) {
	capacity := previousLen + 1
	if capacity < 256 {
		capacity = 256
	}

	metricsBuf := make([]prometheus.Metric, 0, capacity)
	timeStart := time.Now()

	result, err := searcher.Search(searchCriteria)
	if err != nil {
		return nil, fmt.Errorf("search for updates: %w", err)
	}
	defer result.Release()

	resultCode, err := result.ResultCode()
	if err != nil {
		return nil, fmt.Errorf("get search result code: %w", err)
	}

	logger.Debug("search for updates finished",
		slog.Duration("duration", time.Since(timeStart)),
		slog.String("result", resultCode.String()),
	)

	if err := checkSearchResult(logger, resultCode); err != nil {
		return nil, err
	}

	updates, err := result.Updates()
	if err != nil {
		return nil, fmt.Errorf("get updates: %w", err)
	}
	defer updates.Release()

	seen := make(map[string]struct{})

	for item, err := range updates.All() {
		if err != nil {
			if _, ok := errors.AsType[*ole.CollectionItemError](err); !ok {
				return nil, fmt.Errorf("enumerate updates: %w", err)
			}

			logger.Error("failed to fetch Windows Update history item", slog.Any("err", err))

			continue
		}

		update, err := c.getUpdateStatus(item)
		if err != nil {
			logger.Error("failed to read Windows Update pending item", slog.Any("err", err))

			continue
		}

		key := update.identity + "/" + update.revision
		if _, ok := seen[key]; ok {
			continue
		}

		seen[key] = struct{}{}

		metricsBuf = append(metricsBuf, prometheus.MustNewConstMetric(
			c.pendingUpdate,
			prometheus.GaugeValue,
			1,
			update.identity,
			update.revision,
			update.category,
			update.severity,
			update.title,
			update.deploymentAction,
		))

		if !update.lastPublished.IsZero() {
			metricsBuf = append(metricsBuf, prometheus.MustNewConstMetric(
				c.pendingUpdateLastPublished,
				prometheus.GaugeValue,
				float64(update.lastPublished.Unix()),
				update.identity,
				update.revision,
			))
		}

		if c.pendingKBInfo != nil {
			for _, kb := range update.kbIDs {
				metricsBuf = append(metricsBuf, prometheus.MustNewConstMetric(
					c.pendingKBInfo,
					prometheus.GaugeValue,
					1,
					update.identity,
					update.revision,
					kb,
					update.title,
				))
			}
		}

		if update.isDriver && c.pendingDriverInfo != nil {
			metricsBuf = append(metricsBuf, prometheus.MustNewConstMetric(
				c.pendingDriverInfo,
				prometheus.GaugeValue,
				1,
				update.identity,
				update.revision,
				update.title,
				update.driverManufacturer,
				update.driverModel,
				update.driverProvider,
				update.driverHardwareID,
				update.driverClass,
			))
		}
	}

	if c.installedInfo != nil {
		installedResult, err := searcher.Search("IsInstalled=1 and IsHidden=0")
		if err != nil {
			return nil, fmt.Errorf("search installed updates: %w", err)
		}
		defer installedResult.Release()

		installedCode, err := installedResult.ResultCode()
		if err != nil {
			return nil, fmt.Errorf("get installed search result code: %w", err)
		}

		if err := checkSearchResult(logger, installedCode); err != nil {
			return nil, fmt.Errorf("installed updates search: %w", err)
		}

		installedUpdates, err := installedResult.Updates()
		if err != nil {
			return nil, fmt.Errorf("get installed updates: %w", err)
		}
		defer installedUpdates.Release()

		for item, err := range installedUpdates.All() {
			if err != nil {
				if _, ok := errors.AsType[*ole.CollectionItemError](err); !ok {
					return nil, fmt.Errorf("enumerate installed updates: %w", err)
				}

				logger.Error("failed to fetch installed Windows Update item", slog.Any("err", err))

				continue
			}

			update, err := c.getUpdateStatus(item)
			if err != nil {
				logger.Warn("failed to read installed Windows Update properties", slog.Any("err", err))

				continue
			}

			metricsBuf = append(metricsBuf, prometheus.MustNewConstMetric(
				c.installedInfo,
				prometheus.GaugeValue,
				1,
				update.identity,
				update.revision,
				update.category,
				update.title,
			))
		}
	}

	if c.historyInfo != nil || c.historyTimestamp != nil {
		historyMetrics, err := c.readHistory(logger, searcher)
		if err != nil {
			return nil, fmt.Errorf("query update history: %w", err)
		}

		metricsBuf = append(metricsBuf, historyMetrics...)
	}

	if c.rebootRequired != nil {
		reboot, err := readRebootRequired()
		if err != nil {
			logger.Warn("failed to read Windows Update reboot status", slog.Any("err", err))
		} else {
			value := 0.0
			if reboot {
				value = 1
			}

			metricsBuf = append(metricsBuf, prometheus.MustNewConstMetric(
				c.rebootRequired,
				prometheus.GaugeValue,
				value,
			))
		}
	}

	now := float64(time.Now().UnixMicro()) / 1e6
	metricsBuf = append(metricsBuf,
		prometheus.MustNewConstMetric(c.queryDurationSeconds, prometheus.GaugeValue, time.Since(timeStart).Seconds()),
		prometheus.MustNewConstMetric(c.lastScrapeMetric, prometheus.GaugeValue, now),
	)

	if c.querySuccess != nil {
		metricsBuf = append(metricsBuf, prometheus.MustNewConstMetric(c.querySuccess, prometheus.GaugeValue, 1))
	}

	if c.lastSuccessTimestamp != nil {
		metricsBuf = append(metricsBuf, prometheus.MustNewConstMetric(c.lastSuccessTimestamp, prometheus.GaugeValue, now))
	}

	return metricsBuf, nil
}

type windowsUpdate struct {
	identity           string
	revision           string
	category           string
	severity           string
	title              string
	deploymentAction   string
	lastPublished      time.Time
	kbIDs              []string
	isDriver           bool
	driverManufacturer string
	driverModel        string
	driverProvider     string
	driverHardwareID   string
	driverClass        string
}

func (c *Collector) getUpdateStatus(item *wuapi.Update) (windowsUpdate, error) {
	severity, err := item.MsrcSeverity()
	if err != nil {
		return windowsUpdate{}, fmt.Errorf("get MsrcSeverity: %w", err)
	}

	categoryName, err := getUpdateCategory(item)
	if err != nil {
		return windowsUpdate{}, fmt.Errorf("get category: %w", err)
	}

	title, err := item.Title()
	if err != nil {
		return windowsUpdate{}, fmt.Errorf("get Title: %w", err)
	}

	deploymentAction, err := item.DeploymentAction()
	if err != nil {
		return windowsUpdate{}, fmt.Errorf("get DeploymentAction: %w", err)
	}

	identity, err := item.Identity()
	if err != nil {
		return windowsUpdate{}, fmt.Errorf("get Identity: %w", err)
	}
	defer identity.Release()

	updateID, err := identity.UpdateID()
	if err != nil {
		return windowsUpdate{}, fmt.Errorf("get UpdateID: %w", err)
	}

	revision, err := identity.RevisionNumber()
	if err != nil {
		return windowsUpdate{}, fmt.Errorf("get RevisionNumber: %w", err)
	}

	lastPublished, err := item.LastDeploymentChangeTime()
	if err != nil {
		return windowsUpdate{}, fmt.Errorf("get LastDeploymentChangeTime: %w", err)
	}

	lastPublishedDate, err := lastPublished.Time()
	if err != nil {
		if c.logger != nil {
			c.logger.Debug("failed to convert LastDeploymentChangeTime",
				slog.String("title", title),
				slog.Any("err", err),
			)
		}

		lastPublishedDate = time.Time{}
	}

	update := windowsUpdate{
		identity:         updateID,
		revision:         strconv.FormatInt(int64(revision), 10),
		category:         categoryName,
		severity:         severity,
		title:            title,
		deploymentAction: deploymentActionLabel(deploymentAction),
		lastPublished:    lastPublishedDate,
	}

	if c.pendingKBInfo != nil {
		update.kbIDs = getKBArticleIDs(item)
	}

	if c.pendingDriverInfo != nil {
		if driver, ok, err := item.AsDriverUpdate(); err == nil && ok {
			defer driver.Release()

			update.driverManufacturer, _ = driver.DriverManufacturer()
			update.driverModel, _ = driver.DriverModel()
			update.driverProvider, _ = driver.DriverProvider()
			update.driverHardwareID, _ = driver.DriverHardwareID()
			update.driverClass, _ = driver.DriverClass()
			update.isDriver = true
		} else if strings.Contains(strings.ToLower(categoryName), "driver") {
			update.isDriver = true
		}
	}

	return update, nil
}

func getKBArticleIDs(item *wuapi.Update) []string {
	collection, err := item.KBArticleIDs()
	if err != nil {
		return nil
	}
	defer collection.Release()

	var ids []string

	for raw, err := range collection.All() {
		if err != nil {
			continue
		}

		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}

		if !strings.HasPrefix(strings.ToUpper(id), "KB") {
			id = "KB" + id
		}

		ids = append(ids, id)
	}

	return ids
}

type historyItem struct {
	id         string
	revision   string
	title      string
	client     string
	operation  string
	resultCode string
	date       time.Time
}

func readHistoryEntry(entry *wuapi.UpdateHistoryEntry) historyItem {
	title, _ := entry.Title()
	client, _ := entry.ClientApplicationID()
	op, _ := entry.Operation()
	rc, _ := entry.ResultCode()

	var date time.Time
	if rawDate, err := entry.Date(); err == nil {
		if t, err := rawDate.Time(); err == nil {
			date = t
		}
	}

	var id, revision string
	if identity, err := entry.UpdateIdentity(); err == nil {
		defer identity.Release()

		id, _ = identity.UpdateID()
		rev, _ := identity.RevisionNumber()
		revision = strconv.FormatInt(int64(rev), 10)
	}

	return historyItem{
		id:         id,
		revision:   revision,
		title:      title,
		client:     client,
		operation:  strconv.FormatInt(int64(op), 10),
		resultCode: strconv.FormatInt(int64(rc), 10),
		date:       date,
	}
}

func (c *Collector) readHistory(logger *slog.Logger, searcher *wuapi.UpdateSearcher) ([]prometheus.Metric, error) {
	count, err := searcher.GetTotalHistoryCount()
	if err != nil {
		return nil, fmt.Errorf("GetTotalHistoryCount: %w", err)
	}

	if count <= 0 {
		return nil, nil
	}

	if count > maxHistoryEntries {
		count = maxHistoryEntries
	}

	history, err := searcher.QueryHistory(0, count)
	if err != nil {
		return nil, fmt.Errorf("QueryHistory: %w", err)
	}
	defer history.Release()

	metrics := make([]prometheus.Metric, 0, int(count)*2)
	seenInfo := make(map[string]struct{}, int(count))
	seenTimestamp := make(map[string]struct{}, int(count))

	for entry, err := range history.All() {
		if err != nil {
			if _, ok := errors.AsType[*ole.CollectionItemError](err); !ok {
				return nil, fmt.Errorf("enumerate update history: %w", err)
			}

			logger.Warn("failed to read update history entry", slog.Any("err", err))

			continue
		}

		item := readHistoryEntry(entry)

		if c.historyInfo != nil {
			infoKey := strings.Join([]string{item.id, item.revision, item.title, item.operation, item.resultCode, item.client}, "\x00")
			if _, exists := seenInfo[infoKey]; !exists {
				seenInfo[infoKey] = struct{}{}
				metrics = append(metrics, prometheus.MustNewConstMetric(
					c.historyInfo,
					prometheus.GaugeValue,
					1,
					item.id,
					item.revision,
					item.title,
					item.operation,
					item.resultCode,
					item.client,
				))
			}
		}

		if c.historyTimestamp != nil && !item.date.IsZero() {
			timestampKey := strings.Join([]string{item.id, item.revision, item.operation, item.resultCode}, "\x00")
			if _, exists := seenTimestamp[timestampKey]; !exists {
				seenTimestamp[timestampKey] = struct{}{}
				metrics = append(metrics, prometheus.MustNewConstMetric(
					c.historyTimestamp,
					prometheus.GaugeValue,
					float64(item.date.Unix()),
					item.id,
					item.revision,
					item.operation,
					item.resultCode,
				))
			}
		}
	}

	return metrics, nil
}

func readRebootRequired() (bool, error) {
	sysInfo, err := wuapi.NewSystemInformation()
	if err != nil {
		return false, err
	}
	defer sysInfo.Release()

	return sysInfo.RebootRequired()
}

var errSearchFailed = errors.New("windows update search did not succeed")

func checkSearchResult(logger *slog.Logger, resultCode wuapi.OperationResultCode) error {
	switch resultCode {
	case wuapi.OperationResultSucceeded:
		return nil
	case wuapi.OperationResultSucceededWithErrors:
		logger.Warn("Windows Update search succeeded with errors, the pending updates may be incomplete")

		return nil
	default:
		return fmt.Errorf("%w: %s", errSearchFailed, resultCode)
	}
}

func (c *Collector) appendAutomaticUpdatesResults(logger *slog.Logger, autoUpdates *wuapi.AutomaticUpdates, metrics []prometheus.Metric) []prometheus.Metric {
	results, err := autoUpdates.Results()
	if err != nil {
		logger.Warn("failed to get Automatic Updates results", slog.Any("err", err))

		return metrics
	}
	defer results.Release()

	for _, value := range []struct {
		desc *prometheus.Desc
		name string
		read func() (ole.DATE, bool, error)
	}{
		{c.lastSearchSuccess, "last search success date", results.LastSearchSuccessDate},
		{c.lastInstallationSuccess, "last installation success date", results.LastInstallationSuccessDate},
	} {
		date, ok, err := value.read()
		if err != nil {
			logger.Warn("failed to get Automatic Updates "+value.name, slog.Any("err", err))

			continue
		}

		if !ok {
			continue
		}

		t, err := date.Time()
		if err != nil {
			logger.Warn("invalid Automatic Updates "+value.name, slog.Any("err", err))

			continue
		}

		metrics = append(metrics, prometheus.MustNewConstMetric(
			value.desc,
			prometheus.GaugeValue,
			float64(t.UnixMilli())/1e3,
		))
	}

	return metrics
}

func deploymentActionLabel(action wuapi.DeploymentAction) string {
	switch action {
	case wuapi.DeploymentActionInstallation:
		return "installation"
	case wuapi.DeploymentActionOptionalInstallation:
		return "optional_installation"
	default:
		return strconv.FormatInt(int64(action), 10)
	}
}

func getUpdateCategory(update *wuapi.Update) (string, error) {
	categories, err := update.Categories()
	if err != nil {
		return "", fmt.Errorf("get Categories: %w", err)
	}
	defer categories.Release()

	var categoryName string

	order := int64(math.MaxInt64)

	for category, err := range categories.All() {
		if err != nil {
			return "", fmt.Errorf("enumerate categories: %w", err)
		}

		name, err := category.Name()
		if err != nil {
			return "", fmt.Errorf("get category Name: %w", err)
		}

		categoryOrder, err := category.Order()
		if err != nil {
			return "", fmt.Errorf("get category Order: %w", err)
		}

		if int64(categoryOrder) < order {
			order = int64(categoryOrder)
			categoryName = name
		}
	}

	return categoryName, nil
}
