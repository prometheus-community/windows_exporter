// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package time

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/alecthomas/kingpin/v2"
	"github.com/prometheus-community/windows_exporter/internal/headers/kernel32"
	"github.com/prometheus-community/windows_exporter/internal/headers/w32time"
	"github.com/prometheus-community/windows_exporter/internal/headers/win32"
	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/internal/osversion"
	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/prometheus-community/windows_exporter/internal/types"
	"github.com/prometheus-community/windows_exporter/internal/utils"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sys/windows/registry"
)

const (
	Name = "time"

	collectorSystemTime  = "system_time"
	collectorClockSource = "clock_source"
	collectorNTP         = "ntp"
	collectorSyncStatus  = "sync_status"
	collectorNTPPeers    = "ntp_peers"
	collectorConfig      = "config"
)

const (
	// policyParametersKey holds the values of the "Configure Windows NTP Client"
	// policy. The Windows Time service prefers them to the local ones.
	policyParametersKey  = `SOFTWARE\Policies\Microsoft\W32Time\Parameters`
	serviceParametersKey = `SYSTEM\CurrentControlSet\Services\W32Time\Parameters`
)

type Config struct {
	CollectorsEnabled []string `yaml:"enabled"`
}

//nolint:gochecknoglobals
var ConfigDefaults = Config{
	CollectorsEnabled: []string{
		collectorSystemTime,
		collectorClockSource,
		collectorNTP,
		collectorSyncStatus,
		collectorNTPPeers,
	},
}

// Collector is a Prometheus Collector for Perflib counter metrics.
type Collector struct {
	config Config

	perfDataCollector *pdh.Collector[perfDataCounterValues]
	perfDataObject    []perfDataCounterValues

	logger *slog.Logger

	ppbCounterPresent bool

	currentTime                     *prometheus.Desc
	timezone                        *prometheus.Desc
	clockSource                     *prometheus.Desc
	clockFrequencyAdjustment        *prometheus.Desc
	clockFrequencyAdjustmentPPB     *prometheus.Desc
	computedTimeOffset              *prometheus.Desc
	ntpClientTimeSourceCount        *prometheus.Desc
	ntpRoundTripDelay               *prometheus.Desc
	ntpServerIncomingRequestsTotal  *prometheus.Desc
	ntpServerOutgoingResponsesTotal *prometheus.Desc

	syncPhaseOffset        *prometheus.Desc
	syncStratum            *prometheus.Desc
	syncLeapIndicator      *prometheus.Desc
	syncPollInterval       *prometheus.Desc
	syncRootDelay          *prometheus.Desc
	syncRootDispersion     *prometheus.Desc
	syncState              *prometheus.Desc
	syncLastResult         *prometheus.Desc
	syncLastSuccessfulSync *prometheus.Desc
	syncSource             *prometheus.Desc
	syncLocalClock         *prometheus.Desc

	ntpPeerStratum            *prometheus.Desc
	ntpPeerReachability       *prometheus.Desc
	ntpPeerValidSamples       *prometheus.Desc
	ntpPeerLastSyncError      *prometheus.Desc
	ntpPeerResolveFailures    *prometheus.Desc
	ntpPeerPollInterval       *prometheus.Desc
	ntpPeerLastSuccessfulSync *prometheus.Desc

	configLargePhaseOffset      *prometheus.Desc
	configMaxAllowedPhaseOffset *prometheus.Desc
	configMaxPosPhaseCorrection *prometheus.Desc
	configMaxNegPhaseCorrection *prometheus.Desc
	configSpikeWatchPeriod      *prometheus.Desc
	configMinPollInterval       *prometheus.Desc
	configMaxPollInterval       *prometheus.Desc
	configSpecialPollInterval   *prometheus.Desc
	configAnnounceFlags         *prometheus.Desc
}

