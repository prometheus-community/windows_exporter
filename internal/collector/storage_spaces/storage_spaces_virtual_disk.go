// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package storage_spaces

import (
	"fmt"
	"strconv"
	"time"

	"github.com/prometheus-community/windows_exporter/internal/mi"
	"github.com/prometheus-community/windows_exporter/internal/types"
	"github.com/prometheus/client_golang/prometheus"
)

const nameVirtualDisk = Name + "_virtual_disk"

type collectorVirtualDisk struct {
	virtualDiskMIQuery mi.Query

	virtualDiskInfo              *prometheus.Desc
	virtualDiskHealthStatus      *prometheus.Desc
	virtualDiskOperationalStatus *prometheus.Desc
	virtualDiskSize              *prometheus.Desc
	virtualDiskAllocatedSize     *prometheus.Desc
	virtualDiskFootprintOnPool   *prometheus.Desc
	virtualDiskStorageEfficiency *prometheus.Desc
}

// msftVirtualDisk represents the MSFT_VirtualDisk WMI class
type msftVirtualDisk struct {
	FriendlyName    string `mi:"FriendlyName"`
	UniqueId        string `mi:"UniqueId"`
	HealthStatus    uint16 `mi:"HealthStatus"`
	Size            uint64 `mi:"Size"`
	AllocatedSize   uint64 `mi:"AllocatedSize"`
	FootprintOnPool uint64 `mi:"FootprintOnPool"`
	// OperationalStatus is a uint16 array and requires the mi UINT16A support from #2490.
	OperationalStatus []uint16 `mi:"OperationalStatus"`
}

func (c *Collector) buildVirtualDisk() error {
	wmiSelect := "FriendlyName,UniqueId,HealthStatus,Size,AllocatedSize,FootprintOnPool,OperationalStatus"

	virtualDiskMIQuery, err := mi.NewQuery(fmt.Sprintf("SELECT %s FROM MSFT_VirtualDisk", wmiSelect))
	if err != nil {
		return fmt.Errorf("failed to create WMI query: %w", err)
	}

	c.virtualDiskMIQuery = virtualDiskMIQuery

	c.virtualDiskInfo = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, nameVirtualDisk, "info"),
		"Virtual disk information (value is always 1)",
		[]string{"virtual_disk", "unique_id"},
		nil,
	)

	c.virtualDiskHealthStatus = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, nameVirtualDisk, "health_status"),
		"Health status of the virtual disk. 0: Healthy, 1: Warning, 2: Unhealthy, 5: Unknown",
		[]string{"virtual_disk", "unique_id"},
		nil,
	)

	c.virtualDiskOperationalStatus = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, nameVirtualDisk, "operational_status"),
		"Operational status codes reported for the virtual disk (one series per status value)",
		[]string{"virtual_disk", "unique_id", "status"},
		nil,
	)

	c.virtualDiskSize = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, nameVirtualDisk, "size_bytes"),
		"Total size of the virtual disk in bytes",
		[]string{"virtual_disk", "unique_id"},
		nil,
	)

	c.virtualDiskAllocatedSize = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, nameVirtualDisk, "allocated_size_bytes"),
		"Allocated size of the virtual disk in bytes (capacity actually provisioned, excludes thin-provisioned unused capacity)",
		[]string{"virtual_disk", "unique_id"},
		nil,
	)

	c.virtualDiskFootprintOnPool = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, nameVirtualDisk, "footprint_on_pool_bytes"),
		"Physical storage consumed by the virtual disk on the storage pool in bytes",
		[]string{"virtual_disk", "unique_id"},
		nil,
	)

	c.virtualDiskStorageEfficiency = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, nameVirtualDisk, "storage_efficiency_ratio"),
		"Storage efficiency ratio (AllocatedSize / FootprintOnPool), omitted while FootprintOnPool is 0",
		[]string{"virtual_disk", "unique_id"},
		nil,
	)

	var dst []msftVirtualDisk

	if err := c.miSession.Query(&dst, mi.NamespaceRootStorage, c.virtualDiskMIQuery, mi.BuildQueryTimeout); err != nil {
		return fmt.Errorf("WMI query failed: %w", err)
	}

	return nil
}

func (c *Collector) collectVirtualDisk(ch chan<- prometheus.Metric, maxScrapeDuration time.Duration) error {
	var dst []msftVirtualDisk

	if err := c.miSession.Query(&dst, mi.NamespaceRootStorage, c.virtualDiskMIQuery, maxScrapeDuration); err != nil {
		return fmt.Errorf("WMI query failed: %w", err)
	}

	for _, vdisk := range dst {
		ch <- prometheus.MustNewConstMetric(
			c.virtualDiskInfo,
			prometheus.GaugeValue,
			1.0,
			vdisk.FriendlyName,
			vdisk.UniqueId,
		)

		ch <- prometheus.MustNewConstMetric(
			c.virtualDiskHealthStatus,
			prometheus.GaugeValue,
			float64(vdisk.HealthStatus),
			vdisk.FriendlyName,
			vdisk.UniqueId,
		)

		for _, status := range vdisk.OperationalStatus {
			ch <- prometheus.MustNewConstMetric(
				c.virtualDiskOperationalStatus,
				prometheus.GaugeValue,
				1.0,
				vdisk.FriendlyName,
				vdisk.UniqueId,
				strconv.Itoa(int(status)),
			)
		}

		ch <- prometheus.MustNewConstMetric(
			c.virtualDiskSize,
			prometheus.GaugeValue,
			float64(vdisk.Size),
			vdisk.FriendlyName,
			vdisk.UniqueId,
		)

		ch <- prometheus.MustNewConstMetric(
			c.virtualDiskAllocatedSize,
			prometheus.GaugeValue,
			float64(vdisk.AllocatedSize),
			vdisk.FriendlyName,
			vdisk.UniqueId,
		)

		ch <- prometheus.MustNewConstMetric(
			c.virtualDiskFootprintOnPool,
			prometheus.GaugeValue,
			float64(vdisk.FootprintOnPool),
			vdisk.FriendlyName,
			vdisk.UniqueId,
		)

		// AllocatedSize (not Size) is the correct numerator: Size is the
		// thin-provisioned ceiling, while AllocatedSize reflects the capacity
		// actually provisioned. Using Size inflates the ratio on thin-provisioned
		// disks (e.g. S2D FTT2 CSVs).
		// Without a footprint the ratio is undefined; skip it instead of
		// publishing 0.
		if vdisk.FootprintOnPool > 0 {
			ch <- prometheus.MustNewConstMetric(
				c.virtualDiskStorageEfficiency,
				prometheus.GaugeValue,
				float64(vdisk.AllocatedSize)/float64(vdisk.FootprintOnPool),
				vdisk.FriendlyName,
				vdisk.UniqueId,
			)
		}
	}

	return nil
}
