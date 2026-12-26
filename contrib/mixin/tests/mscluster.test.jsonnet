// Checks the PromQL the failover cluster helpers build. Run with
// jsonnet tests/mscluster.test.jsonnet. dashboard_queries.test.yaml evaluates
// the same expressions.
local m = import '../lib/mscluster.libsonnet';

local eq(name, got, want) =
  assert got == want : name + ':\n got  ' + got + '\n want ' + want;
  true;

std.all([
  eq(
    'sharedVolume',
    m.sharedVolume('total_bytes', 'job="a"'),
    'max by (volume_guid, shared_volume) (windows_mscluster_shared_volumes_total_bytes{job="a"})'
  ),
  eq(
    'sharedVolumeUsed',
    m.sharedVolumeUsed('job="a"', 'volume_guid'),
    '1 - max by (volume_guid) (windows_mscluster_shared_volumes_free_bytes{job="a"}) / max by (volume_guid) (windows_mscluster_shared_volumes_total_bytes{job="a"})'
  ),
  eq(
    'sharedVolumeId',
    m.sharedVolumeId(m.sharedVolumeUsed('job="a"')),
    'label_replace(1 - max by (volume_guid, shared_volume) (windows_mscluster_shared_volumes_free_bytes{job="a"}) / max by (volume_guid, shared_volume) (windows_mscluster_shared_volumes_total_bytes{job="a"}), "volume_id", "$1", "volume_guid", "([^-]*).*")'
  ),
])
