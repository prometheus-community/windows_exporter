# Recording samples for collector tests

Collector tests can replay data that was recorded on a real Windows host. With
a recording, maintainers can reproduce a bug, or test a collector for a role
they don't run themselves, such as Exchange, SQL Server or a failover cluster.
This guide is for users who run such a host and want to help.

## What a recording contains

A recording is two files in the collector's `testdata` directory, named after the
Windows version of the host, e.g. `server2025`:

- `server2025.json` holds the raw values that the collector read from Windows
  performance counters, WMI and other Windows APIs, including the instance names.
- `server2025.prom` holds the metrics that the collector built from those values.

Performance counters, most WMI queries, the DHCP server API, the failover
cluster API, the APIs that `container` and `hyperv` read, and the Task Scheduler
and Windows Update interfaces are recorded so far.
Collectors that also read other Windows APIs still read those from the host
during a test.

A collector can have several recordings, and its test replays all of them.

You can record a collector that has a `TestCollectorFixture` test in
`internal/collector/<name>`: `adcs`, `adfs`, `cache`, `container`, `cpu`,
`dfsr`, `dhcp`, `dns`, `hyperv`, `mscluster`, `msmq`, `nps`, `scheduled_task`,
`smb`, `smbclient`, `storage_spaces` and `update`. If the collector you run has
no such test, open an issue that names the collector and the role. A maintainer
adds the test, and you run it as shown below.

Read the comment of the test before you record: some collectors need a certain
setup or traffic during the recording, e.g. `dhcp`, `hyperv`, `scheduled_task`,
`smb`, `smbclient` and `update`. `hyperv` needs a running virtual machine whose
name starts with `lab-`, and also records the names and disk paths of all other
ones. If its test fails on `windows_hyperv_hypervisor_logical_processor_total_run_time_seconds_total`
right after the recording, run it once more with
`WINDOWS_EXPORTER_UPDATE_FIXTURES=metrics`.

## Requirements

- The Windows host that runs the role. Run PowerShell as administrator if the
  collector needs administrator rights, see [permissions](permissions.md).
- Git and Go. Install both with:

  ```powershell
  winget install --id Git.Git
  winget install --id GoLang.Go
  ```

  Open a new PowerShell window afterwards, so `git` and `go` are on the path. Go
  downloads the version that the repository needs by itself.

## Record

Replace `cpu` with the collector you record:

```powershell
git clone https://github.com/prometheus-community/windows_exporter.git
cd windows_exporter
$env:WINDOWS_EXPORTER_UPDATE_FIXTURES = 1
go test ./internal/collector/cpu -run TestCollectorFixture -count=1 -v
Remove-Item Env:WINDOWS_EXPORTER_UPDATE_FIXTURES
```

The `record` subtest reads Windows and writes the two files. Then one subtest per
recording, e.g. `server2025`, checks that the files give the same metrics. All
must report `PASS`. If `record` fails, no file
changes; please share the output in an issue instead. If a later subtest fails,
the new files are already written; share them together with the output.

To keep a second recording of the same Windows version, for example for another
role version, set `$env:WINDOWS_EXPORTER_FIXTURE_NAME`, e.g. to `exchange2019`.
Remove the variable afterwards with
`Remove-Item Env:WINDOWS_EXPORTER_FIXTURE_NAME`, or the next recording gets the
same name. Set it on Windows multi-session editions too, which can report
themselves as a server.

`git status` lists the files that changed.

## Check for private data

Names are recorded as Windows reports them. Results of WMI and other Windows
APIs are recorded with every property that the collector reads and with the text
of errors, also if that is not in the `.prom` file, so they can contain host and
domain names, file paths and IDs. Depending on the collector, names can contain
process, service, site, database, virtual machine, container, pod, namespace,
network adapter, volume, cluster, node or resource names, IP addresses, and
usernames. The default name of a cluster IP address resource contains its
address. Some tests keep only a few instances, but check both files before you
share them.

To hide a name, replace it with a neutral one, such as `site1`, in both files,
the same way everywhere. Then run the test once more without the environment
variable; it must still pass:

```powershell
go test ./internal/collector/cpu -run TestCollectorFixture -count=1
```

## Share

Pick one:

- Open a pull request with the two files. Sign off the commit as described in
  [CONTRIBUTING.md](../CONTRIBUTING.md#sign-off-your-work).
- Attach both files, in a ZIP archive, to an issue.

Add the Windows version (the output of `winver`) and the version of the role,
for example Exchange Server 2019 CU14.
