// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package dns_test

import (
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/collector/dns"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
	"github.com/prometheus/client_golang/prometheus"
)

func BenchmarkCollector(b *testing.B) {
	testutils.FuncBenchmarkCollector(b, dns.Name, dns.NewWithFlags)
}

func TestCollector(t *testing.T) {
	testutils.TestCollector(t, dns.New, nil)
}

// TestCollectorWMIStatsOnly checks that wmi_stats works without the metrics
// sub-collector.
func TestCollectorWMIStatsOnly(t *testing.T) {
	metrics := testutils.TestCollector(t, dns.New, &dns.Config{CollectorsEnabled: []string{"wmi_stats"}})
	testutils.RequireFixtureMetric(t, metrics, dns.Name, "windows_dns_wmi_stats_total", prometheus.Labels{"collection_name": "Error Stats"})
}