func New(config *Config) *Collector {
	if config == nil {
		config = &ConfigDefaults
	}

	if config.CollectorsEnabled == nil {
		config.CollectorsEnabled = ConfigDefaults.CollectorsEnabled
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
	c.config.CollectorsEnabled = make([]string, 0)

	var collectorsEnabled string

	app.Flag(
		"collector.time.enabled",
		"Comma-separated list of collectors to use. Defaults to all but config, if not specified. ntp, sync_status, ntp_peers and config need the Windows Time service, config also administrator rights.",
	).Default(strings.Join(ConfigDefaults.CollectorsEnabled, ",")).StringVar(&collectorsEnabled)

	app.Action(func(*kingpin.ParseContext) error {
		c.config.CollectorsEnabled = strings.Split(collectorsEnabled, ",")

		return nil
	})

	return c
}

func (c *Collector) GetName() string {
	return Name
}

func (c *Collector) Close() error {
	if slices.Contains(c.config.CollectorsEnabled, collectorNTP) {
		c.perfDataCollector.Close()
	}

	return nil
}

func (c *Collector) Build(logger *slog.Logger, _ *mi.Session) error {
	c.logger = logger.With(slog.String("collector", Name))

	for _, collector := range c.config.CollectorsEnabled {
		if !slices.Contains([]string{collectorSystemTime, collectorClockSource, collectorNTP, collectorSyncStatus, collectorNTPPeers, collectorConfig}, collector) {
			return fmt.Errorf("unknown collector: %s", collector)
		}
	}

	if err := kernel32.Load(); err != nil {
		return err
	}

	// https://github.com/prometheus-community/windows_exporter/issues/1891
	c.ppbCounterPresent = osversion.Build() >= osversion.LTSC2019

	c.currentTime = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "current_timestamp_seconds"),
		"Current time as reported by the operating system, in unix time.",
		nil,
		nil,
	)
	c.timezone = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "timezone"),
		"Current timezone as reported by the operating system.",
		[]string{"timezone"},
		nil,
	)
	c.clockSource = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "clock_sync_source"),
		"This value reflects the sync source of the system clock.",
		[]string{"type"},
		nil,
	)
	c.clockFrequencyAdjustment = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "clock_frequency_adjustment"),
		"This value reflects the adjustment made to the local system clock frequency by W32Time in nominal clock units. This counter helps visualize the finer adjustments being made by W32time to synchronize the local clock.",
		nil,
		nil,
	)
	c.clockFrequencyAdjustmentPPB = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "clock_frequency_adjustment_ratio"),
		"This value reflects the adjustment made to the local system clock frequency by W32Time as a ratio. Windows reports it in Parts Per Billion (PPB): an adjustment of 1e-9 implies the system clock was adjusted at a rate of 1 nanosecond per second. The smallest possible adjustment can vary and can be expected to be in the order of 100&apos;s of PPB. This counter helps visualize the finer actions being taken by W32time to synchronize the local clock.",
		nil,
		nil,
	)
	c.computedTimeOffset = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "computed_time_offset_seconds"),
		"Absolute time offset between the system clock and the chosen time source, in seconds",
		nil,
		nil,
	)
	c.ntpClientTimeSourceCount = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "ntp_client_time_sources"),
		"Active number of NTP Time sources being used by the client",
		nil,
		nil,
	)
	c.ntpRoundTripDelay = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "ntp_round_trip_delay_seconds"),
		"Roundtrip delay experienced by the NTP client in receiving a response from the server for the most recent request, in seconds",
		nil,
		nil,
	)
	c.ntpServerOutgoingResponsesTotal = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "ntp_server_outgoing_responses_total"),
		"Total number of requests responded to by NTP server",
		nil,
		nil,
	)
	c.ntpServerIncomingRequestsTotal = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "ntp_server_incoming_requests_total"),
		"Total number of requests received by NTP server",
		nil,
		nil,
	)

	c.syncPhaseOffset = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "sync_phase_offset_seconds"),
		"Signed time difference between the local clock and the time source of W32Time, in seconds.",
		nil,
		nil,
	)
	c.syncStratum = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "sync_stratum"),
		"Stratum of the local clock of W32Time. 0 means unspecified, 16 unsynchronized.",
		nil,
		nil,
	)
	c.syncLeapIndicator = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "sync_leap_indicator"),
		"NTP leap indicator of W32Time: 0 no warning, 1 last minute has 61 seconds, 2 last minute has 59 seconds, 3 not synchronized.",
		nil,
		nil,
	)
	c.syncPollInterval = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "sync_poll_interval_seconds"),
		"Current poll interval of W32Time, in seconds.",
		nil,
		nil,
	)
	c.syncRootDelay = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "sync_root_delay_seconds"),
		"Total round-trip delay of W32Time to the primary time source, in seconds.",
		nil,
		nil,
	)
	c.syncRootDispersion = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "sync_root_dispersion_seconds"),
		"Root dispersion of W32Time: the maximum error relative to the primary time source, in seconds.",
		nil,
		nil,
	)
	c.syncState = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "sync_state"),
		"State of the W32Time clock discipline, 1 if the current state, 0 otherwise.",
		[]string{"state"},
		nil,
	)
	c.syncLastResult = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "sync_last_result"),
		"Result of the last synchronization attempt of W32Time, 1 if the current result, 0 otherwise.",
		[]string{"result"},
		nil,
	)
	c.syncLastSuccessfulSync = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "sync_last_success_timestamp_seconds"),
		"Time of the last successful synchronization of W32Time, in Unix time. Omitted until the first synchronization.",
		nil,
		nil,
	)
	c.syncSource = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "sync_source_info"),
		"Time source that W32Time synchronizes with. The value is always 1.",
		[]string{"source"},
		nil,
	)

	c.syncLocalClock = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "sync_local_clock"),
		"1 if W32Time runs on the local clock of the host, 0 if it synchronizes with a time source.",
		nil,
		nil,
	)

	c.ntpPeerStratum = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "ntp_peer_stratum"),
		"Stratum of the NTP peer of W32Time. 0 means unspecified.",
		[]string{"peer"},
		nil,
	)
	c.ntpPeerReachability = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "ntp_peer_reachability"),
		"NTP reachability register of the peer: one bit per poll, 255 when the last 8 polls got an answer, 0 when none did.",
		[]string{"peer"},
		nil,
	)
	c.ntpPeerValidSamples = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "ntp_peer_valid_samples"),
		"Number of valid time samples from the NTP peer that W32Time holds.",
		[]string{"peer"},
		nil,
	)
	c.ntpPeerLastSyncError = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "ntp_peer_last_sync_error"),
		"Windows error code of the last synchronization with the NTP peer, 0 on success. For example 2147953401 (0x80072AF9) when the name of the peer does not resolve.",
		[]string{"peer"},
		nil,
	)
	c.ntpPeerResolveFailures = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "ntp_peer_resolve_failures"),
		"Number of consecutive failed attempts to resolve the NTP peer, 0 when the last attempt succeeded. Windows wraps it around to 0.",
		[]string{"peer"},
		nil,
	)
	c.ntpPeerPollInterval = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "ntp_peer_poll_interval_seconds"),
		"Interval at which W32Time polls the NTP peer, in seconds. Omitted while unspecified.",
		[]string{"peer"},
		nil,
	)
	c.ntpPeerLastSuccessfulSync = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "ntp_peer_last_success_timestamp_seconds"),
		"Time of the last successful synchronization with the NTP peer, in Unix time. Omitted until the first synchronization.",
		[]string{"peer"},
		nil,
	)

	c.buildConfigDescs()

	for _, l := range []struct {
		collector string
		load      func() error
	}{
		{collectorSyncStatus, w32time.Load},
		{collectorNTPPeers, w32time.LoadNTPPeers},
		{collectorConfig, w32time.LoadConfiguration},
	} {
		if slices.Contains(c.config.CollectorsEnabled, l.collector) {
			if err := l.load(); err != nil {
				return err
			}
		}
	}

	if slices.Contains(c.config.CollectorsEnabled, collectorNTP) {
		var err error

		c.perfDataCollector, err = pdh.NewCollector[perfDataCounterValues](c.logger, pdh.CounterTypeRaw, "Windows Time Service", nil)
		if err != nil {
			return fmt.Errorf("failed to create Windows Time Service collector: %w", err)
		}
	}

	return nil
}

