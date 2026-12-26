local m = import '../lib/mscluster.libsonnet';
local b = import 'builders.libsonnet';

// Cluster Shared Volume panels, shared by the Failover Cluster tab and the
// Storage tab of the Hyper-V cluster dashboard. Every node reports all CSVs of
// its cluster, so the queries keep one series per volume.
{
  table(id, selector):
    b.joinedTable(id, 'Cluster Shared Volumes', 'Size, free space and used share of each Cluster Shared Volume. Volumes with the same name differ in their GUID. Requires the mscluster collector.', 'volume_guid', [
      // Only the first query has the name, so that the joined rows have it once.
      m.sharedVolume('total_bytes', selector),
      m.sharedVolume('free_bytes', selector, 'volume_guid'),
      m.sharedVolumeUsed(selector, 'volume_guid'),
    ], [
      ['shared_volume', 'Volume'],
      ['Value #A', 'Size'],
      ['Value #B', 'Free'],
      ['Value #C', 'Used'],
      ['volume_guid', 'Volume GUID'],
    ], [
      { matcher: { id: 'byRegexp', options: '^(Size|Free)$' }, properties: [{ id: 'unit', value: 'bytes' }] },
      {
        matcher: { id: 'byName', options: 'Used' },
        properties: [
          { id: 'unit', value: 'percentunit' },
          { id: 'min', value: 0 },
          { id: 'max', value: 1 },
          { id: 'decimals', value: 1 },
          { id: 'thresholds', value: { mode: 'absolute', steps: b.levels(0.8, 0.9) } },
          { id: 'color', value: { mode: 'thresholds' } },
          { id: 'custom.cellOptions', value: { mode: 'basic', type: 'gauge', valueDisplayMode: 'text' } },
        ],
      },
    ]),

  usage(id, selector):
    b.graph(id, 'Cluster Shared Volume usage', 'Used share of each Cluster Shared Volume. Thin provisioned virtual hard disks keep growing into the free space.', 'percentunit', [
      [m.sharedVolumeId(m.sharedVolumeUsed(selector)), '{{shared_volume}} ({{volume_id}})'],
    ])
    + b.panel.withDefaults({ max: 1, custom: { thresholdsStyle: { mode: 'dashed' } }, thresholds: { steps: b.levels(0.8, 0.9) } }),
}
