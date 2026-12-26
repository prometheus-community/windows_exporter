---
title: WindowsClockSourceLocal
---

## Meaning

For ten minutes, Windows Time has either used the local clock as its source or
been configured not to synchronize. `windows_time_sync_local_clock` (the
`sync_status` subcollector of the `time` collector) is 1 while Windows Time runs
on the local clock. `windows_time_sync_source_info` names the source in use,
for the local clock `Local CMOS Clock` or `Free-running System Clock`, in the
display language of the host.
`windows_time_clock_sync_source` (the `clock_source` subcollector) shows the
configured mode: `NoSync` means no synchronization. A host raises one alert,
whichever of the two applies.
The alert covers domain members too, whose configured mode stays `NT5DS` when
they fall back to the local clock; the NTP source count of
`WindowsClockNotSynchronising` does not see those hosts. A host that is meant to be the free-running reference of
an isolated network reports the local clock by design; exclude it with
`alerts+: { WindowsClockSourceLocal: false }` on that configuration.

## Impact

The clock drifts without an external source. Clock errors break Kerberos
authentication beyond the five minute tolerance, TLS validation, scheduled
work, log correlation and distributed systems that depend on time order.

## Diagnosis

1. Inspect `windows_time_sync_local_clock`,
   `windows_time_sync_source_info` (the source in use) and
   `windows_time_clock_sync_source` (the configured mode) for the host, and
   `windows_time_computed_time_offset_seconds` to see how far the clock has
   already drifted.
2. On the host, check the configured and the effective source:

   ```powershell
   w32tm /query /source
   w32tm /query /status
   w32tm /query /configuration
   Get-Service W32Time
   ```

3. `Local CMOS Clock` after a reboot often means the Windows Time service
   started before the network was up or the configured peers were unreachable.
   `NoSync` means the time provider is configured not to synchronize.
4. For domain members, check that a domain controller is reachable and that
   the PDC emulator synchronizes from an external source. For virtual machines,
   check whether hypervisor time integration overrides the configured source.
   A Hyper-V guest outside a domain that is kept in time by the integration
   service reports `NoSync` while `w32tm /query /source` shows the
   `VM IC Time Synchronization Provider`; that is by design, so turn the alert
   off for such guests with `alerts+: { WindowsClockSourceLocal: false }` or
   configure an NTP source in the guest.

## Mitigation

Configure the intended source and restart synchronization with
`w32tm /config /syncfromflags:domhier /update` on domain members or
`w32tm /config /manualpeerlist:"<servers>" /syncfromflags:manual /update` on
stand-alone hosts, then `w32tm /resync /rediscover`. Fix network access to the
peers over UDP port 123. Confirm that `w32tm /query /source` names a time server or domain controller and the
offset returns to normal; follow [WindowsClockSkewDetected](../windowsclockskewdetected/)
if it does not.
