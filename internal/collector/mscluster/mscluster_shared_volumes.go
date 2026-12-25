// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package mscluster

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/prometheus-community/windows_exporter/internal/headers/clusapi"
	"github.com/prometheus-community/windows_exporter/internal/types"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sys/windows"
)

const nameSharedVolumes = Name + "_shared_volumes"

type sharedVolumesSource interface {
	DiskPartitions(deadline time.Time) ([]clusapi.Partition, error)
	SharedVolumeStates(deadline time.Time) (clusapi.SharedVolumeStates, error)
	Close() error
}

type collectorSharedVolumes struct {
	sharedVolumesSource sharedVolumesSource

	// sharedVolumesLogger reports a denied state query once, not every scrape.
	sharedVolumesLogger       *slog.Logger
	sharedVolumesAccessWarned bool

	sharedVolumesInfo                    *prometheus.Desc
	sharedVolumesTotalSize               *prometheus.Desc
	sharedVolumesFreeSpace               *prometheus.Desc
	sharedVolumesState                   *prometheus.Desc
	sharedVolumesRedirectedIOReason      *prometheus.Desc
	sharedVolumesBlockRedirectedIOReason *prometheus.Desc
}

// sharedVolumeStates names the CLUSTER_SHARED_VOLUME_STATE values in the
// terms of Get-ClusterSharedVolumeState. Active is direct access.
//
//nolint:gochecknoglobals
var sharedVolumeStates = []struct {
	value uint32
	name  string
}{
	{clusapi.SharedVolumeStateUnavailable, "unavailable"},
	{clusapi.SharedVolumeStatePaused, "paused"},
	{clusapi.SharedVolumeStateActive, "direct"},
	{clusapi.SharedVolumeStateActiveRedirected, "file_system_redirected"},
	{clusapi.SharedVolumeStateActiveBlockRedirected, "block_redirected"},
}

type sharedVolumeReason struct {
	flag uint64
	name string
}

// sharedVolumeRedirectedIOReasons are the RedirectedIOReason flags of
// CLUSTER_SHARED_VOLUME_STATE_INFO_EX, named after clusapi.h.
//
//nolint:gochecknoglobals
var sharedVolumeRedirectedIOReasons = []sharedVolumeReason{
	{0x01, "user_request"},
	{0x02, "unsafe_file_system_filter"},
	{0x04, "unsafe_volume_filter"},
	{0x08, "file_system_tiering"},
	{0x10, "bitlocker_initializing"},
	{0x20, "refs"},
}

// sharedVolumeBlockRedirectedIOReasons are the VolumeRedirectedIOReason flags
// of clusapi.h, BlockRedirectedIOReason in [MS-CMRP].
//
//nolint:gochecknoglobals
var sharedVolumeBlockRedirectedIOReasons = []sharedVolumeReason{
	{0x01, "no_disk_connectivity"},
	{0x02, "storage_space_not_attached"},
	{0x04, "volume_replication_enabled"},
}

// msClusterDiskPartition represents the MSCluster_DiskPartition WMI class. The
// collector reads ClusAPI; the parity test compares against this WMI model.
// TotalSize and FreeSpace are megabytes.
type msClusterDiskPartition struct {
	Name       string `mi:"Name"`
	Path       string `mi:"Path"`
	TotalSize  uint64 `mi:"TotalSize"`
	FreeSpace  uint64 `mi:"FreeSpace"`
	Volume     string `mi:"VolumeLabel"`
	VolumeGuid string `mi:"VolumeGuid"`
}

func (c *Collector) buildSharedVolumes() error {
	source, err := clusapi.Open()
	if err != nil {
		return err
	}

	c.sharedVolumesSource = source
	c.buildSharedVolumesDescriptors()

	return nil
}

