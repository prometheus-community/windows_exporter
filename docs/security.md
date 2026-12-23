# Securing the exporter

This page describes what an administrator has to protect: the metrics endpoint,
and the files and folders that the service trusts.

## Who can read the metrics

By default, the exporter listens on port 9182 on all addresses, without TLS and
without authentication. Everyone who can connect can read all metrics. The MSI
opens the port in the Windows Firewall only if the Firewall Exception feature is
selected, on the command line with `ADDLOCAL=FirewallException`.

Some labels hold more than numbers:

- `path_name` of `windows_service_info` has the command line of each service,
  including its arguments. The `service` collector is enabled by default.
- `cmdline` of `windows_process_info` has the command line of each process. The
  `process` collector is not enabled by default. Turn the label off with
  `--no-collector.process.cmdline`.

Command lines can contain passwords and tokens. Restrict who can scrape with one
or more of these:

- A firewall rule for the Prometheus servers only. The MSI creates it with
  `ADDLOCAL=FirewallException REMOTE_ADDR=<addresses>`.
- A single listen address, with the MSI property `LISTEN_ADDR` or the flag
  `--web.listen-address`, for example an address in a management network.
- TLS and authentication with a [web config](https://github.com/prometheus/exporter-toolkit/blob/master/docs/web-configuration.md),
  set with `--web.config.file`.

## Files and folders

The service runs as `LocalSystem` by default. Whoever can change the files below
can make it run or write something else, so only administrators may have write
access to them:

- The install folder. A user who can replace `windows_exporter.exe` or add a DLL
  next to it can run code as the service account.
- The config file and the web config file. They decide what the exporter
  collects, where it writes its log, and who can read the metrics.
- The folder of the log file, if `--log.file` is a path.

The default install folder below `C:\Program Files` is writable only for
administrators. Files that you create there or copy to it are protected too. A file
that you move there can keep its old permissions, so copy it instead. Other places
are usually not protected:

- In a new folder in the root of a drive, such as `D:\windows_exporter`, all
  signed-in users can create files by default, and on many systems also change
  existing ones. This also applies to a folder that is only named `Program Files`
  on another drive.
- In a new folder below `C:\ProgramData`, all users can create files by default.

The installer does not change the access to a folder that you choose with
`APPLICATIONFOLDER`, or to a file that you pass with `CONFIG_FILE`. Create and
protect the folder before you install. In an elevated PowerShell:

```powershell
$folder = 'D:\windows_exporter'
New-Item -ItemType Directory -Path $folder

# Full control for SYSTEM and Administrators, read access for Users, and nothing
# inherited from the drive. The SIDs work in every display language.
icacls $folder /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-32-545:(OI)(CI)RX'
```

`New-Item` fails if the folder already exists. Do not reuse such a folder: a user
may have created it, and then keeps access that these commands do not remove.
Rename it, create a new one, and copy back only files that you have checked.

The folders above it must not let users rename or replace it either, so do not
use a folder below one that users can change.

All users can read the folder, as with the default one. Keep a TLS key and a web
config with password hashes in a folder without the entry for Users
(`*S-1-5-32-545`).

If the service runs under [another account](permissions.md), grant that account
read access, and write access only to the folder of the log file.

### Textfile folders

The [textfile collector](collector.textfile.md) publishes what it finds in its
folders, so everyone with write access there can publish metrics. Grant write
access only to the accounts of the jobs that write them.
