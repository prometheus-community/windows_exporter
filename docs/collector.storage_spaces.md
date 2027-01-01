# storage_spaces collector

The storage_spaces collector exposes metrics about Storage Spaces storage pools and virtual disks.
It works on standalone hosts as well as on failover clusters using Storage Spaces Direct.

Storage pools and virtual disks only exist for Storage Spaces, for example the pool that Storage Spaces Direct builds
from the local drives of the cluster nodes. A failover cluster whose Cluster Shared Volumes are SAN LUNs (Fibre
Channel, iSCSI, SAS) has no storage pool, so this collector reports nothing there (see
[failover cluster storage architectures](https://learn.microsoft.com/en-us/windows-server/failover-clustering/storage-architectures)). The size and free space of Cluster
Shared Volumes are reported for both setups by the `shared_volumes` sub-collector of the
[`mscluster`](collector.mscluster.md) collector.

|||
-|-
Metric name prefix  | `storage_spaces`
Classes             | [`MSFT_StoragePool`](https://learn.microsoft.com/en-us/windows-hardware/drivers/storage/msft-storagepool), [`MSFT_VirtualDisk`](https://learn.microsoft.com/en-us/windows-hardware/drivers/storage/msft-virtualdisk)
Enabled by default? | No

## Flags

### `--collector.storage_spaces.enabled`
Comma-separated list of collectors to use, for example:
`--collector.storage_spaces.enabled=pool,virtual_disk`.
Matching is case-sensitive.

## Metrics

### Pool

| Name                                                             | Description                                                                                                          | Type  | Labels                            |
|------------------------------------------------------------------|----------------------------------------------------------------------------------------------------------------------|-------|-----------------------------------|
| `windows_storage_spaces_pool_info`                               | Storage pool information (value is always 1). `primordial` is `true` for the built-in primordial pool                | gauge | `pool`, `unique_id`, `primordial` |
| `windows_storage_spaces_pool_health_status`                      | Health status of the storage pool. 0: Healthy, 1: Warning, 2: Unhealthy, 5: Unknown                                  | gauge | `pool`, `unique_id`               |
| `windows_storage_spaces_pool_size_bytes`                         | Total size of the storage pool in bytes                                                                              | gauge | `pool`, `unique_id`               |
| `windows_storage_spaces_pool_allocated_size_bytes`               | Allocated size of the storage pool in bytes                                                                          | gauge | `pool`, `unique_id`               |
| `windows_storage_spaces_pool_operational_status`                 | Operational status codes reported for the storage pool (one series per status value)                                 | gauge | `pool`, `unique_id`, `status`     |
| `windows_storage_spaces_pool_thin_provisioning_alert_thresholds` | Thin provisioning alert thresholds configured for the storage pool, in percent (one series per configured threshold) | gauge | `pool`, `unique_id`, `threshold`  |

Windows always reports a built-in pool named `Primordial` next to the concrete pools.
It groups every local physical disk that can be pooled but is not yet part of a concrete pool, so its size is the sum of those disks and not usable pool capacity.
Only `windows_storage_spaces_pool_info` carries the `primordial` label.
Join on `unique_id` to restrict other pool metrics to concrete pools, as shown in the queries below.

### Virtual Disk

| Name                                                             | Description                                                                                                            | Type  | Labels              |
|------------------------------------------------------------------|------------------------------------------------------------------------------------------------------------------------|-------|---------------------|
| `windows_storage_spaces_virtual_disk_info`                       | Virtual disk information (value is always 1)                                                                           | gauge | `virtual_disk`, `unique_id` |
| `windows_storage_spaces_virtual_disk_health_status`              | Health status of the virtual disk. 0: Healthy, 1: Warning, 2: Unhealthy, 5: Unknown                                    | gauge | `virtual_disk`, `unique_id` |
| `windows_storage_spaces_virtual_disk_operational_status`         | Operational status codes reported for the virtual disk (one series per status value)                                   | gauge | `virtual_disk`, `unique_id`, `status` |
| `windows_storage_spaces_virtual_disk_size_bytes`                 | Total size of the virtual disk in bytes                                                                                | gauge | `virtual_disk`, `unique_id` |
| `windows_storage_spaces_virtual_disk_allocated_size_bytes`       | Allocated size of the virtual disk in bytes (capacity actually provisioned, excludes thin-provisioned unused capacity) | gauge | `virtual_disk`, `unique_id` |
| `windows_storage_spaces_virtual_disk_footprint_on_pool_bytes`    | Physical storage consumed by the virtual disk on the storage pool in bytes                                             | gauge | `virtual_disk`, `unique_id` |
| `windows_storage_spaces_virtual_disk_storage_efficiency_ratio`   | Storage efficiency ratio (AllocatedSize / FootprintOnPool), omitted while FootprintOnPool is 0                          | gauge | `virtual_disk`, `unique_id` |

The `status` label of `windows_storage_spaces_virtual_disk_operational_status` holds a value of the `OperationalStatus` property as a number.
A virtual disk can report several values at once, for example `3` and `53251` while a disk of its pool is missing.
The states that Microsoft [describes for Storage Spaces](https://learn.microsoft.com/en-us/windows-server/storage/storage-spaces/storage-spaces-states#virtual-disk-states) have these values:
`2` (OK), `3` (Degraded), `11` (In Service, Windows is repairing the virtual disk), `53250` (Detached), `53251` (Incomplete), `53275` (Suboptimal) and `53284` (No Redundancy).
A detached virtual disk has the health status `5` (Unknown), so its operational status `53250` is the only sign that it is detached.

### Example metric

```
windows_storage_spaces_pool_info{pool="Pool01",primordial="false",unique_id="{8f2c...}"} 1
windows_storage_spaces_pool_size_bytes{pool="Pool01",unique_id="{8f2c...}"} 1.0995116277760e+12
```

## Useful queries

Storage pool usage in percent, excluding the primordial pool
```
(
  windows_storage_spaces_pool_allocated_size_bytes / windows_storage_spaces_pool_size_bytes * 100
)
* on (instance, unique_id) group_left ()
  windows_storage_spaces_pool_info{primordial="false"}
```

Find virtual disks with low storage efficiency (over-provisioned)
```
windows_storage_spaces_virtual_disk_storage_efficiency_ratio < 0.5
```

Calculate total virtual disk capacity vs physical usage
```
sum(windows_storage_spaces_virtual_disk_size_bytes) / sum(windows_storage_spaces_virtual_disk_footprint_on_pool_bytes) * 100
```

## Alerting examples

#### Unhealthy storage pool
```yaml
- alert: StoragePoolUnhealthy
  expr: |
    (
      windows_storage_spaces_pool_health_status != 0
    )
    * on (instance, unique_id) group_left ()
      windows_storage_spaces_pool_info{primordial="false"}
  for: 10m
  labels:
    severity: warning
  annotations:
    summary: "Storage pool {{ $labels.pool }} is not healthy"
    description: "Storage pool {{ $labels.pool }} on {{ $labels.instance }} reports health status {{ $value }}."
```
