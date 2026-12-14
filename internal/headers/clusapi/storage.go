// SPDX-License-Identifier: MIT
//
// Copyright The Prometheus Authors

//go:build windows

package clusapi

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// CLUSCTL_RESOURCE_STORAGE_GET_DISK_INFO_EX, available since Windows
	// Server 2008. The EX2 variant needs Windows Server 2016 and adds nothing
	// that the collector publishes.
	// https://learn.microsoft.com/en-us/previous-versions/windows/desktop/mscs/clusctl-resource-storage-get-disk-info-ex
	resourceStorageGetDiskInfoEx = 0x010001f1

	// CLUSCTL_RESOURCE_STORAGE_GET_SHARED_VOLUME_STATES, available since
	// Windows Server 2008 R2. Without a host node it runs on the owner node.
	// https://learn.microsoft.com/en-us/previous-versions/windows/desktop/mscs/clusctl-resource-storage-get-shared-volume-states
	resourceStorageGetSharedVolumeStates = 0x014002a2

	// maximumAllowed is MAXIMUM_ALLOWED, an access mask OpenClusterEx and
	// OpenClusterResourceEx accept.
	maximumAllowed = 0x02000000
)

// SharedVolumes holds the partitions of the storage class resources and the
// per-node states of those that are Cluster Shared Volumes.
type SharedVolumes struct {
	Partitions []Partition
	States     []SharedVolumeState

	// StatesAccessDenied is set when the account may not run the state query,
	// which needs full cluster access. States is then empty; the partitions
	// are still read.
	StatesAccessDenied bool
}

// Partition is one CLUS_PARTITION_INFO_EX entry of a storage class resource.
type Partition struct {
	Resource    string
	DeviceName  string
	VolumeLabel string
	VolumeGUID  windows.GUID
	TotalBytes  uint64
	FreeBytes   uint64
}

// DiskPartitions reads the partitions of every storage class resource, the
// source of the MSCluster_DiskPartition WMI class. Resources that do not
// support the disk information control code are skipped. Successful
// partitions are retained alongside joined failures.
func (c *Cluster) DiskPartitions(deadline time.Time) ([]Partition, error) {
	volumes, err := c.readStorage(deadline, false)

	return volumes.Partitions, err
}

// SharedVolumes reads the partitions like DiskPartitions, and the per-node
// state of every Cluster Shared Volume among them.
func (c *Cluster) SharedVolumes(deadline time.Time) (SharedVolumes, error) {
	return c.readStorage(deadline, true)
}

func (c *Cluster) readStorage(deadline time.Time, withStates bool) (_ SharedVolumes, resultErr error) {
	for _, proc := range []*windows.LazyProc{openCluster, openEnum, nextEnum, closeEnum, openResource, closeResource, resourceControl} {
		if err := proc.Find(); err != nil {
			return SharedVolumes{}, fmt.Errorf("load ClusAPI: %w: %w", errors.ErrUnsupported, err)
		}
	}

	if err := c.begin(deadline); err != nil {
		return SharedVolumes{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, c.end(resultErr)) }()

	if err := c.open(); err != nil {
		return SharedVolumes{}, err
	}

	var volumes SharedVolumes

	err := c.enumerate(enumResource, "resource", deadline, func(name objectName) error {
		partitions, states, err := c.readResourcePartitions(name, deadline, withStates)
		volumes.Partitions = append(volumes.Partitions, partitions...)
		volumes.States = append(volumes.States, states...)

		if errors.Is(err, errStatesAccessDenied) {
			// The access check is per cluster, so the other resources would
			// fail the same way: skip their state query.
			volumes.StatesAccessDenied = true
			withStates = false

			return nil
		}

		return err
	})

	return volumes, err
}

