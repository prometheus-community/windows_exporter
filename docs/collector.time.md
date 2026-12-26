# time collector

The time collector exposes the Windows Time Service and other time related metrics.
If the Windows Time Service is stopped after collection has started, collector metric values will reset to 0.

Please note the Time Service perflib counters are only available on [Windows Server 2016 or newer](https://docs.microsoft.com/en-us/windows-server/networking/windows-time-service/windows-server-2016-improvements).

|                     |        |
|---------------------|--------|
| Metric name prefix  | `time` |
| Data source         | PDH    |
| Enabled by default? | No     |

## Flags

### `--collector.time.enabled`
Comma-separated list of collectors to use. Supported values are `system_time`, `clock_source`, `ntp`, `sync_status`, `ntp_peers` and `config`. Defaults to all but `config`, if not specified.
For example: `--collector.time.enabled=ntp,system_time`.
Matching is case-sensitive.



## Metrics

| Name                                               | Description                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | Type    | Labels     |
|----------------------------------------------------|-----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|---------|------------|
| `windows_time_clock_frequency_adjustment`          | Adjustment made to the local system clock frequency by W32Time in nominal clock units. This counter helps visualize the finer adjustments being made by W32Time to synchronize the local clock.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       | gauge   | None       |
| `windows_time_clock_frequency_adjustment_ratio`    | Adjustment made to the local system clock frequency by W32Time, as a ratio. Windows reports it in parts per billion (PPB); 1 PPB (a ratio of 1e-9) implies the system clock was adjusted at a rate of 1 nanosecond per second (1 ns/s). The smallest possible adjustment can vary and is expected to be in the order of 100's of PPB.                                                                                                                                                                                                                                                                                                                                                                                                                  | gauge   | None       |
| `windows_time_computed_time_offset_seconds`        | The absolute time offset between the system clock and the chosen time source, as computed by the W32Time service, in seconds. When a new valid sample is available, the computed time is updated with the time offset indicated by the sample. This time is the actual time offset of the local clock. W32Time initiates clock correction by using this offset and updates the computed time in between samples with the remaining time offset that needs to be applied to the local clock. Clock accuracy can be tracked by using this performance counter with a low polling interval (for example, 256 seconds or less) and looking for the counter value to be smaller than the desired clock accuracy limit.     | gauge   | None       |
| `windows_time_ntp_client_time_sources`             | Active number of NTP Time sources being used by the client. This is a count of active, distinct IP addresses of time servers that are responding to this client's requests.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | gauge   | None       |
| `windows_time_ntp_round_trip_delay_seconds`        | Total roundtrip delay experienced by the NTP client in receiving a response from the server for the most recent request, in seconds. This is the time elapsed on the NTP client between transmitting a request to the NTP server and receiving a valid response from the server.                                                                                                                                                                                                                                                                                                                                                                                                                                      | gauge   | None       |
| `windows_time_ntp_server_outgoing_responses_total` | Total number of requests responded to by the NTP server.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | counter | None       |
| `windows_time_ntp_server_incoming_requests_total`  | Total number of requests received by the NTP server.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | counter | None       |
| `windows_time_current_timestamp_seconds`           | Current time as reported by the operating system, in [Unix time](https://en.wikipedia.org/wiki/Unix_time). See [time.UnixMicro()](https://golang.org/pkg/time/#UnixMicro) for details                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | gauge   | None       |
| `windows_time_timezone`                            | Current timezone as reported by the operating system.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 | gauge   | `timezone` |
| `windows_time_clock_sync_source`                   | This value reflects the sync source of the system clock.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | gauge   | `type`     |
| `windows_time_sync_phase_offset_seconds` | Signed time difference between the local clock and the time source of W32Time, in seconds. Unlike `windows_time_computed_time_offset_seconds`, it keeps the sign. Collector `sync_status`. | gauge | None |
| `windows_time_sync_stratum` | Stratum of the local clock of W32Time. 0 means unspecified, 16 unsynchronized. Collector `sync_status`. | gauge | None |
| `windows_time_sync_leap_indicator` | NTP leap indicator of W32Time: 0 no warning, 1 last minute has 61 seconds, 2 last minute has 59 seconds, 3 not synchronized. Collector `sync_status`. | gauge | None |
| `windows_time_sync_poll_interval_seconds` | Current poll interval of W32Time, in seconds. Collector `sync_status`. | gauge | None |
| `windows_time_sync_root_delay_seconds` | Total round-trip delay of W32Time to the primary time source, in seconds. Collector `sync_status`. | gauge | None |
| `windows_time_sync_root_dispersion_seconds` | Root dispersion of W32Time: the maximum error relative to the primary time source, in seconds. Collector `sync_status`. | gauge | None |
| `windows_time_sync_state` | State of the W32Time clock discipline (`unset`, `hold`, `sync`, `spike`), 1 if the current state, 0 otherwise. Collector `sync_status`. | gauge | `state` |
| `windows_time_sync_last_result` | Result of the last synchronization attempt of W32Time (`success`, `no_data`, `stale_data`, `change_too_big`, `shutdown`), 1 if the current result, 0 otherwise. Collector `sync_status`. | gauge | `result` |
| `windows_time_sync_last_success_timestamp_seconds` | Time of the last successful synchronization of W32Time, in Unix time. Omitted until the first synchronization. Collector `sync_status`. | gauge | None |
| `windows_time_sync_source_info` | Time source that W32Time synchronizes with, as `w32tm /query /status` shows it. Windows localizes the name of the local clock; use `windows_time_sync_local_clock` to detect it. The value is always 1. Collector `sync_status`. | gauge | `source` |
| `windows_time_sync_local_clock` | 1 if W32Time runs on the local clock of the host (`Local CMOS Clock` or `Free-running System Clock` in `w32tm /query /source`), 0 if it synchronizes with a time source. Does not depend on the display language. Collector `sync_status`. | gauge | None |
| `windows_time_ntp_peer_stratum` | Stratum of the NTP peer of W32Time. 0 means unspecified. Collector `ntp_peers`. | gauge | `peer` |
| `windows_time_ntp_peer_reachability` | NTP reachability register of the peer: one bit per poll, 255 when the last 8 polls got an answer, 0 when none did. Collector `ntp_peers`. | gauge | `peer` |
| `windows_time_ntp_peer_valid_samples` | Number of valid time samples from the NTP peer that W32Time holds. Collector `ntp_peers`. | gauge | `peer` |
| `windows_time_ntp_peer_last_sync_error` | Windows error code of the last synchronization with the NTP peer, 0 on success. For example 2147953401 (0x80072AF9) when the name of the peer does not resolve. Collector `ntp_peers`. | gauge | `peer` |
| `windows_time_ntp_peer_resolve_failures` | Number of consecutive failed attempts to resolve the NTP peer, 0 when the last attempt succeeded. Windows wraps it around to 0. Collector `ntp_peers`. | gauge | `peer` |
| `windows_time_ntp_peer_poll_interval_seconds` | Interval at which W32Time polls the NTP peer, in seconds. Omitted while unspecified. Collector `ntp_peers`. | gauge | `peer` |
| `windows_time_ntp_peer_last_success_timestamp_seconds` | Time of the last successful synchronization with the NTP peer, in Unix time. Omitted until the first synchronization. Collector `ntp_peers`. | gauge | `peer` |
| `windows_time_config_large_phase_offset_seconds` | Time offset above which W32Time treats a sample as a spike (`LargePhaseOffset`), in seconds. Collector `config`. | gauge | None |
| `windows_time_config_max_allowed_phase_offset_seconds` | Largest time offset that W32Time corrects by slewing the clock instead of setting it (`MaxAllowedPhaseOffset`), in seconds. Collector `config`. | gauge | None |
| `windows_time_config_max_pos_phase_correction_seconds` | Largest forward time correction that W32Time makes (`MaxPosPhaseCorrection`), in seconds. 4294967295 (0xFFFFFFFF) means unlimited. Collector `config`. | gauge | None |
| `windows_time_config_max_neg_phase_correction_seconds` | Largest backward time correction that W32Time makes (`MaxNegPhaseCorrection`), in seconds. 4294967295 (0xFFFFFFFF) means unlimited. Collector `config`. | gauge | None |
| `windows_time_config_spike_watch_period_seconds` | Time during which W32Time watches a spike before it accepts the offset (`SpikeWatchPeriod`), in seconds. Collector `config`. | gauge | None |
| `windows_time_config_min_poll_interval_seconds` | Shortest poll interval of W32Time (`MinPollInterval`), in seconds. Collector `config`. | gauge | None |
| `windows_time_config_max_poll_interval_seconds` | Longest poll interval of W32Time (`MaxPollInterval`), in seconds. Collector `config`. | gauge | None |
| `windows_time_config_special_poll_interval_seconds` | Poll interval of NTP peers with the SpecialInterval flag `0x1` (`SpecialPollInterval` of the NtpClient provider), in seconds. Collector `config`. | gauge | None |
| `windows_time_config_announce_flags` | `AnnounceFlags` bitmask of W32Time, which controls whether it advertises itself as a time server. Collector `config`. | gauge | None |

### Example metric
```
# HELP windows_time_clock_sync_source This value reflects the sync source of the system clock.
# TYPE windows_time_clock_sync_source gauge
windows_time_clock_sync_source{type="AllSync"} 0
windows_time_clock_sync_source{type="Local CMOS Clock"} 0
windows_time_clock_sync_source{type="NT5DS"} 0
windows_time_clock_sync_source{type="NTP"} 1
windows_time_clock_sync_source{type="NoSync"} 0
# HELP windows_time_current_timestamp_seconds OperatingSystem.LocalDateTime
# TYPE windows_time_current_timestamp_seconds gauge
windows_time_current_timestamp_seconds 1.74862554e+09
```

The `sync_status` metrics come from the same status as `w32tm /query /status`.
They need the Windows Time service, but no administrative rights.

The `ntp_peers` metrics come from the same data as `w32tm /query /peers /verbose`,
one series per peer of the NtpClient time provider, including fallback peers
that W32Time does not synchronize with at the moment. A forest root PDC whose
W32Time type includes the domain hierarchy (`NT5DS`, `AllSync`) reports a peer
without a name for that hierarchy, which has no source above it; the collector
skips it. When the NtpClient provider is disabled
(`TimeProviders\NtpClient\Enabled` 0, for example on Hyper-V guests that only
use `VMICTimeProvider`), there are no peers and no `ntp_peer` series. The `peer` label is the peer as W32Time reports it: for a manually configured peer, the `NtpServer`
entry with its flags, for example `ntp1.example.net,0x2` for a fallback peer
(`0x1` SpecialInterval, `0x2` UseAsFallbackOnly, `0x4` SymmetricActive,
`0x8` Client). They need the Windows Time service, but
no administrative rights.

The `config` metrics come from the same data as `w32tm /query /configuration`:
the values that W32Time uses, after Group Policy (`HKLM\SOFTWARE\Policies\Microsoft\W32Time`)
and its defaults were applied, and not the raw registry values. They are
converted to seconds: the registry keeps `LargePhaseOffset` in 100 ns units and
`MinPollInterval` and `MaxPollInterval` as powers of two. A change in the
registry shows up once W32Time reloads its configuration, for example after
`w32tm /config /update`. The `config` collector is not enabled by default because
only `LocalSystem` (the default account of the service), `LocalService` and
elevated members of `Administrators` may read the configuration.
`NetworkService`, the `NT SERVICE\windows_exporter` virtual account and
non-elevated users get "Access is denied", and the collector fails.

## Useful queries
Seconds since the last successful synchronization:
```
time() - windows_time_sync_last_success_timestamp_seconds
```

Spike threshold below 1 second, for example after a unit mistake in `LargePhaseOffset`:
```
windows_time_config_large_phase_offset_seconds < 1
```

Special poll interval outside the poll interval bounds of W32Time:
```
windows_time_config_special_poll_interval_seconds > windows_time_config_max_poll_interval_seconds
or
windows_time_config_special_poll_interval_seconds < windows_time_config_min_poll_interval_seconds
```

Time offset above half the spike threshold:
```
abs(windows_time_sync_phase_offset_seconds) > 0.5 * windows_time_config_large_phase_offset_seconds
```

NTP peers that did not answer any of the last 8 polls:
```
windows_time_ntp_peer_reachability == 0
```

## Alerting examples
**prometheus.rules**
```yaml
# Alert on hosts with an NTP client delay of more than 1 second, for a 5 minute period or longer.
- alert: NTPClientDelay
  expr: windows_time_ntp_round_trip_delay_seconds > 1
  for: 5m
  labels:
    severity: warning
  annotations:
    summary: "NTP client delay: (instance {{ $labels.instance }})"
    description: "RTT for NTP client is greater than 1 second!\nVALUE = {{ $value }}sec\n  LABELS: {{ $labels }}"

# Alert on hosts whose clock was not synchronized for more than 6 hours.
- alert: TimeNotSynchronized
  expr: time() - windows_time_sync_last_success_timestamp_seconds > 6 * 3600
  for: 15m
  labels:
    severity: warning
  annotations:
    summary: "Clock not synchronized: (instance {{ $labels.instance }})"
    description: "W32Time last synchronized {{ $value | humanizeDuration }} ago.\n  LABELS: {{ $labels }}"

# Alert on NTP peers, fallback peers included, that did not answer for 1 hour.
- alert: NTPPeerUnreachable
  expr: windows_time_ntp_peer_reachability == 0
  for: 1h
  labels:
    severity: warning
  annotations:
    summary: "NTP peer unreachable: (instance {{ $labels.instance }}, peer {{ $labels.peer }})"
    description: "W32Time got no answer from {{ $labels.peer }} in its last 8 polls.\n  LABELS: {{ $labels }}"
```
