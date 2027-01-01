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

const Name = "update"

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
	pendingKBInfo              *prometheus.Desc
}

func New(config *Config) *Collector {
	if config == nil {
		config = &ConfigDefaults
	}

	if config.ScrapeInterval == 0 {
		config.ScrapeInterval = ConfigDefaults.ScrapeInterval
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

// Close stops the Windows Update worker and waits up to closeTimeout for it.
//
// The worker observes the cancellation between searches only: a running
// search is a synchronous WUA call that cannot be interrupted, and an online
// search can take minutes. If the worker does not return in time, Close logs
// a warning and returns. The worker keeps running until the search returns.
// It owns its COM objects and only shares metricsBuf, under mu, with Collect.
// After the cancellation it does not store the result of the running search:
// it releases its COM objects, uninitializes COM and exits on its own without
// starting another search. If the process exits first, the search is abandoned.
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
	// The worker would search without a pause otherwise.
	if c.config.ScrapeInterval <= 0 {
		return fmt.Errorf("collector.update.scrape-interval must be positive, got %s", c.config.ScrapeInterval)
	}

	// A Build without a Close in between stops the worker of the earlier
	// Build, which would otherwise keep searching until the process exits.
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
	c.lastInstallationSuccess = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "last_installation_success_timestamp_seconds"),
		"Time of the last successful update installation of Windows Automatic Updates",
		nil,
		nil,
	)

	c.pendingKBInfo = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "pending_kb_info"),
		"KB article associated with a pending update",
		[]string{"id", "revision", "kb"},
		nil,
	)
	ctx, cancel := context.WithCancel(context.Background())

	// scheduleUpdateStatus sends exactly one value to initErrCh, nil after a successful initialization.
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

			// Unblock Build if the panic happened during the initialization.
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
		// ErrNoUpdates stays in the chain, so callers can still tell that
		// no search result is available yet.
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
	// COM initialization and every interface call stay on the same OS thread.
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

	// A local history query checks that the Windows Update service is enabled.
	if _, err := searcher.GetTotalHistoryCount(); err != nil {
		initErrCh <- historyCountError(err)

		return
	}

	// Automatic Updates is optional: without it the success timestamps are omitted.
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

	for {
		// A panic in a single search must not stop the worker.
		err = recovery.Run(func() error {
			var err error

			metricsBuf, err = c.fetchUpdates(logger, searcher, len(metricsBuf))

			return err
		})

		// The success times are optional; a panic reading them keeps the search metrics.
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

		// A search that outlived Close publishes nothing.
		if ctx.Err() != nil {
			return
		}

		if err != nil {
			logger.ErrorContext(ctx, "failed to fetch updates",
				slog.Any("err", err),
			)

			c.mu.Lock()
			c.metricsBuf = nil
			c.searchErr = err
			c.mu.Unlock()
		} else {
			c.mu.Lock()
			c.metricsBuf = metricsBuf
			c.searchErr = nil
			c.mu.Unlock()
		}

		// Failed searches also observe the interval and cancellation.
		select {
		case <-time.After(c.config.ScrapeInterval):
		case <-ctx.Done():
			return
		}
	}
}

// historyCountError tells a disabled Windows Update service from other failures.
func historyCountError(err error) error {
	// HRESULT_FROM_WIN32(ERROR_SERVICE_DISABLED)
	if errors.Is(err, ole.HRESULT(0x80070422)) {
		return ErrUpdateServiceDisabled
	}

	return fmt.Errorf("get update history count: %w", err)
}

