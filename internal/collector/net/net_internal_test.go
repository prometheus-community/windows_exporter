// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package net

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestFormatPhysicalAddress(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		address []byte
		want    string
	}{
		{name: "none", address: nil, want: ""},
		{name: "ethernet", address: []byte{0x00, 0x15, 0x5d, 0x0a, 0xbc, 0xef}, want: "00:15:5D:0A:BC:EF"},
		{name: "eui-64", address: []byte{0, 0, 0, 0, 0, 0, 0, 0xe0}, want: "00:00:00:00:00:00:00:E0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var adapter windows.IpAdapterAddresses

			adapter.PhysicalAddressLength = uint32(copy(adapter.PhysicalAddress[:], tc.address))

			if got := formatPhysicalAddress(&adapter); got != tc.want {
				t.Errorf("formatPhysicalAddress() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNICNameReplacer(t *testing.T) {
	t.Parallel()

	// The Network Interface counter object replaces these characters in the
	// instance names of the adapters.
	got := nicNameReplacer.Replace(`Intel(R) PRO/1000 MT Network Connection #2 a\b`)
	want := "Intel[R] PRO_1000 MT Network Connection _2 a_b"

	if got != want {
		t.Errorf("nicNameReplacer.Replace() = %q, want %q", got, want)
	}
}

type adapterMetrics struct {
	c        *Collector
	adapters *windows.IpAdapterAddresses
}

func (adapterMetrics) Describe(chan<- *prometheus.Desc) {}

func (a adapterMetrics) Collect(ch chan<- prometheus.Metric) {
	a.c.collectNICAdapters(ch, a.adapters)
}

// TestAmbiguousNICNames checks that adapters whose descriptions differ only in a
// replaced character don't publish duplicate series.
func TestAmbiguousNICNames(t *testing.T) {
	t.Parallel()

	var log strings.Builder

	c := New(nil)
	require.NoError(t, c.Build(slog.New(slog.NewTextHandler(&log, nil)), nil))
	t.Cleanup(func() { require.NoError(t, c.Close()) })

	var adapters *windows.IpAdapterAddresses

	for _, description := range []string{"Adapter #2", "Adapter _2", "Adapter #3"} {
		descriptionPtr, err := windows.UTF16PtrFromString(description)
		require.NoError(t, err)

		friendlyNamePtr, err := windows.UTF16PtrFromString("name of " + description)
		require.NoError(t, err)

		adapters = &windows.IpAdapterAddresses{
			Next:         adapters,
			Description:  descriptionPtr,
			FriendlyName: friendlyNamePtr,
			OperStatus:   windows.IfOperStatusDown,
		}
	}

	registry := prometheus.NewRegistry()
	registry.MustRegister(adapterMetrics{c: c, adapters: adapters})

	for range 2 {
		families, err := registry.Gather()
		require.NoError(t, err)

		series := map[string]int{}
		for _, family := range families {
			series[family.GetName()] = len(family.GetMetric())
		}

		require.Equal(t, map[string]int{
			"windows_net_nic_info":             3,
			"windows_net_nic_operation_status": len(operStatus),
		}, series)
	}

	require.Equal(t, 1, strings.Count(log.String(), `nic="Adapter _2"`))
}
