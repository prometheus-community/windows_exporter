// PromQL building blocks shared by the failover cluster panels. Selectors are
// label matchers without braces; every function returns a PromQL string.
{
  // One series per Cluster Shared Volume. Every node reports all volumes of the
  // cluster, and volumes can share a display name or have none, so the GUID
  // identifies the volume.
  sharedVolume(name, selector, by='volume_guid, shared_volume'):
    'max by (%s) (windows_mscluster_shared_volumes_%s{%s})' % [by, name, selector],

  // Used share of each volume, from 0 to 1.
  sharedVolumeUsed(selector, by='volume_guid, shared_volume'):
    '1 - %s / %s' % [self.sharedVolume('free_bytes', selector, by), self.sharedVolume('total_bytes', selector, by)],

  // Adds volume_id, the first block of the GUID, for legends.
  sharedVolumeId(expr):
    'label_replace(%s, "volume_id", "$1", "volume_guid", "([^-]*).*")' % expr,
}
