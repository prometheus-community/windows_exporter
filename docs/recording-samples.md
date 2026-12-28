# Recording samples for collector tests

Collector tests can replay data that was recorded on a real Windows host. With
a recording, maintainers can reproduce a bug, or test a collector for a role
they don't run themselves, such as Exchange, SQL Server or a failover cluster.
This guide is for users who run such a host and want to help.

## What a recording contains

A recording is two files in the collector's `testdata` directory:

- `fixture.json` holds the raw values that the collector read from Windows
  performance counters and WMI, including the instance names.
- `metrics.prom` holds the metrics that the collector built from those values.

Performance counters, most WMI queries and the DHCP server API are recorded so
far. Collectors that also read other Windows APIs still read those from the host
during a test.

You can record a collector that has a `TestCollectorFixture` test in
`internal/collector/<name>`: `adcs`, `adfs`, `cache`, `cpu`, `dfsr`, `dhcp`, `dns`, `msmq`, `nps`,
`smb` and `smbclient`. If the collector you run has no
such test, open an issue that names the collector and the role. A maintainer
adds the test, and you run it as shown below.

Read the comment of the test before you record: some collectors need a certain
setup or traffic during the recording, e.g. `smb` and `smbclient`.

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

The test runs twice: the `record` subtest reads Windows and writes the two
files, then the `replay` subtest checks that the new files give the same
metrics. Both must report `PASS`. If the test fails, the files stay unchanged;
please share the output in an issue instead.

`git status` lists the files that changed.

## Check for private data

Instance names are recorded as Windows reports them. Depending on the
collector, they can contain process, service, site, database, virtual machine,
network adapter or volume names, and usernames. Some tests keep only a few
instances, but check both files before you share them.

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
