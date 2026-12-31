# Agent instructions

Humans and agents follow the same rules. Read [CONTRIBUTING.md](CONTRIBUTING.md)
before making any change and follow it, in particular:

* [Development and checks](CONTRIBUTING.md#development-and-checks)
* [Collector implementation rules](CONTRIBUTING.md#collector-implementation-rules)
* [Dashboards, rules and runbooks](CONTRIBUTING.md#dashboards-rules-and-runbooks)
* [Installer and releases](CONTRIBUTING.md#installer-and-releases)
* [Pull Request Checklist](CONTRIBUTING.md#pull-request-checklist)
* [AI Guidance](CONTRIBUTING.md#ai-guidance)

Also read any `AGENTS.md` in the area you edit; see
[Component notes](CONTRIBUTING.md#component-notes).

## Agent-specific notes

* Do not add yourself as a co-author or add any `Assisted-by`, `Co-developed-by` or
  similar trailer to commits (see [AI Guidance](CONTRIBUTING.md#ai-guidance)).
* Leave the commit message and replies to review comments to the human author,
  and remind them to disclose AI use in the PR description.
* When working for a maintainer, apply the
  [pull request labels](CONTRIBUTING.md#pull-request-labels); do not tell
  external contributors to apply labels.
* Keep the guidance accurate when an authorized change reveals a useful
  convention or pitfall. Put rules that apply to every contributor in
  `CONTRIBUTING.md`, component details in the scoped `AGENTS.md` of that
  directory (create one when needed), and repository background in this file.
  Keep `CLAUDE.md` and other tool-specific files as pointers.

## How the collector rules were written

The [collector implementation rules](CONTRIBUTING.md#collector-implementation-rules)
draw on the latest 150 PRs reviewed for this guide (#2451 through
#2602, including open and closed proposals). Representative merged changes are
[scrape lifecycle #2541](https://github.com/prometheus-community/windows_exporter/pull/2541),
[filtered ownership #2587](https://github.com/prometheus-community/windows_exporter/pull/2587),
[PDH types and validity #2543](https://github.com/prometheus-community/windows_exporter/pull/2543),
[MI return values #2537](https://github.com/prometheus-community/windows_exporter/pull/2537),
[native COM #2551](https://github.com/prometheus-community/windows_exporter/pull/2551)
and [joined collection errors #2574](https://github.com/prometheus-community/windows_exporter/pull/2574).
Check the current source and PR status before treating an open proposal as
implemented behavior.

The rest of this file is background on the repository that the rules in
`CONTRIBUTING.md` build on.

## Project and source map

`windows_exporter` is a Go Prometheus exporter for Windows. Most collectors and
native bindings require Windows; a successful cross-build does not validate
their runtime behavior.

- [`cmd/windows_exporter`](cmd/windows_exporter): executable, flags, process
  settings, Windows service startup and shutdown.
- [`pkg/collector`](pkg/collector): collector registration, configuration,
  initialization, filtered views, scrape scheduling and resource ownership.
- [`internal/collector`](internal/collector): built-in collectors. Each implements
  `GetName`, `Build`, `Collect` and `Close` from
  [`pkg/collector/types.go`](pkg/collector/types.go).
- [`internal/pdh`](internal/pdh):
  performance counter queries. [`internal/mi`](internal/mi)
  provides Management Infrastructure queries; [`internal/ole`](internal/ole) and
  [`internal/headers`](internal/headers) contain native Windows bindings.
- [`internal/config`](internal/config), [`internal/httphandler`](internal/httphandler)
  and [`internal/log`](internal/log): YAML/CLI configuration, HTTP scraping and
  logging.
- [`docs/collector.<name>.md`](docs): collector flags, metric names, types, labels
  and examples. [`docs/collector-template.md`](docs/collector-template.md) is the
  documentation template.
- [`contrib/mixin`](contrib/mixin): Jsonnet recording rules, alerts and dashboard
  sources. [`contrib/dashboard`](contrib/dashboard) contains the generated Grafana
  dashboards, [`contrib/monitoring`](contrib/monitoring) the rendered Prometheus
  rules and alerts; [`docs/runbooks`](docs/runbooks) documents the alerts.
- [`installer`](installer), [`docs/kubernetes`](docs/kubernetes) and [`tools`](tools): MSI
  packaging, deployment examples, CI fixtures and end-to-end helpers; see
  [Installer and releases](CONTRIBUTING.md#installer-and-releases).

## Windows protocol specifications

Many local APIs that collectors call are served by the same Windows component
that implements a documented remote protocol, so the protocol specification
applies to the local call too: its error codes, size limits, and enumeration
and resume rules. The Win32 API documentation defines how returned memory is
freed; some specifications, e.g. `MS-DHCPM`, add which nested buffers the
server allocates. Each specification is a
PDF at
`https://winprotocoldocs-bhdugrdyduf5h2e4.b02.azurefd.net/<NAME>/%5b<NAME>%5d.pdf`,
for example
[`MS-UAMG`](https://winprotocoldocs-bhdugrdyduf5h2e4.b02.azurefd.net/MS-UAMG/%5bMS-UAMG%5d.pdf).
`pdftotext -layout` turns one into searchable text. Microsoft lists all of them under
[technical documents](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-winprotlp/e36c976a-6263-42a8-b119-7a3cc41ddd2a),
[reference documents](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-winprotlp/1593dc07-6116-4e9e-8aeb-85c7438fab0a) and
[overview documents](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-winprotlp/4a1806f9-2979-491d-af3c-f82ed0a4c1ba),
and recent changes under
[What's New](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-winprotlp/e168a474-7de2-421c-b460-91adf87692a3).

### Specifications behind the APIs we call

| Specification | Used by |
|---|---|
| `MS-TSCH` Task Scheduler | `scheduled_task` |
| `MS-SCMR` Service Control Manager | `service` |
| `MS-UAMG` Windows Update Agent | `update` |
| `MS-DHCPM` DHCP Server Management | `dhcp` (`internal/headers/dhcpsapi`) |
| `MS-CMRP` Failover Cluster Management | `mscluster` (`internal/headers/clusapi`) |
| `MS-W32T` W32Time | `time` (W32Time configuration and status behind its counters) |
| `MS-TSTS` Terminal Services | `terminal_services` |
| `MS-RPRN` Print System | `printer` |
| `MS-LSAT` LSA name translation | `process` owner lookup |
| `MS-DNSP` DNS Server Management | `dns` (`MicrosoftDNS_Statistic`) |
| `MS-WMI` WMI | `internal/mi` (WBEM HRESULTs in MI error details) |
| `MS-DRSR` Directory Replication | `ad` (`DsReplicaGetInfoW` in `internal/headers/ntdsapi`, `DRA` counters) |
| `MS-PCQ` Performance Counter Query | `internal/pdh` (counter sets and counter types) |
| `MS-FSRM` File Server Resource Manager | `fsrmquota` (covers the COM interfaces, not the `MSFT_FSRMQuota` class) |
| `MS-FSCC` File System Control Codes | `file` (reparse tags), `logical_disk` (volume information) |
| `MS-VHDX` Virtual Hard Disk v2 | `hyperv` (`internal/headers/virtdisk`) |
| `MS-RRP` Remote Registry | `registry` and the collectors that read registry values |
| `MS-OAUT` OLE Automation, `MS-DCOM` DCOM | `internal/ole` (`scheduled_task`, `update`) |
| `MS-ERREF`, `MS-DTYP` | Win32, HRESULT and NTSTATUS codes; common data types |
| `MS-LCID` Language Code Identifiers | `update` (search locale), `internal/pdh` (localized counter names) |

### Specifications behind the counters we export

The exporter does not use these protocols itself. They explain what a counter
measures, which helps with help texts, documentation, dashboards and alerts.
They are matched by counter name, so check the meaning on a live system.

| Specification | Counters of |
|---|---|
| `MS-ADTS` Active Directory | `ad` (LDAP operations, tombstones, RID pool) |
| `MS-SAMR`, `MS-SAMS` Security Account Manager | `ad` (SAM operations, password updates sent to the PDC) |
| `MS-NSPI` Name Service Provider Interface | `ad` (address book) |
| `MS-NLMP` NTLM, `MS-SPNG` SPNEGO, `MS-DPSP` Digest | `ad` (bind types) |
| `MS-WCCE`, `MS-ICPR` Certificate Enrollment | `adcs` |
| `MS-OAPX`, `MS-OAPXBC` OAuth 2.0 | `adfs` (OAuth requests, logon certificates) |
| `MS-MWBF` Federated Sign-On, `MS-PKAP` Public Key Authentication | `adfs` (passive requests, device authentication) |
| `MS-FRS2` DFS Replication, `MS-RDC` Remote Differential Compression | `dfsr` |
| `MS-DHCPF` DHCP Failover | `dhcp` (binding updates, failover states) |
| `MS-HRL` Hyper-V Replica Log | `hyperv` (replication health) |
| `MS-WDV` WebDAV | `iis` (`PROPFIND`, `LOCK` and similar requests) |
| `MS-MQMQ`, `MS-MQDMPR` Message Queuing | `msmq` |
| `MS-TDS` Tabular Data Stream | `mssql` (batch requests, logins) |
| `MS-NRTP` .NET Remoting | `netframework` (remoting) |
| `MS-RDPBCGR`, `MS-RDPEMT`, `MS-RDPEUDP`, `MS-RDPEUDP2` RDP transport | `remote_fx` (network) |
| `MS-RDPEGFX`, `MS-RDPRFX` RDP graphics | `remote_fx` (graphics) |
| `MS-SMB2` SMB 2 and 3, `MS-SMBD` SMB Direct | `smb`, `smbclient`, `hyperv` (virtual SMB) |

The protocols behind the `exchange` counters are in the separate
[Exchange Server documents](https://learn.microsoft.com/en-us/openspecs/exchange_server_protocols/ms-oxprotlp/229f77ea-6518-4fe7-84fe-bd535fc6c32e):
`MS-ASHTTP` and `MS-ASCMD` (ActiveSync), `MS-OXCMAPIHTTP` (MAPI over HTTP),
`MS-OXCRPC` (RPC Client Access), `MS-OXDISCO` and `MS-OXDSCLI` (Autodiscover)
and `MS-OXWAVLS` (Availability Service). The PDF address above does not apply
to them.

The specifications describe the server's documented behavior. Windows may
differ, which the "product behavior" notes at the end of each document list,
so confirm a finding on a live system before changing a collector.

## Live exporter validation

The development environment may already have an exporter running at
`http://localhost:9182`. Check availability and `windows_exporter_build_info`
before using it as a baseline; it may have a different revision, configuration
or enabled collector set from your checkout.

```powershell
(Invoke-WebRequest -Uri 'http://localhost:9182/metrics' -TimeoutSec 30).Content
(Invoke-WebRequest -Uri 'http://localhost:9182/metrics?collect[]=cpu' -TimeoutSec 30).Content
```

Inspect `windows_exporter_collector_success`,
`windows_exporter_collector_duration_seconds`,
`windows_exporter_collector_timeout` and `windows_exporter_scrape_queue_timeout`
(the scrape timed out waiting for an earlier scrape, so no collector ran), plus the
affected metric families. HTTP 200 alone does not mean every collector succeeded. PDH rate counters need a second
sample after initialization.

To validate changed code, build a separate executable and run it on an unused
port with the relevant collectors, then scrape it from another shell:

```powershell
go build -o windows_exporter.dev.exe ./cmd/windows_exporter/
.\windows_exporter.dev.exe --web.listen-address=127.0.0.1:9183 --collectors.enabled=cpu
```

Adjust the collector list for the change. Leave the existing exporter instance
running unless the user requests changes to it.

To check a collector's metric types against Windows, list each counter of the
PDH object with its type and raw value. Windows PowerShell 5.1 can do this
through .NET; `RawValue` and `BaseValue` are what `pdh.CounterTypeRaw` returns
as first and second value:

```powershell
$cat = [System.Diagnostics.PerformanceCounterCategory]'DirectoryServices'
$cat.GetCounters('NTDS') | ForEach-Object {
    $s = $_.NextSample()
    '{0} | {1} | raw={2} base={3}' -f $_.CounterName, $_.CounterType, $s.RawValue, $s.BaseValue
}
```

Every PDH-based collector except `exchange`, `smtp` and `vmware` has such a
dump in the `AGENTS.md` of its directory, including roles that are rarely
available on development machines (AD DS, AD CS, AD FS, DFSR, Hyper-V, IIS,
SQL Server, NPS, RemoteFX sessions). Check a type or unit question there
first.

## Memory and leak investigations

Reports of growing memory are usually warm-up or bounded high-water marks, so
measure before changing code:

- `process_virtual_memory_bytes` is the private (committed) bytes on Windows;
  `process_resident_memory_bytes` is the working set, which Windows trims, so
  it drops and recovers without any change in the process. Compare the daily
  minimum of the private bytes over several days. Go holds about
  `go_memstats_sys_bytes - go_memstats_heap_released_bytes` of it; the rest is
  native memory plus the executable's data and BSS sections, which include a
  32 MiB buffer in builds without the release overlay (golang/go#81956).
- Go memory levels off within a few hours. The Go runtime keeps idle OS
  threads (Ms) parked instead of destroying them; threads it adds for blocking
  calls and MI callbacks stay, each with about six handles, so `go_threads`
  and `process_open_fds` rise in steps and then stay flat. A thread only exits
  when its goroutine ends while locked with `runtime.LockOSThread`, for example
  a closed `ole.Worker`. Investigate handles only if they grow while threads
  stay flat. `go_sched_goroutines_not_in_go_goroutines` rises on Windows on its
  own (golang/go#82136); it does not indicate a goroutine leak.
- `--debug.enabled` exposes `/debug/pprof/`. Diff two `heap` profiles taken
  hours apart for live Go memory and `allocs` profiles for allocation churn.
- Handle counts by object type need no admin rights:
  `NtQuerySystemInformation(SystemExtendedHandleInformation)` plus
  `NtQueryObject(ObjectTypesInformation)`, for example from a PowerShell
  `Add-Type` script. `handle.exe` needs admin rights.

For native heap growth, use UMDH from the Debugging Tools for Windows in an
elevated shell. It records an allocation stack for every heap allocation of
processes started after the flag is set:

```powershell
$env:_NT_SYMBOL_PATH = 'srv*C:\symbols*https://msdl.microsoft.com/download/symbols'
gflags /i windows_exporter.exe +ust
Restart-Service windows_exporter
# After warm-up, and again hours later:
umdh -p:<pid> -f:a.txt
umdh -p:<pid> -f:b.txt
umdh a.txt b.txt > diff.txt
# Afterwards:
gflags /i windows_exporter.exe -ust
Restart-Service windows_exporter
```

Snapshots from different processes cannot be compared. Stack recording cost
about 24 MB for its database plus heap overhead on a development machine.
Expected entries that are not leaks: single 1 MB data buffers of the `perfos`
and `perfts` counter providers inside `PdhCollectQueryData`, and PDH counter
path strings whose count grows until every instance has been seen. A leak adds
allocations under the same stack in every snapshot.

UMDH does not see memory a library reserves with `VirtualAlloc` directly. A
full dump shows it. `cdb -pv` attaches without changing the process and pauses
it only while it writes the dump:

```powershell
cdb -pv -p <pid> -c ".dump /ma C:\dumps\exporter.dmp; q"
cdb -z C:\dumps\exporter.dmp -c "!address -summary; !heap -s; q"
```

If the debugger cannot download a PDB, fetch it with cURL from
`https://msdl.microsoft.com/download/symbols/<name>.pdb/<id>/<name>.pdb` into
`<store>\<name>.pdb\<id>\<name>.pdb` and add `<store>` to the symbol path.
`<id>` is the RSDS GUID of the module as 32 uppercase hex digits without
dashes, followed by its age in hex.

## Console mode and hangs

The Windows console pauses all output of the attached processes while a text
selection is active. In a conhost window (cmd.exe, PowerShell, RDP sessions)
QuickEdit mode starts one on a click into the window, mark mode (`Ctrl+M` or
the window menu) on request; Windows Terminal selects without pausing. A
paused console blocks `WriteConsole`, so a `slog` handler writing to stdout or
stderr blocks while holding its mutex, and every scrape that logs queues
behind it: `/metrics` stops answering while the process stays alive. Ctrl+C
copies the selection instead of sending the break signal, so it looks like a
crash without a log line (#2024). `--log.level=debug` logs on every scrape and
hits this within minutes; the default level needs a warning or error first.

`cmd/windows_exporter/console.go` turns QuickEdit off while the exporter logs
to a console and restores the previous mode when `run` returns. Rules for that
code, from the conhost source (`src/host/getset.cpp`):

- The flags live on the console input buffer. Open it as `CONIN$` instead of
  using stdin, which may be redirected while the output still is a console.
- `ENABLE_EXTENDED_FLAGS` must be set in the mode passed to `SetConsoleMode`
  to change `ENABLE_QUICK_EDIT_MODE`, `ENABLE_INSERT_MODE` or
  `ENABLE_AUTO_POSITION`; a mode without any of these four bits leaves them
  alone and only stops `GetConsoleMode` from reporting them.
- conhost sets `CONSOLE_USE_PRIVATE_FLAGS` when it creates the console
  (`src/host/output.cpp`), so `GetConsoleMode` reports those four bits with
  their real state from the start. Restore the mode exactly as read; do not
  guess defaults. The mode is shared with the shell that started the exporter,
  so restore it on every exit path after flag parsing (`--help`, usage errors
  and startup failures included). A hard kill skips the restore.
- Run it only when the log destination is stdout or stderr. A service has no
  console, and a file or the event log is not affected by selections.

When `/metrics` stops answering while the process stays alive, take
`/debug/pprof/goroutine?debug=2` (needs `--debug.enabled`), twice a few seconds
apart. One goroutine in `syscall.WriteConsole` under `log/slog` with the
collectors waiting on a mutex is the paused console above. Without goroutines
in Go code, or when pprof doesn't answer either, ask for a full process dump
and the loaded module list (`tasklist /m`); EDR hooks have caused such hangs
(#2024). A hang of the service cannot be QuickEdit.

## Service startup

The service control manager gives a service 30 seconds by default (45 in some
reports) to connect, and a host busy after a Windows update can spend that on
loading the executable alone (#551). `cmd/windows_exporter/0_service.go`
therefore calls `svc.Run` from the package-level `IsService` declaration, which
runs before every `init` function and `main`; the `0_` prefix keeps it the first
file of the package, and the file must not import packages with slow
initialization. `Execute` reports `StartPending` and `Running` at once and
leaves the actual startup to `run`, so a slow collector `Build` cannot time
out the service start. The MSI adds delayed automatic start, a dependency on
`wmiApSrv` and restart on failure after 60 seconds (`installer/files.wxs`).
A startup failure before the logger exists goes to the event log and to
`%TEMP%` through `logStartupError`.