// Collect sends the metric values for each metric
// to the provided prometheus Metric channel.
func (c *Collector) Collect(ch chan<- prometheus.Metric, _ time.Duration) error {
	errs := make([]error, 0)

	if slices.Contains(c.config.CollectorsEnabled, collectorSystemTime) {
		if err := c.collectTime(ch); err != nil {
			errs = append(errs, fmt.Errorf("failed collecting operating system time metrics: %w", err))
		}
	}

	if slices.Contains(c.config.CollectorsEnabled, collectorClockSource) {
		if err := c.collectClockSource(ch); err != nil {
			errs = append(errs, fmt.Errorf("failed collecting clock source metrics: %w", err))
		}
	}

	if slices.Contains(c.config.CollectorsEnabled, collectorNTP) {
		if err := c.collectNTP(ch); err != nil {
			errs = append(errs, fmt.Errorf("failed collecting time ntp metrics: %w", err))
		}
	}

	if slices.Contains(c.config.CollectorsEnabled, collectorSyncStatus) {
		if err := c.collectSyncStatus(ch); err != nil {
			errs = append(errs, fmt.Errorf("failed collecting time sync status metrics: %w", err))
		}
	}

	if slices.Contains(c.config.CollectorsEnabled, collectorNTPPeers) {
		if err := c.collectNTPPeers(ch); err != nil {
			errs = append(errs, fmt.Errorf("failed collecting time ntp peer metrics: %w", err))
		}
	}

	if slices.Contains(c.config.CollectorsEnabled, collectorConfig) {
		if err := c.collectConfig(ch); err != nil {
			errs = append(errs, fmt.Errorf("failed collecting time config metrics: %w", err))
		}
	}

	return errors.Join(errs...)
}

