// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package os

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/alecthomas/kingpin/v2"
	"github.com/prometheus-community/windows_exporter/internal/headers/sysinfoapi"
	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/internal/osversion"
	"github.com/prometheus-community/windows_exporter/internal/types"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const Name = "os"

type Config struct{}

//nolint:gochecknoglobals
var ConfigDefaults = Config{}

// A Collector is a Prometheus Collector for OS metrics.
type Collector struct {
	config Config
	logger *slog.Logger

	installTimeTimestamp float64

	// rebootRequiredDenied records the reasons whose registry location the
	// exporter can't read, so that the warning is logged once.
	rebootRequiredDenied map[string]bool

	hostname       *prometheus.Desc
	osInformation  *prometheus.Desc
	installTime    *prometheus.Desc
	rebootRequired *prometheus.Desc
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
	return &Collector{}
}

func (c *Collector) GetName() string {
	return Name
}

func (c *Collector) Close() error {
	return nil
}

func (c *Collector) Build(logger *slog.Logger, _ *mi.Session) error {
	c.logger = logger.With(slog.String("collector", Name))
	c.rebootRequiredDenied = make(map[string]bool)

	if err := sysinfoapi.Load(); err != nil {
		return err
	}

	productName, revision, installationType, err := c.getWindowsVersion()
	if err != nil {
		return fmt.Errorf("failed to get Windows version: %w", err)
	}

	installTimeTimestamp, err := c.getInstallTime()
	if err != nil {
		return fmt.Errorf("failed to get install time: %w", err)
	}

	c.installTimeTimestamp = installTimeTimestamp

	version := osversion.Get()

	// Microsoft has decided to keep the major version as "10" for Windows 11, including the product name.
	if version.Build >= osversion.V21H2Win11 {
		productName = strings.Replace(productName, " 10 ", " 11 ", 1)
	}

	c.osInformation = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "info"),
		`Contains full product name & version in labels. Note that the "major_version" for Windows 11 is \"10\"; a build number greater than 22000 represents Windows 11.`,
		nil,
		prometheus.Labels{
			"product":           productName,
			"version":           version.String(),
			"major_version":     strconv.FormatUint(uint64(version.MajorVersion), 10),
			"minor_version":     strconv.FormatUint(uint64(version.MinorVersion), 10),
			"build_number":      strconv.FormatUint(uint64(version.Build), 10),
			"revision":          revision,
			"installation_type": installationType,
		},
	)

	c.hostname = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "hostname"),
		"Labelled system hostname information as provided by ComputerSystem.DNSHostName and ComputerSystem.Domain",
		[]string{
			"hostname",
			"domain",
			"fqdn",
		},
		nil,
	)

	c.installTime = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "install_time_timestamp_seconds"),
		"Unix timestamp of OS installation time",
		nil,
		nil,
	)

	c.rebootRequired = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "reboot_required"),
		"1 if Windows has recorded that a reboot is required for the reason in the label, 0 otherwise",
		[]string{"reason"},
		nil,
	)

	return nil
}

// Collect sends the metric values for each metric
// to the provided prometheus Metric channel.
func (c *Collector) Collect(ch chan<- prometheus.Metric, _ time.Duration) error {
	errs := make([]error, 0)

	ch <- prometheus.MustNewConstMetric(
		c.osInformation,
		prometheus.GaugeValue,
		1.0,
	)

	ch <- prometheus.MustNewConstMetric(
		c.installTime,
		prometheus.GaugeValue,
		c.installTimeTimestamp,
	)

	if err := c.collectHostname(ch); err != nil {
		errs = append(errs, fmt.Errorf("failed to collect hostname metrics: %w", err))
	}

	if err := c.collectRebootRequired(ch); err != nil {
		errs = append(errs, fmt.Errorf("failed to collect reboot required metrics: %w", err))
	}

	return errors.Join(errs...)
}

func (c *Collector) collectRebootRequired(ch chan<- prometheus.Metric) error {
	// The registry locations that Windows components use to record a
	// pending reboot, by the value of the reason label.
	checks := []struct {
		reason string
		check  func() (bool, error)
	}{
		{"component_servicing", func() (bool, error) {
			return registryKeyExists(`SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\RebootPending`)
		}},
		{"windows_update", func() (bool, error) {
			return registryKeyExists(`SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired`)
		}},
		{"file_rename", pendingFileRenameOperations},
		{"computer_rename", pendingComputerRename},
	}

	errs := make([]error, 0)

	for _, check := range checks {
		required, err := check.check()
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			// The account of the exporter can't read this location. Leave
			// the reason out instead of failing every scrape.
			if !c.rebootRequiredDenied[check.reason] {
				c.rebootRequiredDenied[check.reason] = true

				c.logger.Warn("can't read reboot required reason, leaving it out",
					slog.String("reason", check.reason),
					slog.Any("err", err),
				)
			}

			continue
		} else if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", check.reason, err))

			continue
		}

		value := 0.0
		if required {
			value = 1.0
		}

		ch <- prometheus.MustNewConstMetric(
			c.rebootRequired,
			prometheus.GaugeValue,
			value,
			check.reason,
		)
	}

	return errors.Join(errs...)
}

