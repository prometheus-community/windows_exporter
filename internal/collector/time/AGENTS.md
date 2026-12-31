# `time` collector

The collector reads the single-instance PDH object `Windows Time Service` with
`pdh.CounterTypeRaw`. The object needs the W32Time service. These notes were
recorded on Windows Server 2025 (build 26100), a domain controller and
Hyper-V guest.

- `Computed Time Offset` (`PERF_COUNTER_LARGE_RAWCOUNT`) and
  `NTP Roundtrip Delay` (`PERF_COUNTER_RAWCOUNT`) are gauges in microseconds,
  per the help text. The offset is absolute, so it is never negative.
- `Clock Frequency Adjustment` is a gauge in nominal clock units;
  `Clock Frequency Adjustment (PPB)` is the same adjustment in parts per
  billion. In the sample they were 0 and 600.
- The struct tag spells the counter `Clock Frequency Adjustment (ppb)`, but
  Windows names it `(PPB)`. The name lookup is case-insensitive, and the
  counter was read on this host.
- `NTP Server Incoming Requests` and `NTP Server Outgoing Responses` are
  `PERF_COUNTER_BULK_COUNT`; the raw value is a cumulative count.
- `NTP Client Time Source Count`, `NTP Roundtrip Delay` and both NTP server
  counters were 0 on this host.

## `sync_status` (w32time.dll)

`sync_status` calls `W32TimeQueryStatus(NULL, &info)` from w32time.dll, the
local client of MS-W32T (`internal/headers/w32time`). It is what `w32tm /query
/status` shows and needs no administrative rights (checked with a basic-user
restricted token). Verified against `w32tm /query /status /verbose` on Windows
Server 2025 (Hyper-V guest, stratum 1 from the VM IC provider):

- `ulSize` is 120 on 64-bit Windows; `parseStatus` rejects a smaller size.
- `qwLastSyncTicks` is a FILETIME (w32tm "Last Successful Sync Time"), not
  ticks. `tpTimeLastGoodSync` is a duration in 100 ns since that sync, not a
  FILETIME; the collector publishes the timestamp only.
- `refidSource` is in network byte order: w32tm prints it byte-swapped.
- Windows localizes the source name of the local clock, so `sync_local_clock`
  uses the numbers: stratum 1 with reference ID `LOCL` (0x4C4F434C in w32tm),
  or stratum 0 with reference ID 0 when there is no source. `w32tm /query
  /status` outputs on Microsoft Q&A show both `Local CMOS Clock` and
  `Free-running System Clock` with `LOCL`, and the latter also with stratum 0.
  A VM with NTP configured that had never synchronized showed `Local CMOS Clock`
  with stratum 0, reference ID 0 and leap indicator 3.
  Above stratum 1 the reference ID is derived from the server address, and
  `LOCL` is also 76.79.67.76.
- The source string lives in the same buffer; free only the outer buffer with
  `W32TimeBufferFree`.
- With W32Time stopped the call fails with `RPC_S_SERVER_UNAVAILABLE` (1722).
  The `ntp` PDH object fails at the same time, so the collector reports
  failure for both, as before.
- The direction of the phase offset sign is not documented and was not
  checked; the help text does not claim one.

## `ntp_peers` (w32time.dll)

`ntp_peers` calls `W32TimeQueryNTPProviderStatus(NULL, 0, L"NtpClient", &data)`
from w32time.dll ([MS-W32T] 3.2.5.3, `W32TIME_NTP_PROVIDER_DATA` and
`W32TIME_NTP_PEER_INFO`, 2.2.4 and 2.2.5). The export is not in the Win32
documentation; the signature was checked against `w32tm /query /peers /verbose`
on Windows 11 (build 26200) with three peers, one of them unresolvable, and on
Windows Server 2025 (build 26100) over WinRM with three peers in sync. It needs
no administrative rights.

- `W32TIME_NTP_PROVIDER_DATA` is 24 bytes and `W32TIME_NTP_PEER_INFO` 56 bytes
  on 64-bit Windows. The provider data, the peer array and the peer names are
  one buffer; free only the outer buffer with `W32TimeBufferFree`.
- `u64LastSuccessfulSync` is a FILETIME, 0 before the first synchronization.
  `u64TimeRemaining` is the time until the next poll in 100 ns.
- The poll intervals are log2 seconds; 0 means unspecified.
- An unresolvable peer stays in the list with `ulLastSyncError` 0x80072AF9
  (`WSAHOST_NOT_FOUND`), `ulResolveAttempts` counting up and everything else 0.
- `wszUniqueName` is the `NtpServer` entry as configured, flags included
  (`ntp1.example.net,0x2`), so the `peer` label shows which peer is a
  fallback (`0x2`) or uses `SpecialPollInterval` (`0x1`). The source string of
  `W32TimeQueryStatus` has a trailing space after the same entry; the
  `sync_source_info` label keeps it, so it does not match the `peer` label.