func (c *Collector) collectTime(ch chan<- prometheus.Metric) error {
	ch <- prometheus.MustNewConstMetric(
		c.currentTime,
		prometheus.GaugeValue,
		float64(time.Now().UnixMicro())/1e6,
	)

	timeZoneInfo, err := kernel32.GetDynamicTimeZoneInformation()
	if err != nil {
		return err
	}

	// timeZoneKeyName contains the english name of the timezone.
	timezoneName := win32.UTF16ToString(timeZoneInfo.TimeZoneKeyName[:])

	ch <- prometheus.MustNewConstMetric(
		c.timezone,
		prometheus.GaugeValue,
		1.0,
		timezoneName,
	)

	return nil
}

func (c *Collector) collectClockSource(ch chan<- prometheus.Metric) error {
	val, err := readClockSourceType(registry.LOCAL_MACHINE, policyParametersKey, serviceParametersKey)
	if err != nil {
		return err
	}

	for _, validType := range []string{"NTP", "NT5DS", "AllSync", "NoSync", "Local CMOS Clock"} {
		metricValue := 0.0
		if val == validType {
			metricValue = 1.0
		}

		ch <- prometheus.MustNewConstMetric(
			c.clockSource,
			prometheus.GaugeValue,
			metricValue,
			validType,
		)
	}

	return nil
}

// readClockSourceType returns the Type value of the first key below root that has one.
func readClockSourceType(root registry.Key, paths ...string) (string, error) {
	var err error

	for _, path := range paths {
		var val string

		if val, err = readStringValue(root, path, "Type"); err == nil {
			return val, nil
		}

		if !errors.Is(err, registry.ErrNotExist) {
			break
		}
	}

	return "", err
}

func readStringValue(root registry.Key, path, name string) (string, error) {
	key, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return "", fmt.Errorf("failed to open registry key %s: %w", path, err)
	}

	defer key.Close()

	val, _, err := key.GetStringValue(name)
	if err != nil {
		return "", fmt.Errorf("failed to read '%s' value of registry key %s: %w", name, path, err)
	}

	return val, nil
}

func (c *Collector) collectNTP(ch chan<- prometheus.Metric) error {
	err := c.perfDataCollector.Collect(&c.perfDataObject)
	if err != nil {
		return fmt.Errorf("failed to collect Windows Time Service metrics: %w", err)
	} else if len(c.perfDataObject) == 0 {
		return fmt.Errorf("failed to collect Windows Time Service metrics: %w", types.ErrNoDataUnexpected)
	}

	ch <- prometheus.MustNewConstMetric(
		c.clockFrequencyAdjustment,
		prometheus.GaugeValue,
		c.perfDataObject[0].ClockFrequencyAdjustment,
	)

	if c.ppbCounterPresent {
		ch <- prometheus.MustNewConstMetric(
			c.clockFrequencyAdjustmentPPB,
			prometheus.GaugeValue,
			c.perfDataObject[0].ClockFrequencyAdjustmentPPB*1e-9,
		)
	}

	ch <- prometheus.MustNewConstMetric(
		c.computedTimeOffset,
		prometheus.GaugeValue,
		c.perfDataObject[0].ComputedTimeOffset/1000000, // microseconds -> seconds
	)

	ch <- prometheus.MustNewConstMetric(
		c.ntpClientTimeSourceCount,
		prometheus.GaugeValue,
		c.perfDataObject[0].NTPClientTimeSourceCount,
	)

	ch <- prometheus.MustNewConstMetric(
		c.ntpRoundTripDelay,
		prometheus.GaugeValue,
		c.perfDataObject[0].NTPRoundTripDelay/1000000, // microseconds -> seconds
	)

	ch <- prometheus.MustNewConstMetric(
		c.ntpServerIncomingRequestsTotal,
		prometheus.CounterValue,
		c.perfDataObject[0].NTPServerIncomingRequestsTotal,
	)

	ch <- prometheus.MustNewConstMetric(
		c.ntpServerOutgoingResponsesTotal,
		prometheus.CounterValue,
		c.perfDataObject[0].NTPServerOutgoingResponsesTotal,
	)

	return nil
}

