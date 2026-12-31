// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package udp

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/alecthomas/kingpin/v2"
	"github.com/prometheus-community/windows_exporter/internal/headers/iphlpapi"
	"github.com/prometheus-community/windows_exporter/internal/headers/nsi"
	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/prometheus-community/windows_exporter/internal/types"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sys/windows"
)

const Name = "udp"

type Config struct{}

//nolint:gochecknoglobals
var ConfigDefaults = Config{}

// A Collector is a Prometheus Collector for WMI Win32_PerfRawData_Tcpip_TCPv{4,6} metrics.
type Collector struct {
	config Config

	// perfDataQuery samples the IPv4 and IPv6 objects together, so the
	// collector waits only once for the other performance counter queries.
	perfDataQuery      *pdh.Query
	perfDataCollector4 *pdh.Collector[perfDataCounterValues]
	perfDataCollector6 *pdh.Collector[perfDataCounterValues]
	perfDataObject4    []perfDataCounterValues
	perfDataObject6    []perfDataCounterValues

	datagramsNoPortTotal         *prometheus.Desc
	datagramsReceivedTotal       *prometheus.Desc
	datagramsReceivedErrorsTotal *prometheus.Desc
	datagramsSentTotal           *prometheus.Desc

	// dynamicPortRangeEnabled is false when nsi.dll could not be loaded.
	dynamicPortRangeEnabled  bool
	dynamicPortRangeSize     *prometheus.Desc
	dynamicPortRangeExcluded *prometheus.Desc
	dynamicPortRangeUsed     *prometheus.Desc
}

func New(config *Config) *Collector {
	if config == nil {
		config = &ConfigDefaults
	}

	c := &Collector{
		config: *config,
	}

	return c
}

func NewWithFlags(_ *kingpin.Application) *Collector {
	c := &Collector{
		config: ConfigDefaults,
	}

	return c
}

func (c *Collector) GetName() string {
	return Name
}

func (c *Collector) Close() error {
	c.perfDataCollector4.Close()
	c.perfDataCollector6.Close()
	c.perfDataQuery.Close()

	return nil
}

func (c *Collector) Build(logger *slog.Logger, _ *mi.Session) error {
	c.datagramsNoPortTotal = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "datagram_no_port_total"),
		"Number of received UDP datagrams for which there was no application at the destination port",
		[]string{"af"},
		nil,
	)
	c.datagramsReceivedTotal = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "datagram_received_total"),
		"UDP datagrams are delivered to UDP users",
		[]string{"af"},
		nil,
	)
	c.datagramsReceivedErrorsTotal = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "datagram_received_errors_total"),
		"Number of received UDP datagrams that could not be delivered for reasons other than the lack of an application at the destination port",
		[]string{"af"},
		nil,
	)
	c.datagramsSentTotal = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "datagram_sent_total"),
		"UDP datagrams are sent from the entity",
		[]string{"af"},
		nil,
	)

	c.dynamicPortRangeSize = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "dynamic_port_range_size"),
		"Number of ports in the UDP dynamic port range, which IPv4 and IPv6 share",
		nil,
		nil,
	)
	c.dynamicPortRangeExcluded = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "dynamic_port_range_excluded_ports"),
		"Number of ports in the UDP dynamic port range that an excluded port range reserves",
		nil,
		nil,
	)
	c.dynamicPortRangeUsed = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "dynamic_port_range_observed_used_ports"),
		"Number of ports in the UDP dynamic port range that a socket holds, as seen in the UDP tables; excluded ports are not counted",
		nil,
		nil,
	)

	if err := iphlpapi.Load(); err != nil {
		return err
	}

	// NSI is undocumented. Without it, run without the range instead of
	// failing the whole collector.
	if err := nsi.Load(); err != nil {
		logger.Warn("failed to load the network store interface, the UDP dynamic port range is not collected",
			slog.String("collector", Name),
			slog.Any("err", err),
		)
	} else {
		c.dynamicPortRangeEnabled = true
	}

	errs := make([]error, 0)

	var err error

	c.perfDataQuery, err = pdh.NewQuery()
	if err != nil {
		return fmt.Errorf("failed to open UDP performance counter query: %w", err)
	}

	c.perfDataCollector4, err = pdh.NewQueryCollector[perfDataCounterValues](logger.With(slog.String("collector", Name)), c.perfDataQuery, pdh.CounterTypeRaw, "UDPv4", nil)
	if err != nil {
		errs = append(errs, fmt.Errorf("failed to create UDPv4 collector: %w", err))
	}

	c.perfDataCollector6, err = pdh.NewQueryCollector[perfDataCounterValues](logger.With(slog.String("collector", Name)), c.perfDataQuery, pdh.CounterTypeRaw, "UDPv6", nil)
	if err != nil {
		errs = append(errs, fmt.Errorf("failed to create UDPv6 collector: %w", err))
	}

	return errors.Join(errs...)
}

