// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package hyperv

import (
	"errors"
	"fmt"
	"strings"

	"github.com/prometheus-community/windows_exporter/internal/labelcache"
	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/prometheus-community/windows_exporter/internal/types"
	"github.com/prometheus/client_golang/prometheus"
)

// collectorHypervisorVirtualProcessor Hyper-V Hypervisor Virtual Processor metrics
type collectorHypervisorVirtualProcessor struct {
	perfDataCollectorHypervisorVirtualProcessor *pdh.Collector[perfDataCounterValuesHypervisorVirtualProcessor]
	perfDataObjectHypervisorVirtualProcessor    []perfDataCounterValuesHypervisorVirtualProcessor

	// \Hyper-V Hypervisor Virtual Processor(*)\% Guest Run Time
	// \Hyper-V Hypervisor Virtual Processor(*)\% Hypervisor Run Time
	// \Hyper-V Hypervisor Virtual Processor(*)\% Remote Run Time
	hypervisorVirtualProcessorModeTimeTotal  *prometheus.Desc
	hypervisorVirtualProcessorRunTimeTotal   *prometheus.Desc
	hypervisorVirtualProcessorCPUWaitSeconds *prometheus.Desc // \Hyper-V Hypervisor Virtual Processor(*)\CPU Wait Time Per Dispatch
	hypervisorVirtualProcessorDispatches     *prometheus.Desc // \Hyper-V Hypervisor Virtual Processor(*)\Logical Processor Dispatches/sec
}

type perfDataCounterValuesHypervisorVirtualProcessor struct {
	Name       string
	Occurrence int

	// The run time counters and CPU Wait Time Per Dispatch are PERF_PRECISION_100NS_TIMER.
	// Their raw values are cumulative times, which pdh scales to seconds. Despite its name
	// and help text, CPU Wait Time Per Dispatch is the total wait time, not an average.
	HypervisorVirtualProcessorGuestRunTimePercent      float64 `perfdata:"% Guest Run Time"`
	HypervisorVirtualProcessorHypervisorRunTimePercent float64 `perfdata:"% Hypervisor Run Time"`
	HypervisorVirtualProcessorTotalRunTimePercent      float64 `perfdata:"% Total Run Time"`
	HypervisorVirtualProcessorRemoteRunTimePercent     float64 `perfdata:"% Remote Run Time"`
	HypervisorVirtualProcessorCPUWaitTimePerDispatch   float64 `perfdata:"CPU Wait Time Per Dispatch"`
	HypervisorVirtualProcessorDispatches               float64 `perfdata:"Logical Processor Dispatches/sec"`
}

func (c *Collector) buildHypervisorVirtualProcessor() error {
	var err error

	c.perfDataCollectorHypervisorVirtualProcessor, err = pdh.NewCollector[perfDataCounterValuesHypervisorVirtualProcessor](c.logger, pdh.CounterTypeRaw, "Hyper-V Hypervisor Virtual Processor", pdh.InstancesAll)
	if err != nil {
		return fmt.Errorf("failed to create Hyper-V Hypervisor Virtual Processor collector: %w", err)
	}

	c.buildHypervisorVirtualProcessorDescriptors()

	return nil
}

func (c *Collector) buildHypervisorVirtualProcessorDescriptors() {
	c.hypervisorVirtualProcessorModeTimeTotal = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "hypervisor_virtual_processor_mode_time_seconds_total"),
		"Time in seconds that processor spent in different modes (hypervisor, guest, remote)",
		[]string{"vm", "core", "state"},
		nil,
	)
	c.hypervisorVirtualProcessorRunTimeTotal = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "hypervisor_virtual_processor_run_time_seconds_total"),
		"Time in seconds that processor spent running",
		[]string{"vm", "core"},
		nil,
	)
	c.hypervisorVirtualProcessorCPUWaitSeconds = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "hypervisor_virtual_processor_cpu_wait_seconds_total"),
		"The time spent waiting for a virtual processor to be dispatched onto a logical processor. "+
			"Divide its rate by the rate of windows_hyperv_hypervisor_virtual_processor_dispatches_total for the average wait per dispatch.",
		[]string{"vm", "core"},
		nil,
	)
	c.hypervisorVirtualProcessorDispatches = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "hypervisor_virtual_processor_dispatches_total"),
		"The number of times the virtual processor was dispatched onto a logical processor.",
		[]string{"vm", "core"},
		nil,
	)
}