//nolint:gochecknoglobals
var (
	syncStates = []struct {
		state w32time.State
		label string
	}{
		{w32time.StateUnset, "unset"},
		{w32time.StateHold, "hold"},
		{w32time.StateSync, "sync"},
		{w32time.StateSpike, "spike"},
	}
	syncResults = []struct {
		result w32time.SyncResult
		label  string
	}{
		{w32time.SyncResultSuccess, "success"},
		{w32time.SyncResultNoData, "no_data"},
		{w32time.SyncResultStaleData, "stale_data"},
		{w32time.SyncResultChangeTooBig, "change_too_big"},
		{w32time.SyncResultShutdown, "shutdown"},
	}
)

// collectSyncStatus publishes the status that w32tm /query /status shows.
func (c *Collector) collectSyncStatus(ch chan<- prometheus.Metric) error {
	status, err := w32time.QueryStatus()
	if err != nil {
		return err
	}

	c.publishSyncStatus(ch, status)

	return nil
}

func (c *Collector) publishSyncStatus(ch chan<- prometheus.Metric, status w32time.Status) {
	for _, m := range []struct {
		desc  *prometheus.Desc
		value float64
	}{
		{c.syncPhaseOffset, status.PhaseOffset.Seconds()},
		{c.syncStratum, float64(status.Stratum)},
		{c.syncLeapIndicator, float64(status.LeapIndicator)},
		{c.syncPollInterval, status.PollInterval.Seconds()},
		{c.syncRootDelay, status.RootDelay.Seconds()},
		{c.syncRootDispersion, status.RootDispersion.Seconds()},
		{c.syncLocalClock, utils.BoolToFloat(status.LocalClock())},
	} {
		ch <- prometheus.MustNewConstMetric(m.desc, prometheus.GaugeValue, m.value)
	}

	for _, s := range syncStates {
		ch <- prometheus.MustNewConstMetric(c.syncState, prometheus.GaugeValue, utils.BoolToFloat(status.State == s.state), s.label)
	}

	for _, r := range syncResults {
		ch <- prometheus.MustNewConstMetric(c.syncLastResult, prometheus.GaugeValue, utils.BoolToFloat(status.LastSyncResult == r.result), r.label)
	}

	if !status.LastSuccessfulSync.IsZero() {
		ch <- prometheus.MustNewConstMetric(
			c.syncLastSuccessfulSync,
			prometheus.GaugeValue,
			float64(status.LastSuccessfulSync.UnixMilli())/1e3,
		)
	}

	if status.Source != "" {
		ch <- prometheus.MustNewConstMetric(c.syncSource, prometheus.GaugeValue, 1, status.Source)
	}
}

// collectNTPPeers publishes the peers that w32tm /query /peers shows.
func (c *Collector) collectNTPPeers(ch chan<- prometheus.Metric) error {
	peers, err := w32time.QueryNTPPeers()
	if err != nil {
		return err
	}

	c.publishNTPPeers(ch, peers)

	return nil
}

func (c *Collector) publishNTPPeers(ch chan<- prometheus.Metric, peers []w32time.Peer) {
	for _, peer := range peers {
		if peer.Name == "" {
			// The domain hierarchy slot of a forest root PDC (NT5DS, AllSync):
			// there is no source above it, so it is not a broken peer.
			continue
		}

		for _, m := range []struct {
			desc  *prometheus.Desc
			value float64
		}{
			{c.ntpPeerStratum, float64(peer.Stratum)},
			{c.ntpPeerReachability, float64(peer.Reachability)},
			{c.ntpPeerValidSamples, float64(peer.ValidSamples)},
			{c.ntpPeerLastSyncError, float64(peer.LastSyncError)},
			{c.ntpPeerResolveFailures, float64(peer.ResolveAttempts)},
		} {
			ch <- prometheus.MustNewConstMetric(m.desc, prometheus.GaugeValue, m.value, peer.Name)
		}

		if peer.HostPollInterval != 0 {
			ch <- prometheus.MustNewConstMetric(c.ntpPeerPollInterval, prometheus.GaugeValue, peer.HostPollInterval.Seconds(), peer.Name)
		}

		if !peer.LastSuccessfulSync.IsZero() {
			ch <- prometheus.MustNewConstMetric(
				c.ntpPeerLastSuccessfulSync,
				prometheus.GaugeValue,
				float64(peer.LastSuccessfulSync.UnixMilli())/1e3,
				peer.Name,
			)
		}
	}
}