func (c *Cluster) readResourcePartitions(name objectName, deadline time.Time, withStates bool) (_ []Partition, _ []SharedVolumeState, resultErr error) {
	if err := checkDeadline(deadline); err != nil {
		return nil, nil, err
	}

	handle, err := openObject(openResource, c.handle, name)
	if errors.Is(err, windows.ERROR_RESOURCE_NOT_FOUND) {
		return nil, nil, errObjectDeleted
	}

	if err != nil {
		return nil, nil, fmt.Errorf("OpenClusterResourceEx: %w", err)
	}
	defer func() {
		if err := closeObject(closeResource, handle); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("CloseClusterResource: %w", err))
		}
	}()

	data, err := c.scratch.resourceControl(handle, resourceGetClassInfo, 8, deadline)
	if err != nil {
		return nil, nil, fmt.Errorf("class information: %w", err)
	}

	if class, _ := parseResourceClassInfo(data); class != resourceClassStorage {
		return nil, nil, nil
	}

	data, err = c.scratch.resourceControl(handle, resourceStorageGetDiskInfoEx, propertyListBufferSize, deadline)
	if errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) {
		// Storage class resources such as storage pools have no disk layout.
		return nil, nil, nil
	}

	if err != nil {
		return nil, nil, fmt.Errorf("CLUSCTL_RESOURCE_STORAGE_GET_DISK_INFO_EX: %w", err)
	}

	partitions, err := ParseDiskPartitions(data)
	for index := range partitions {
		partitions[index].Resource = name.name
	}

	if err != nil || !withStates || len(partitions) == 0 {
		return partitions, nil, err
	}

	// The partition path does not tell a CSV apart: depending on the Windows
	// version it is C:\ClusterStorage\<name> or the volume GUID path. Ask every
	// storage resource with partitions; a disk that is no CSV, such as a disk
	// witness, fails the control and has no state.
	data, err = c.sharedVolumeStates(name, deadline)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return partitions, nil, errStatesAccessDenied
	}

	if errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) {
		// The disk is no CSV, for example the ClusterPerformanceHistory disk
		// on Storage Spaces Direct, whose path is also a volume GUID path.
		return partitions, nil, nil
	}

	if err != nil {
		if isSharedVolume(partitions) {
			return partitions, nil, fmt.Errorf("CLUSCTL_RESOURCE_STORAGE_GET_SHARED_VOLUME_STATES: %w", err)
		}

		return partitions, nil, nil
	}

	states, err := ParseSharedVolumeStates(data)
	for index := range states {
		states[index].Resource = name.name
	}

	if err != nil {
		err = fmt.Errorf("CLUSCTL_RESOURCE_STORAGE_GET_SHARED_VOLUME_STATES: %w", err)
	}

	return partitions, states, err
}

// errStatesAccessDenied reports that the account may not run the CSV state query.
var errStatesAccessDenied = errors.New("CLUSCTL_RESOURCE_STORAGE_GET_SHARED_VOLUME_STATES: access denied")

// sharedVolumeStates runs CLUSCTL_RESOURCE_STORAGE_GET_SHARED_VOLUME_STATES.
// The control code carries CLUS_ACCESS_WRITE although it only reads, so a
// handle opened with GENERIC_READ is refused with ERROR_ACCESS_DENIED. Open a
// separate handle with MAXIMUM_ALLOWED for this call only: it gets write access
// when the account has it, as LocalSystem does, and the other queries keep
// their read-only handle. If the read-only cluster handle limits the resource
// handle, retry through a cluster handle opened with MAXIMUM_ALLOWED.
func (c *Cluster) sharedVolumeStates(name objectName, deadline time.Time) ([]byte, error) {
	data, err := c.sharedVolumeStatesVia(c.handle, name, deadline)
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return data, err
	}

	cluster, _, callErr := openCluster.Call(0, maximumAllowed, 0)
	if cluster == 0 {
		return nil, errors.Join(err, fmt.Errorf("OpenClusterEx: %w", callError(callErr)))
	}
	defer closeCluster.Call(cluster) //nolint:errcheck // the result was read already

	return c.sharedVolumeStatesVia(cluster, name, deadline)
}

