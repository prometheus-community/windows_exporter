{
  local c = self._config,
  local a = (import '../lib/alerts.libsonnet')(c),
  prometheusAlerts+:: {
    groups+: a.group('windows-time', collectors=['time'], rules=[
      {
        alert: 'WindowsClockNotSynchronising',
        expr: |||
          windows_time_ntp_client_time_sources{%(windowsExporterSelector)s} == 0
        ||| % c,
        'for': '10m',
        labels: { severity: 'warning' },
        annotations: {
          summary: 'Windows clock has no NTP time source',
          description: 'Windows Time on {{ $labels.instance }} has had no active NTP time source for 10 minutes.',
        },
        state:: true,
      },
      {
        alert: 'WindowsClockSkewDetected',
        expr: |||
          abs(windows_time_computed_time_offset_seconds{%(windowsExporterSelector)s}) > %(clockOffsetThresholdSeconds)g
        ||| % c,
        'for': '10m',
        labels: { severity: 'warning' },
        annotations: {
          summary: 'Windows clock offset is high',
          description: 'Windows Time on {{ $labels.instance }} reports a clock offset above %(clockOffsetThresholdSeconds)g seconds for 10 minutes.' % c,
        },
      },
      {
        alert: 'WindowsClockSourceLocal',
        // The source in use. Covers domain members (NT5DS) too, which the NTP
        // source count misses. windows_time_clock_sync_source is the configured
        // mode and does not change when Windows falls back to the local clock.
        expr: |||
          windows_time_sync_source_info{%(windowsExporterSelector)s, source=~"%(clockLocalSourceRegex)s"} == 1
        ||| % c,
        'for': '10m',
        labels: { severity: 'warning' },
        annotations: {
          summary: 'Windows clock has no external time source',
          description: 'Windows Time on {{ $labels.instance }} has used {{ $labels.source }} as its clock source for 10 minutes.',
        },
        state:: true,
      },
      {
        alert: 'WindowsClockSourceLocal',
        // Configured not to synchronize. The rule above already reports the
        // host if it also runs on the local clock.
        expr: |||
          windows_time_clock_sync_source{%(windowsExporterSelector)s, type="NoSync"} == 1
          unless ignoring (type, source) windows_time_sync_source_info{%(windowsExporterSelector)s, source=~"%(clockLocalSourceRegex)s"} == 1
        ||| % c,
        'for': '10m',
        labels: { severity: 'warning' },
        annotations: {
          summary: 'Windows clock has no external time source',
          description: 'Windows Time on {{ $labels.instance }} has been configured not to synchronize ({{ $labels.type }}) for 10 minutes.',
        },
        state:: true,
      },
      {
        alert: 'WindowsClockSyncFailing',
        // Keys on the success series, so a change between failure results
        // does not restart the for timer.
        expr: |||
          max without (result) (windows_time_sync_last_result{%(windowsExporterSelector)s, result="success"}) == 0
        ||| % c,
        'for': '1h',
        labels: { severity: 'warning' },
        annotations: {
          summary: 'Windows clock synchronization fails',
          description: 'Windows Time on {{ $labels.instance }} has reported a failed last synchronization attempt for 1 hour.',
        },
        state:: true,
      },
    ]),
  },
}
