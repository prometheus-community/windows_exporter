// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package hyperv

import (
	"testing"

	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

func TestNameDynamicMemoryVMs(t *testing.T) {
	t.Parallel()

	rows := []perfDataCounterValuesDynamicMemoryVM{
		{Name: pdh.InstanceEmpty},
		{Name: pdh.InstanceEmpty, Occurrence: 1},
		{Name: pdh.InstanceEmpty, Occurrence: 2},
		{Name: "GitHubActions"},
		{Name: "GitHubActions", Occurrence: 1},
		// A VM named like a suffixed duplicate keeps its name.
		{Name: "dup#1"},
		{Name: "dup"},
		{Name: "dup", Occurrence: 1},
		{Name: "vm-------"},
	}

	nameDynamicMemoryVMs(rows)

	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Name)
	}

	require.Equal(t, []string{
		"(unknown)", "(unknown)#1", "(unknown)#2",
		"GitHubActions", "GitHubActions#1",
		"dup#1", "dup", "dup#2",
		"vm-------",
	}, names)
}

// TestNameDynamicMemoryVMsLiteralUnknown checks that a VM named "(unknown)"
// and an unnamed VM are published apart.
func TestNameDynamicMemoryVMsLiteralUnknown(t *testing.T) {
	t.Parallel()

	rows := []perfDataCounterValuesDynamicMemoryVM{
		{Name: pdh.InstanceEmpty},
		{Name: vmUnknown},
		{Name: pdh.InstanceEmpty, Occurrence: 1},
	}

	nameDynamicMemoryVMs(rows)

	require.Equal(t, "(unknown)#1", rows[0].Name)
	require.Equal(t, "(unknown)", rows[1].Name)
	require.Equal(t, "(unknown)#2", rows[2].Name)
}

// TestVirtualProcessorDuplicateVMs checks that the virtual processors of VMs
// with the same name are published with a suffixed vm label and an unchanged
// core label.
func TestVirtualProcessorDuplicateVMs(t *testing.T) {
	t.Parallel()

	c := New(nil)
	c.buildHypervisorVirtualProcessorDescriptors()

	c.perfDataObjectHypervisorVirtualProcessor = []perfDataCounterValuesHypervisorVirtualProcessor{
		{Name: "dup:Hv VP 0", HypervisorVirtualProcessorDispatches: 1},
		{Name: "dup:Hv VP 1", HypervisorVirtualProcessorDispatches: 2},
		{Name: "dup:Hv VP 0", Occurrence: 1, HypervisorVirtualProcessorDispatches: 3},
		{Name: "other:Hv VP 0", HypervisorVirtualProcessorDispatches: 4},
		// The first "web" VM has one core, the second two. pdh reports the
		// second VM's core 1 as the first occurrence of "web:Hv VP 1".
		{Name: "web:Hv VP 0", HypervisorVirtualProcessorDispatches: 5},
		{Name: "web:Hv VP 0", Occurrence: 1, HypervisorVirtualProcessorDispatches: 6},
		{Name: "web:Hv VP 1", HypervisorVirtualProcessorDispatches: 7},
	}

	registry := prometheus.NewPedanticRegistry()
	require.NoError(t, registry.Register(publishCollector(func(ch chan<- prometheus.Metric) error {
		return c.publishHypervisorVirtualProcessor(ch, nil)
	})))

	families, err := registry.Gather()
	require.NoError(t, err)

	got := map[string]float64{}

	for _, family := range families {
		if family.GetName() != "windows_hyperv_hypervisor_virtual_processor_dispatches_total" {
			continue
		}

		for _, metric := range family.GetMetric() {
			labels := map[string]string{}
			for _, label := range metric.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}

			got[labels["vm"]+"/"+labels["core"]] = metric.GetCounter().GetValue()
		}
	}

	require.Equal(t, map[string]float64{
		"dup/0": 1, "dup/1": 2, "dup#1/0": 3, "other/0": 4,
		"web/0": 5, "web#1/0": 6, "web#1/1": 7,
	}, got)
}

// TestVirtualProcessorVMNames checks that a VM name with a colon is published
// in full and that a malformed instance does not hide the other VMs.
func TestVirtualProcessorVMNames(t *testing.T) {
	t.Parallel()

	c := New(nil)
	c.buildHypervisorVirtualProcessorDescriptors()

	c.perfDataObjectHypervisorVirtualProcessor = []perfDataCounterValuesHypervisorVirtualProcessor{
		{Name: "malformed"},
		{Name: "web:prod:Hv VP 0"},
		{Name: "web:prod:Hv VP 1"},
		{Name: "other:Hv VP 0"},
	}

	ch := make(chan prometheus.Metric, 100)
	err := c.publishHypervisorVirtualProcessor(ch, nil)
	close(ch)

	require.ErrorContains(t, err, `"malformed"`)

	got := map[string]struct{}{}

	for metric := range ch {
		var m dto.Metric
		require.NoError(t, metric.Write(&m))

		labels := map[string]string{}
		for _, label := range m.GetLabel() {
			labels[label.GetName()] = label.GetValue()
		}

		got[labels["vm"]+"/"+labels["core"]] = struct{}{}
	}

	require.Equal(t, map[string]struct{}{"web:prod/0": {}, "web:prod/1": {}, "other/0": {}}, got)
}