// Collect sends the metric values for each metric
// to the provided prometheus Metric channel.
func (c *Collector) Collect(ch chan<- prometheus.Metric, _ time.Duration) error {
	errs := make([]error, 0)

	if err := c.collect(ch); err != nil {
		errs = append(errs, err)
	}

	if c.dynamicPortRangeEnabled {
		if err := c.collectDynamicPortRange(ch); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// collectDynamicPortRange reads the active range, the exclusions and the UDP
// tables on every scrape, so a change with netsh shows up without a restart.
// A failed read drops the metrics that depend on it rather than reporting
// zero or a default.
func (c *Collector) collectDynamicPortRange(ch chan<- prometheus.Metric) error {
	portRange, err := nsi.DynamicPortRange(nsi.ProtocolUDP)
	if err != nil {
		return fmt.Errorf("failed to read the UDP dynamic port range: %w", err)
	}

	ch <- prometheus.MustNewConstMetric(
		c.dynamicPortRangeSize,
		prometheus.GaugeValue,
		float64(portRange.NumberOfPorts),
	)

	exclusions, err := nsi.ExcludedPortRanges(nsi.ProtocolUDP)
	if err != nil {
		return fmt.Errorf("failed to read the UDP excluded port ranges: %w", err)
	}

	ports := new(iphlpapi.PortSet)

	errs := make([]error, 0)

	for _, family := range []struct {
		af   uint32
		name string
	}{
		{af: windows.AF_INET, name: "ipv4"},
		{af: windows.AF_INET6, name: "ipv6"},
	} {
		if err := iphlpapi.AddUDPPorts(family.af, ports); err != nil {
			errs = append(errs, fmt.Errorf("failed to read the UDP endpoints for %s: %w", family.name, err))
		}
	}

	if len(errs) > 0 {
		ports = nil
	}

	excluded, used := portRange.Usage(exclusions, func(port uint16) bool {
		return ports != nil && ports.Contains(port)
	})

	ch <- prometheus.MustNewConstMetric(
		c.dynamicPortRangeExcluded,
		prometheus.GaugeValue,
		float64(excluded),
	)

	if ports != nil {
		ch <- prometheus.MustNewConstMetric(
			c.dynamicPortRangeUsed,
			prometheus.GaugeValue,
			float64(used),
		)
	}

	return errors.Join(errs...)
}

func (c *Collector) collect(ch chan<- prometheus.Metric) error {
	if err := pdh.RequireData(c.perfDataQuery.Collect()); err != nil {
		return fmt.Errorf("failed to collect UDP metrics: %w", err)
	}

	errs := make([]error, 0)

	if err := pdh.RequireData(c.perfDataCollector4.Collect(&c.perfDataObject4)); err != nil {
		errs = append(errs, fmt.Errorf("failed to collect UDPv4 metrics: %w", err))
	} else if len(c.perfDataObject4) == 0 {
		errs = append(errs, fmt.Errorf("failed to collect UDPv4 metrics: %w", types.ErrNoDataUnexpected))
	} else {
		c.writeUDPCounters(ch, c.perfDataObject4, "ipv4")
	}

	if err := pdh.RequireData(c.perfDataCollector6.Collect(&c.perfDataObject6)); err != nil {
		errs = append(errs, fmt.Errorf("failed to collect UDPv6 metrics: %w", err))
	} else if len(c.perfDataObject6) == 0 {
		errs = append(errs, fmt.Errorf("failed to collect UDPv6 metrics: %w", types.ErrNoDataUnexpected))
	} else {
		c.writeUDPCounters(ch, c.perfDataObject6, "ipv6")
	}

	return errors.Join(errs...)
}

func (c *Collector) writeUDPCounters(ch chan<- prometheus.Metric, metrics []perfDataCounterValues, af string) {
	ch <- prometheus.MustNewConstMetric(
		c.datagramsNoPortTotal,
		prometheus.CounterValue,
		metrics[0].DatagramsNoPortPerSec,
		af,
	)

	ch <- prometheus.MustNewConstMetric(
		c.datagramsReceivedErrorsTotal,
		prometheus.CounterValue,
		metrics[0].DatagramsReceivedErrors,
		af,
	)

	ch <- prometheus.MustNewConstMetric(
		c.datagramsReceivedTotal,
		prometheus.CounterValue,
		metrics[0].DatagramsReceivedPerSec,
		af,
	)

	ch <- prometheus.MustNewConstMetric(
		c.datagramsSentTotal,
		prometheus.CounterValue,
		metrics[0].DatagramsSentPerSec,
		af,
	)
}