- A nonzero `ulError` in `W32TIME_NTP_PROVIDER_DATA` means that the
  NtpClient provider fails ([MS-W32T] 2.2.4); `parseNTPPeers` returns it as an
  error instead of an empty peer list.
- With the NtpClient provider disabled (`TimeProviders\NtpClient\Enabled` 0,
  common on Hyper-V guests that only use `VMICTimeProvider`),
  `W32TimeQueryNTPProviderStatus` returns 0x80070490 (`ERROR_NOT_FOUND`) and
  `w32tm /query /peers` prints "Element not found". `QueryNTPPeers` treats it
  as no peers so that the default `ntp_peers` does not fail every scrape.
- On a forest root PDC with type `NT5DS` or `AllSync`, the list holds a peer
  with an empty `wszUniqueName`: the domain hierarchy slot, mode, stratum and
  reachability 0, state Pending in w32tm, `ulLastSyncError` 0x8007251E after
  boot and 0x800706E1 later (Time-Service event 12). The collector skips it,
  otherwise it would look like a broken peer. Reported by a reviewer on
  Windows Server 2025 (26100); type `NTP` has no such slot.
- The `State: Active/Pending` line of w32tm is not a field of the structure, so
  the collector does not publish it.

`Load`, `LoadNTPPeers` and `LoadConfiguration` check the exports of each query
separately, so that a missing export only disables its own sub-collector.

## `config` (w32time.dll)

`config` calls `W32TimeQueryConfiguration(NULL, &info)` from w32time.dll
([MS-W32T] 3.2.5.6, `W32TIME_CONFIGURATION_INFO`, 2.2.13). It returns what
`w32tm /query /configuration` shows: the values that W32Time uses, Group
Policy included, each with its source (`ul*Flag`: 1 default, 2 local, 3
policy). Checked against w32tm on Windows Server 2025 (build 26100) over
WinRM with a read-only diagnostic that printed the buffer.

- w32time.dll checks callers against a fixed security descriptor,
  `D:(A;;GA;;;LS)(A;;GA;;;SY)(A;;GA;;;BA)`: `LocalSystem`, `LocalService` and
  elevated Administrators pass; `NetworkService`, virtual service accounts and
  limited tokens get `ERROR_ACCESS_DENIED` (5). No privilege changes that
  (checked by a reviewer on Windows 11 and Windows Server 2025), so `config`
  is not enabled by default.
- On 64-bit Windows `W32TIME_CONFIGURATION_INFO` is 224 bytes,
  `W32TIME_CONFIGURATION_PROVIDER` 56 and
  `W32TIME_NTPCLIENT_PROVIDER_CONFIG_DATA` 112. `pProviderConfig` is an array
  of `cProviderConfig` pointers (NtpClient, NtpServer and other providers such
  as `VMICTimeProvider`). Only NtpClient had a `W32TIME_PROVIDER_CONFIG`; its
  `pProviderConfigData` points to the union, which holds the pointer to the
  NtpClient data. That `W32TIME_PROVIDER_CONFIG` reported `ulSize` 396, not 16.
- Everything is one buffer; free only the outer one with `W32TimeBufferFree`.
- `ulLargePhaseOffset` is in 100 ns, `ulMinPollInterval`/`ulMaxPollInterval`
  are log2 seconds, the phase corrections, `ulMaxAllowedPhaseOffset`,
  `ulSpikeWatchPeriod` and `ulSpecialPollInterval` are seconds.
- `ClockHoldoverPeriod` is not part of the structure.

## Protocol specifications

Behind the calls:

- [`MS-W32T`](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-w32t) W32Time: the configuration and status calls in `internal/headers/w32time`.

## Counter reference

Recorded on Windows Server 2025 (build 26100). `Raw` and `Base` are the first and second
values that `pdh.CounterTypeRaw` returns for the sample instance.

### `Windows Time Service`

Single-instance.

Counters the collector reads:

| Counter | Type | Raw | Base |
|---|---|---|---|
| `Clock Frequency Adjustment` | `PERF_COUNTER_RAWCOUNT` | 0 |  |
| `Clock Frequency Adjustment (PPB)` | `PERF_COUNTER_RAWCOUNT` | 600 |  |
| `Computed Time Offset` | `PERF_COUNTER_LARGE_RAWCOUNT` | 83 |  |
| `NTP Client Time Source Count` | `PERF_COUNTER_RAWCOUNT` | 0 |  |
| `NTP Roundtrip Delay` | `PERF_COUNTER_RAWCOUNT` | 0 |  |
| `NTP Server Incoming Requests` | `PERF_COUNTER_BULK_COUNT` | 0 |  |
| `NTP Server Outgoing Responses` | `PERF_COUNTER_BULK_COUNT` | 0 |  |

## `clock_source` (registry)

The "Configure Windows NTP Client" policy stores `Type` below
`HKLM\SOFTWARE\Policies\Microsoft\W32Time\Parameters`, and the service prefers
it to its own `Parameters` key. The collector reads the policy key first and
falls back when the key or the value is missing.