// fetchUpdates searches for pending updates. previousLen, the number of
// metrics of the previous search, sizes the buffer. fetchUpdates reads no
// collector state that Collect or Close change.
func (c *Collector) fetchUpdates(logger *slog.Logger, searcher *wuapi.UpdateSearcher, previousLen int) ([]prometheus.Metric, error) {
	metricsBuf := make([]prometheus.Metric, 0, previousLen+1)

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

	metricsBuf = append(metricsBuf, prometheus.MustNewConstMetric(
		c.queryDurationSeconds,
		prometheus.GaugeValue,
		time.Since(timeStart).Seconds(),
	))

	updates, err := result.Updates()
	if err != nil {
		return nil, fmt.Errorf("get updates: %w", err)
	}
	defer updates.Release()

	// Both criteria clauses are evaluated separately, so an update could be
	// returned twice. Its publication metric must be emitted only once.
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
			logger.Error("failed to fetch Windows Update history item",
				slog.Any("err", err),
			)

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

		if update.lastPublished != (time.Time{}) {
			metricsBuf = append(metricsBuf, prometheus.MustNewConstMetric(
				c.pendingUpdateLastPublished,
				prometheus.GaugeValue,
				float64(update.lastPublished.Unix()),
				update.identity,
				update.revision,
			))
		}

		for _, kb := range update.kbIDs {
			metricsBuf = append(metricsBuf, prometheus.MustNewConstMetric(
				c.pendingKBInfo,
				prometheus.GaugeValue,
				1,
				update.identity,
				update.revision,
				kb,
			))
		}
	}

	metricsBuf = append(metricsBuf, prometheus.MustNewConstMetric(
		c.lastScrapeMetric,
		prometheus.GaugeValue,
		float64(time.Now().UnixMicro())/1e6,
	))

	return metricsBuf, nil
}

type windowsUpdate struct {
	identity         string
	revision         string
	category         string
	severity         string
	title            string
	deploymentAction string
	lastPublished    time.Time
	kbIDs            []string
}

// getUpdateStatus retrieves the update status of the given item.
// other available properties can be found here:
// https://learn.microsoft.com/en-us/previous-versions/windows/desktop/aa386114(v=vs.85)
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
		c.logger.Debug("failed to convert LastDeploymentChangeTime",
			slog.String("title", title),
			slog.Any("err", err),
		)

		lastPublishedDate = time.Time{}
	}

	kbIDs, err := getKBArticleIDs(item)
	if err != nil {
		c.logger.Debug("failed to get KBArticleIDs",
			slog.String("title", title),
			slog.Any("err", err),
		)
	}

	return windowsUpdate{
		identity:         updateID,
		revision:         strconv.FormatInt(int64(revision), 10),
		category:         categoryName,
		severity:         severity,
		title:            title,
		deploymentAction: deploymentActionLabel(deploymentAction),
		lastPublished:    lastPublishedDate,
		kbIDs:            kbIDs,
	}, nil
}

func getKBArticleIDs(item *wuapi.Update) ([]string, error) {
	collection, err := item.KBArticleIDs()
	if err != nil {
		return nil, err
	}
	defer collection.Release()

	var ids []string

	seen := make(map[string]struct{})

	for raw, err := range collection.All() {
		if err != nil {
			if _, ok := errors.AsType[*ole.CollectionItemError](err); !ok {
				return nil, fmt.Errorf("enumerate KBArticleIDs: %w", err)
			}

			continue
		}

		id := strings.TrimSpace(raw)
		if len(id) >= 2 && strings.EqualFold(id[:2], "kb") {
			id = strings.TrimSpace(id[2:])
		}

		if id == "" {
			continue
		}

		id = "KB" + id
		if _, exists := seen[id]; exists {
			continue
		}

		seen[id] = struct{}{}
		ids = append(ids, id)
	}

	return ids, nil
}

// errSearchFailed reports a search that returned no usable result. Search
// itself still succeeds in that case ([MS-UAMG] 2.2.9).
var errSearchFailed = errors.New("windows update search did not succeed")

// checkSearchResult fails a search whose result code is not a success. A
// search that succeeded with errors keeps its results, which may be incomplete.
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

// appendAutomaticUpdatesResults appends the last search and installation
// success times of Automatic Updates. A time that is not known is omitted.
func (c *Collector) appendAutomaticUpdatesResults(logger *slog.Logger, autoUpdates *wuapi.AutomaticUpdates, metrics []prometheus.Metric) []prometheus.Metric {
	results, err := autoUpdates.Results()
	if err != nil {
		logger.Warn("failed to get Automatic Updates results",
			slog.Any("err", err),
		)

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
			logger.Warn("failed to get Automatic Updates "+value.name,
				slog.Any("err", err),
			)

			continue
		}

		if !ok {
			continue
		}

		t, err := date.Time()
		if err != nil {
			logger.Warn("invalid Automatic Updates "+value.name,
				slog.Any("err", err),
			)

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
