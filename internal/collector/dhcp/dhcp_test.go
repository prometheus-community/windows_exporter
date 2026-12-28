// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package dhcp_test

import (
	"strings"
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/collector/dhcp"
	"github.com/prometheus-community/windows_exporter/internal/headers/apihook/apitest"
	"github.com/prometheus-community/windows_exporter/internal/headers/dhcpsapi"
	"github.com/prometheus-community/windows_exporter/internal/testfixture"
	"github.com/prometheus-community/windows_exporter/internal/utils/testutils"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func BenchmarkCollector(b *testing.B) {
	testutils.FuncBenchmarkCollector(b, dhcp.Name, dhcp.NewWithFlags)
}

func TestCollector(t *testing.T) {
	metrics := testutils.TestCollector(t, dhcp.New, nil)
	testutils.RequireFixtureMetric(t, metrics, dhcp.Name, "windows_dhcp_scope_info", prometheus.Labels{"scope_name": "GitHubActions", "scope": "192.0.2.0/24"})

	// CI adds 20 reservations to the scope.
	if reserved := testutils.RequireFixtureMetric(t, metrics, dhcp.Name, "windows_dhcp_scope_reserved_address", prometheus.Labels{"scope": "192.0.2.0/24"}); reserved != nil {
		require.InDelta(t, 20, reserved.GetGauge().GetValue(), 0)
	}
}

// TestCollectorFixture checks the metrics of data recorded on a real host.
// To record it again, set WINDOWS_EXPORTER_UPDATE_FIXTURES=1 and run this
// test on a DHCP server with the failover scopes that AGENTS.md describes.
func TestCollectorFixture(t *testing.T) {
	labScopes := apitest.KeepElements("dhcpsapi.GetDHCPV4ScopeStatistics", func(scope dhcpsapi.DHCPV4Scope) bool {
		return strings.HasPrefix(scope.Name, "lab-")
	})

	testfixture.Run(t, "testdata", func(t *testing.T) {
		t.Helper()

		families := testutils.TestCollector(t, dhcp.New, nil)
		require.Contains(t, families, "windows_dhcp_scope_info", "the server has none of the scopes in AGENTS.md")
		testutils.RequireGolden(t, families)
	}, testfixture.API(labScopes))
}