// registryKeyExists reports whether the key below HKEY_LOCAL_MACHINE exists.
func registryKeyExists(path string) (bool, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("failed to open registry key %q: %w", path, err)
	}

	_ = key.Close()

	return true, nil
}

// pendingFileRenameOperations reports whether the session manager has file
// rename or delete operations queued for the next boot.
func pendingFileRenameOperations() (bool, error) {
	const path = `SYSTEM\CurrentControlSet\Control\Session Manager`

	key, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
	if err != nil {
		return false, fmt.Errorf("failed to open registry key %q: %w", path, err)
	}

	defer func(key registry.Key) {
		_ = key.Close()
	}(key)

	for _, name := range []string{"PendingFileRenameOperations", "PendingFileRenameOperations2"} {
		operations, _, err := key.GetStringsValue(name)
		switch {
		case errors.Is(err, registry.ErrNotExist):
			continue
		case errors.Is(err, registry.ErrUnexpectedType):
			// Windows expects REG_MULTI_SZ. Count a value that another tool
			// wrote with a different type as pending, like a non-empty list.
			return true, nil
		case err != nil:
			return false, fmt.Errorf("failed to read registry value %q: %w", name, err)
		}

		for _, operation := range operations {
			if operation != "" {
				return true, nil
			}
		}
	}

	return false, nil
}

// pendingComputerRename reports whether the computer name that takes effect
// at the next boot differs from the active one.
func pendingComputerRename() (bool, error) {
	active, err := registryStringValue(`SYSTEM\CurrentControlSet\Control\ComputerName\ActiveComputerName`, "ComputerName")
	if err != nil {
		return false, err
	}

	pending, err := registryStringValue(`SYSTEM\CurrentControlSet\Control\ComputerName\ComputerName`, "ComputerName")
	if err != nil {
		return false, err
	}

	return !strings.EqualFold(active, pending), nil
}

func registryStringValue(path, name string) (string, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
	if err != nil {
		return "", fmt.Errorf("failed to open registry key %q: %w", path, err)
	}

	defer func(key registry.Key) {
		_ = key.Close()
	}(key)

	value, _, err := key.GetStringValue(name)
	if err != nil {
		return "", fmt.Errorf("failed to read registry value %q: %w", name, err)
	}

	return value, nil
}

func (c *Collector) collectHostname(ch chan<- prometheus.Metric) error {
	hostname, err := sysinfoapi.GetComputerName(sysinfoapi.ComputerNameDNSHostname)
	if err != nil {
		return err
	}

	domain, err := sysinfoapi.GetComputerName(sysinfoapi.ComputerNameDNSDomain)
	if err != nil {
		return err
	}

	fqdn, err := sysinfoapi.GetComputerName(sysinfoapi.ComputerNameDNSFullyQualified)
	if err != nil {
		return err
	}

	ch <- prometheus.MustNewConstMetric(
		c.hostname,
		prometheus.GaugeValue,
		1.0,
		hostname,
		domain,
		fqdn,
	)

	return nil
}

func (c *Collector) getWindowsVersion() (string, string, string, error) {
	// Get build number and product name from registry
	ntKey, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return "", "", "", fmt.Errorf("failed to open registry key: %w", err)
	}

	defer func(ntKey registry.Key) {
		_ = ntKey.Close()
	}(ntKey)

	productName, _, err := ntKey.GetStringValue("ProductName")
	if err != nil {
		return "", "", "", err
	}

	installationType, _, err := ntKey.GetStringValue("InstallationType")
	if err != nil {
		return "", "", "", err
	}

	revision, _, err := ntKey.GetIntegerValue("UBR")
	if errors.Is(err, registry.ErrNotExist) {
		revision = 0
	} else if err != nil {
		return "", "", "", err
	}

	return strings.TrimSpace(productName), strconv.FormatUint(revision, 10), strings.TrimSpace(installationType), nil
}

func (c *Collector) getInstallTime() (float64, error) {
	ntKey, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return 0, fmt.Errorf("failed to open registry key: %w", err)
	}

	defer func(ntKey registry.Key) {
		_ = ntKey.Close()
	}(ntKey)

	installDate, _, err := ntKey.GetIntegerValue("InstallDate")
	if errors.Is(err, registry.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}

	return float64(installDate), nil
}