func (c *Collector) buildConfigDescs() {
	c.configLargePhaseOffset = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "config_large_phase_offset_seconds"),
		"Time offset above which W32Time treats a sample as a spike (LargePhaseOffset), in seconds.",
		nil,
		nil,
	)
	c.configMaxAllowedPhaseOffset = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "config_max_allowed_phase_offset_seconds"),
		"Largest time offset that W32Time corrects by slewing the clock instead of setting it (MaxAllowedPhaseOffset), in seconds.",
		nil,
		nil,
	)
	c.configMaxPosPhaseCorrection = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "config_max_pos_phase_correction_seconds"),
		"Largest forward time correction that W32Time makes (MaxPosPhaseCorrection), in seconds. 4294967295 (0xFFFFFFFF) means unlimited.",
		nil,
		nil,
	)
	c.configMaxNegPhaseCorrection = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "config_max_neg_phase_correction_seconds"),
		"Largest backward time correction that W32Time makes (MaxNegPhaseCorrection), in seconds. 4294967295 (0xFFFFFFFF) means unlimited.",
		nil,
		nil,
	)
	c.configSpikeWatchPeriod = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "config_spike_watch_period_seconds"),
		"Time during which W32Time watches a spike before it accepts the offset (SpikeWatchPeriod), in seconds.",
		nil,
		nil,
	)
	c.configMinPollInterval = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "config_min_poll_interval_seconds"),
		"Shortest poll interval of W32Time (MinPollInterval), in seconds.",
		nil,
		nil,
	)
	c.configMaxPollInterval = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "config_max_poll_interval_seconds"),
		"Longest poll interval of W32Time (MaxPollInterval), in seconds.",
		nil,
		nil,
	)
	c.configSpecialPollInterval = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "config_special_poll_interval_seconds"),
		"Poll interval of NTP peers with the SpecialInterval flag 0x1 (SpecialPollInterval of the NtpClient provider), in seconds.",
		nil,
		nil,
	)
	c.configAnnounceFlags = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "config_announce_flags"),
		"AnnounceFlags bitmask of W32Time, which controls whether it advertises itself as a time server.",
		nil,
		nil,
	)
}

// collectConfig publishes the configuration that w32tm /query /configuration
// shows: the values that W32Time uses, Group Policy included.
func (c *Collector) collectConfig(ch chan<- prometheus.Metric) error {
	config, err := w32time.QueryConfiguration()
	if err != nil {
		return err
	}

	c.publishConfig(ch, config)

	return nil
}

func (c *Collector) publishConfig(ch chan<- prometheus.Metric, config w32time.Configuration) {
	for _, m := range []struct {
		desc  *prometheus.Desc
		value float64
	}{
		{c.configLargePhaseOffset, config.LargePhaseOffset.Seconds()},
		{c.configMaxAllowedPhaseOffset, float64(config.MaxAllowedPhaseOffset)},
		{c.configMaxPosPhaseCorrection, float64(config.MaxPosPhaseCorrection)},
		{c.configMaxNegPhaseCorrection, float64(config.MaxNegPhaseCorrection)},
		{c.configSpikeWatchPeriod, float64(config.SpikeWatchPeriod)},
		{c.configMinPollInterval, config.MinPollInterval.Seconds()},
		{c.configMaxPollInterval, config.MaxPollInterval.Seconds()},
		{c.configAnnounceFlags, float64(config.AnnounceFlags)},
	} {
		ch <- prometheus.MustNewConstMetric(m.desc, prometheus.GaugeValue, m.value)
	}

	if config.HasNTPClient {
		ch <- prometheus.MustNewConstMetric(c.configSpecialPollInterval, prometheus.GaugeValue, float64(config.SpecialPollInterval))
	}
}
