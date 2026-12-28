// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package hyperv

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/prometheus-community/windows_exporter/internal/headers/hcs"
	"github.com/prometheus-community/windows_exporter/internal/labelcache"
	"github.com/prometheus-community/windows_exporter/internal/pdh"
	"github.com/prometheus-community/windows_exporter/internal/types"
	"github.com/prometheus/client_golang/prometheus"
)

// collectorHost Hyper-V Host metrics
type collectorHost struct {
	perfDataCollectorLogicalProcessor *pdh.Collector[perfDataCounterValuesHost]
	perfDataObjectLogicalProcessor    []perfDataCounterValuesHost

	vmProcessorCount          *prometheus.Desc
	hostLogicalProcessorCount *prometheus.Desc
	totalVMProcessorCount     *prometheus.Desc
}

type perfDataCounterValuesHost struct {
	Name string

	HypervisorLogicalProcessorTotalRunTimePercent float64 `perfdata:"% Total Run Time"`
}

// errNoProcessorCount is returned if the Host Compute Service answers without a
// valid processor count.
var errNoProcessorCount = errors.New("invalid virtual processor count")

// vmMemoryProperties is the "Memory" property of a compute system. It is the only
// HCS property type that exposes a virtual machine's processor allocation: every
// other documented type is rejected for VMMS-owned virtual machines.
type vmMemoryProperties struct {
	VirtualNodeCount int             `json:"VirtualNodeCount,omitempty"`
	VirtualNodes     []vmVirtualNode `json:"VirtualNodes,omitempty"`
}

type vmVirtualNode struct {
	VirtualNodeIndex      int `json:"VirtualNodeIndex"`
	PhysicalNodeNumber    int `json:"PhysicalNodeNumber"`
	VirtualProcessorCount int `json:"VirtualProcessorCount"`
}

func (c *Collector) buildHost() error {
	if err := hcs.Load(); err != nil {
		return err
	}

	var err error

	c.perfDataCollectorLogicalProcessor, err = pdh.NewCollector[perfDataCounterValuesHost](c.logger, pdh.CounterTypeRaw, "Hyper-V Hypervisor Logical Processor", pdh.InstancesAll)
	if err != nil {
		return fmt.Errorf("failed to create Hyper-V Hypervisor Logical Processor collector: %w", err)
	}

	c.buildHostDescriptors()

	return nil
}

func (c *Collector) buildHostDescriptors() {
	c.vmProcessorCount = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "vm_processors"),
		"Number of virtual processors assigned to the VM",
		[]string{"vm_id", "vm"},
		nil,
	)

	c.hostLogicalProcessorCount = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "host_logical_processors"),
		"Number of logical processors on the host",
		nil,
		nil,
	)

	c.totalVMProcessorCount = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, Name, "assigned_vm_processors"),
		"Total number of virtual processors assigned to all VMs",
		nil,
		nil,
	)
}

func (c *Collector) collectHost(ch chan<- prometheus.Metric, scrape *labelcache.Scrape) error {
	err := c.perfDataCollectorLogicalProcessor.Collect(&c.perfDataObjectLogicalProcessor)
	if err != nil {
		return fmt.Errorf("failed to collect Hyper-V Hypervisor Logical Processor metrics: %w", err)
	}

	// Host capacity does not depend on the Host Compute Service.
	ch <- scrape.MustNewConstMetric(
		c.hostLogicalProcessorCount,
		prometheus.GaugeValue,
		float64(len(c.perfDataObjectLogicalProcessor)),
	)

	systems, err := hcs.GetVirtualMachines()
	if err != nil {
		return fmt.Errorf("failed to get VM processor counts: %w", err)
	}

	return c.publishVMProcessors(ch, scrape, systems, getVMProcessorCount)
}

// publishVMProcessors publishes the processor count of every running VM and
// their total. A VM whose lookup fails is missing from the total, so the total
// is omitted then: a partial sum looks like a valid, lower allocation.
func (c *Collector) publishVMProcessors(ch chan<- prometheus.Metric, scrape *labelcache.Scrape, systems []hcs.Properties, processorCount func(vmID string) (int, error)) error {
	var (
		total float64
		errs  []error
	)

	for _, system := range systems {
		// HcsEnumerateComputeSystems does not populate State for VMMS-owned virtual
		// machines, so only skip a system when it reports a state that is not running.
		if system.State != "" && system.State != "Running" {
			continue
		}

		count, err := processorCount(system.ID)
		if errors.Is(err, hcs.ErrIDNotFound) || errors.Is(err, hcs.ErrAlreadyStopped) {
			// The VM stopped or moved to another host after the enumeration.
			c.logger.Debug("VM disappeared before its processor count was read",
				slog.String("vm_id", system.ID),
			)

			continue
		}

		if err != nil {
			errs = append(errs, fmt.Errorf("failed to get processor count for VM %s: %w", system.ID, err))

			continue
		}

		total += float64(count)

		ch <- scrape.MustNewConstMetric(
			c.vmProcessorCount,
			prometheus.GaugeValue,
			float64(count),
			system.ID, system.Name,
		)
	}

	if len(errs) != 0 {
		return errors.Join(errs...)
	}

	ch <- scrape.MustNewConstMetric(
		c.totalVMProcessorCount,
		prometheus.GaugeValue,
		total,
	)

	return nil
}

func getVMProcessorCount(vmID string) (int, error) {
	document, err := hcs.GetMemoryProperties(vmID)
	if err != nil {
		return 0, err
	}

	return parseVMProcessorCount(document)
}

// parseVMProcessorCount returns the processor count of a "Memory" property
// document. A running VM has at least one processor, so a document without
// processors is an error and not a count of 0.
func parseVMProcessorCount(document string) (int, error) {
	var properties struct {
		Memory *vmMemoryProperties `json:"Memory,omitempty"`
	}

	if err := json.Unmarshal([]byte(document), &properties); err != nil {
		return 0, fmt.Errorf("failed to unmarshal properties: %w", err)
	}

	if properties.Memory == nil {
		return 0, fmt.Errorf("%w: no memory properties", errNoProcessorCount)
	}

	// A virtual machine's processors are reported per virtual NUMA node.
	processorCount := 0

	for _, node := range properties.Memory.VirtualNodes {
		if node.VirtualProcessorCount < 0 {
			return 0, fmt.Errorf("%w: virtual node %d has %d processors", errNoProcessorCount, node.VirtualNodeIndex, node.VirtualProcessorCount)
		}

		processorCount += node.VirtualProcessorCount
	}

	if processorCount == 0 {
		return 0, fmt.Errorf("%w: no processors in %d virtual nodes", errNoProcessorCount, len(properties.Memory.VirtualNodes))
	}

	return processorCount, nil
}