func (c *Collector) buildSharedVolumesDescriptors() {
	c.sharedVolumesInfo = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, nameSharedVolumes, "info"),
		"Cluster Shared Volumes information (value is always 1)",
		[]string{"shared_volume", "path", "volume_guid"},
		nil,
	)

	c.sharedVolumesTotalSize = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, nameSharedVolumes, "total_bytes"),
		"Total size of the Cluster Shared Volume in bytes",
		[]string{"shared_volume", "volume_guid"},
		nil,
	)

	c.sharedVolumesFreeSpace = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, nameSharedVolumes, "free_bytes"),
		"Free space on the Cluster Shared Volume in bytes",
		[]string{"shared_volume", "volume_guid"},
		nil,
	)

	c.sharedVolumesState = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, nameSharedVolumes, "state"),
		"Access mode of the Cluster Shared Volume on the node (1 for the current state). "+
			"file_system_redirected is normal for ReFS volumes, as on Storage Spaces Direct",
		[]string{"shared_volume", "volume_guid", "node", "state"},
		nil,
	)

	c.sharedVolumesRedirectedIOReason = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, nameSharedVolumes, "redirected_io_reason"),
		"Reasons for file system redirected access of the Cluster Shared Volume on the node (1 if the reason applies)",
		[]string{"shared_volume", "volume_guid", "node", "reason"},
		nil,
	)

	c.sharedVolumesBlockRedirectedIOReason = prometheus.NewDesc(
		prometheus.BuildFQName(types.Namespace, nameSharedVolumes, "block_redirected_io_reason"),
		"Reasons for block redirected access of the Cluster Shared Volume on the node (1 if the reason applies)",
		[]string{"shared_volume", "volume_guid", "node", "reason"},
		nil,
	)
}

func (c *Collector) collectSharedVolumes(ch chan<- prometheus.Metric, maxScrapeDuration time.Duration) error {
	if c.sharedVolumesSource == nil {
		return errNotBuilt(subCollectorSharedVolumes)
	}

	scrapeStarted := time.Now()

	partitions, resultErr := callSource(maxScrapeDuration, c.sharedVolumesSource.DiskPartitions)

	// Publish size and free space before the state query. If that query hangs,
	// the scrape ends before callSource gives up, and later metrics are dropped.
	c.publishSharedVolumeCapacity(ch, partitions)

	// The state query is a separate read with the rest of the budget.
	var states clusapi.SharedVolumeStates

	budget, err := remainingBudget(maxScrapeDuration, scrapeStarted)
	if err == nil {
		states, err = callSource(budget, c.sharedVolumesSource.SharedVolumeStates)
	}

	if err != nil {
		resultErr = errors.Join(resultErr, fmt.Errorf("shared volume states: %w", err))
	}

	c.publishSharedVolumeStates(ch, partitions, states)

	return resultErr
}

func (c *Collector) publishSharedVolumeCapacity(ch chan<- prometheus.Metric, partitions []clusapi.Partition) {
	for _, partition := range partitions {
		volume := strings.TrimRight(partition.VolumeLabel, " ")
		volumeGUID := formatVolumeGUID(partition.VolumeGUID)

		ch <- prometheus.MustNewConstMetric(
			c.sharedVolumesInfo,
			prometheus.GaugeValue,
			1.0,
			volume,
			partition.DeviceName,
			volumeGUID,
		)

		// MSCluster_DiskPartition reports whole megabytes; keep that resolution.
		ch <- prometheus.MustNewConstMetric(
			c.sharedVolumesTotalSize,
			prometheus.GaugeValue,
			float64(partition.TotalBytes>>20)*1024*1024,
			volume,
			volumeGUID,
		)

		ch <- prometheus.MustNewConstMetric(
			c.sharedVolumesFreeSpace,
			prometheus.GaugeValue,
			float64(partition.FreeBytes>>20)*1024*1024,
			volume,
			volumeGUID,
		)
	}
}