func (c *Cluster) sharedVolumeStatesVia(cluster uintptr, name objectName, deadline time.Time) ([]byte, error) {
	handle, _, err := openResource.Call(cluster, uintptr(unsafe.Pointer(&name.units[0])), maximumAllowed, 0)
	if handle == 0 {
		return nil, fmt.Errorf("OpenClusterResourceEx: %w", callError(err))
	}
	defer closeResource.Call(handle) //nolint:errcheck // the result was read already

	return c.scratch.resourceControl(handle, resourceStorageGetSharedVolumeStates, propertyListBufferSize, deadline)
}

// isSharedVolume reports whether a storage resource looks like a Cluster
// Shared Volume, so a failed state query is reported instead of skipped.
// A CSV is mounted below ClusterStorage or, on newer releases, reported by its
// volume GUID path; other cluster disks have a drive letter.
func isSharedVolume(partitions []Partition) bool {
	for _, partition := range partitions {
		path := strings.ToLower(partition.DeviceName)
		if strings.Contains(path, `\clusterstorage\`) || strings.HasPrefix(path, `\\?\volume{`) {
			return true
		}
	}

	return false
}

// CLUSPROP_SYNTAX_PARTITION_INFO_EX: CLUSPROP_TYPE_PARTITION_INFO_EX (13) with
// CLUSPROP_FORMAT_BINARY (1).
const syntaxPartitionInfoEx = 13<<16 | 1

// Byte offsets in CLUS_PARTITION_INFO_EX. MAX_PATH is 260 WCHARs; the
// structure is 1160 bytes with or without natural alignment of the
// ULARGE_INTEGER members.
// https://learn.microsoft.com/en-us/previous-versions/windows/desktop/api/clusapi/ns-clusapi-clus_partition_info_ex
const (
	partitionDeviceNameOffset  = 4
	partitionVolumeLabelOffset = partitionDeviceNameOffset + 260*2
	partitionTotalSizeOffset   = partitionVolumeLabelOffset + 260*2 + 3*4 + 32*2
	partitionFreeSizeOffset    = partitionTotalSizeOffset + 8
	partitionVolumeGUIDOffset  = partitionFreeSizeOffset + 8 + 2*4
	partitionInfoExSize        = partitionVolumeGUIDOffset + 16
)

// ParseDiskPartitions decodes the CLUSPROP_PARTITION_INFO_EX entries of a
// CLUSCTL_RESOURCE_STORAGE_GET_DISK_INFO_EX value list. Other entries, such as
// the disk signature or size, are skipped.
func ParseDiskPartitions(data []byte) ([]Partition, error) {
	values, err := ParseValueList(data)
	if err != nil {
		return nil, err
	}

	var partitions []Partition

	for _, value := range values {
		if value.Syntax != syntaxPartitionInfoEx {
			continue
		}

		partition, err := parsePartitionInfoEx(value.Data)
		if err != nil {
			return partitions, err
		}

		partitions = append(partitions, partition)
	}

	return partitions, nil
}

func parsePartitionInfoEx(data []byte) (Partition, error) {
	if len(data) < partitionInfoExSize {
		return Partition{}, fmt.Errorf("partition information has %d bytes, want at least %d", len(data), partitionInfoExSize)
	}

	// Fixed-size WCHAR arrays decode up to their first NUL, like WMI strings.
	deviceName := decodeString(data[partitionDeviceNameOffset:partitionVolumeLabelOffset])
	volumeLabel := decodeString(data[partitionVolumeLabelOffset : partitionVolumeLabelOffset+260*2])

	guid := data[partitionVolumeGUIDOffset:partitionInfoExSize]

	return Partition{
		DeviceName:  deviceName,
		VolumeLabel: volumeLabel,
		VolumeGUID: windows.GUID{
			Data1: binary.LittleEndian.Uint32(guid),
			Data2: binary.LittleEndian.Uint16(guid[4:]),
			Data3: binary.LittleEndian.Uint16(guid[6:]),
			Data4: [8]byte(guid[8:16]),
		},
		TotalBytes: binary.LittleEndian.Uint64(data[partitionTotalSizeOffset:]),
		FreeBytes:  binary.LittleEndian.Uint64(data[partitionFreeSizeOffset:]),
	}, nil
}