func (c *Collector) collectHypervisorVirtualProcessor(ch chan<- prometheus.Metric, scrape *labelcache.Scrape) error {
	err := c.perfDataCollectorHypervisorVirtualProcessor.Collect(&c.perfDataObjectHypervisorVirtualProcessor)
	if err != nil {
		return fmt.Errorf("failed to collect Hyper-V Hypervisor Virtual Processor metrics: %w", err)
	}

	return c.publishHypervisorVirtualProcessor(ch, scrape)
}

// assignVirtualProcessorVMs sets the Occurrence of each virtual processor row
// to the index of its VM among the VMs with the same name, so that all cores
// of one VM get the same vm label. pdh counts occurrences per instance name
// ("<VM>:Hv VP <n>"), which would give the second core of the second VM the
// occurrence of the first VM if the first VM has a single core. Windows lists
// the virtual processors of a VM together, starting with core 0, in the order
// that the rows keep, so each core 0 starts the next VM with that name.
func assignVirtualProcessorVMs(rows []perfDataCounterValuesHypervisorVirtualProcessor, coreIDs []string) {
	vms := make(map[string]int, len(rows))

	for i := range rows {
		if coreIDs[i] == "0" {
			vms[rows[i].Name]++
		}

		rows[i].Occurrence = max(vms[rows[i].Name]-1, 0)
	}
}

// parseVirtualProcessorName splits an instance name of the format
// "<VM Name>:Hv VP <vcore id>". The VM name can contain colons itself.
func parseVirtualProcessorName(name string) (string, string, error) {
	vmName, coreID, ok := strings.CutLast(name, ":Hv VP ")
	if !ok {
		return "", "", fmt.Errorf("unexpected format of Name in Hyper-V Hypervisor Virtual Processor: %q, expected %q", name, "<VM Name>:Hv VP <vcore id>")
	}

	return vmName, coreID, nil
}

func (c *Collector) publishHypervisorVirtualProcessor(ch chan<- prometheus.Metric, scrape *labelcache.Scrape) error {
	rows := c.perfDataObjectHypervisorVirtualProcessor[:0]
	coreIDs := make([]string, 0, len(c.perfDataObjectHypervisorVirtualProcessor))

	var errs []error

	for _, row := range c.perfDataObjectHypervisorVirtualProcessor {
		vmName, coreID, err := parseVirtualProcessorName(row.Name)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		row.Name = vmName
		rows = append(rows, row)
		coreIDs = append(coreIDs, coreID)
	}

	assignVirtualProcessorVMs(rows, coreIDs)

	// VMs with the same name report the same instance names, see suffixDuplicateVMs.
	suffixDuplicateVMs(rows,
		func(row *perfDataCounterValuesHypervisorVirtualProcessor) *string { return &row.Name },
		func(row *perfDataCounterValuesHypervisorVirtualProcessor) int { return row.Occurrence },
	)

	for i, data := range rows {
		vmName := data.Name
		coreID := coreIDs[i]

		ch <- scrape.MustNewConstMetric(
			c.hypervisorVirtualProcessorModeTimeTotal,
			prometheus.CounterValue,
			data.HypervisorVirtualProcessorHypervisorRunTimePercent,
			vmName, coreID, "hypervisor",
		)

		ch <- scrape.MustNewConstMetric(
			c.hypervisorVirtualProcessorModeTimeTotal,
			prometheus.CounterValue,
			data.HypervisorVirtualProcessorGuestRunTimePercent,
			vmName, coreID, "guest",
		)

		ch <- scrape.MustNewConstMetric(
			c.hypervisorVirtualProcessorModeTimeTotal,
			prometheus.CounterValue,
			data.HypervisorVirtualProcessorRemoteRunTimePercent,
			vmName, coreID, "remote",
		)

		ch <- scrape.MustNewConstMetric(
			c.hypervisorVirtualProcessorRunTimeTotal,
			prometheus.CounterValue,
			data.HypervisorVirtualProcessorTotalRunTimePercent,
			vmName, coreID,
		)

		ch <- scrape.MustNewConstMetric(
			c.hypervisorVirtualProcessorCPUWaitSeconds,
			prometheus.CounterValue,
			data.HypervisorVirtualProcessorCPUWaitTimePerDispatch,
			vmName, coreID,
		)

		ch <- scrape.MustNewConstMetric(
			c.hypervisorVirtualProcessorDispatches,
			prometheus.CounterValue,
			data.HypervisorVirtualProcessorDispatches,
			vmName, coreID,
		)
	}

	return errors.Join(errs...)
}