// publishSharedVolumeStates publishes the access mode of every volume and node.
// The partitions supply the labels of the matching volumes.
func (c *Collector) publishSharedVolumeStates(ch chan<- prometheus.Metric, partitions []clusapi.Partition, states clusapi.SharedVolumeStates) {
	if states.AccessDenied && !c.sharedVolumesAccessWarned {
		c.sharedVolumesAccessWarned = true

		logger := c.sharedVolumesLogger
		if logger == nil {
			logger = slog.Default()
		}

		logger.Warn("skipping the Cluster Shared Volume state metrics: the query needs full cluster access. " +
			"Run the exporter as LocalSystem, or grant the account with Grant-ClusterAccess -Full")
	}

	for _, state := range states.States {
		volume, volumeGUID := sharedVolumeLabels(state, partitions)
		c.publishSharedVolumeState(ch, state, volume, volumeGUID)
	}
}

func (c *Collector) publishSharedVolumeState(ch chan<- prometheus.Metric, state clusapi.SharedVolumeState, volume, volumeGUID string) {
	known := false

	for _, entry := range sharedVolumeStates {
		value := 0.0
		if state.State == entry.value {
			value = 1.0
			known = true
		}

		ch <- prometheus.MustNewConstMetric(c.sharedVolumesState, prometheus.GaugeValue, value, volume, volumeGUID, state.NodeName, entry.name)
	}

	if !known {
		ch <- prometheus.MustNewConstMetric(c.sharedVolumesState, prometheus.GaugeValue, 1.0, volume, volumeGUID, state.NodeName, "unknown")
	}

	// The structure without reasons comes from clusters older than Windows
	// Server 2012 R2; publishing zeros there would claim "no reason".
	if !state.HasReasons {
		return
	}

	publishSharedVolumeReasons(ch, c.sharedVolumesRedirectedIOReason, sharedVolumeRedirectedIOReasons, state.RedirectedIOReason, volume, volumeGUID, state.NodeName)
	publishSharedVolumeReasons(ch, c.sharedVolumesBlockRedirectedIOReason, sharedVolumeBlockRedirectedIOReasons, state.BlockRedirectedIOReason, volume, volumeGUID, state.NodeName)
}

// publishSharedVolumeReasons publishes one series per known flag, and
// reason="other" when bits outside the known flags are set.
func publishSharedVolumeReasons(ch chan<- prometheus.Metric, desc *prometheus.Desc, reasons []sharedVolumeReason, bits uint64, volume, volumeGUID, node string) {
	remaining := bits

	for _, reason := range reasons {
		value := 0.0
		if bits&reason.flag != 0 {
			value = 1.0
		}

		remaining &^= reason.flag

		ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, value, volume, volumeGUID, node, reason.name)
	}

	if remaining != 0 {
		ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, 1.0, volume, volumeGUID, node, "other")
	}
}

// sharedVolumeLabels returns the shared_volume and volume_guid labels of a
// state, taken from the matching partition so the series join with
// windows_mscluster_shared_volumes_info. A state without a matching GUID uses
// the only partition of its resource, then the volume's friendly name.
func sharedVolumeLabels(state clusapi.SharedVolumeState, partitions []clusapi.Partition) (string, string) {
	guid, hasGUID := state.VolumeGUID()

	var (
		match   *clusapi.Partition
		matches int
	)

	for index := range partitions {
		partition := &partitions[index]

		if hasGUID && formatVolumeGUID(partition.VolumeGUID) == guid {
			return strings.TrimRight(partition.VolumeLabel, " "), guid
		}

		if partition.Resource == state.Resource {
			match = partition
			matches++
		}
	}

	if matches == 1 {
		return strings.TrimRight(match.VolumeLabel, " "), formatVolumeGUID(match.VolumeGUID)
	}

	name := state.FriendlyName
	if name == "" {
		name = state.VolumeName
	}

	return name, guid
}

// formatVolumeGUID matches MSCluster_DiskPartition.VolumeGuid: lower case,
// without braces.
func formatVolumeGUID(guid windows.GUID) string {
	return fmt.Sprintf("%08x-%04x-%04x-%x-%x",
		guid.Data1, guid.Data2, guid.Data3, guid.Data4[:2], guid.Data4[2:])
}
