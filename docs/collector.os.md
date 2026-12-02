# os collector

The os collector exposes metrics about the operating system

|||
-|-
Metric name prefix  | `os`
Data sources         | Registry
Enabled by default? | Yes

## Flags

None

## Metrics

| Name                                         | Description                                                                                                                                                    | Type  | Labels                                                                                                          |
|----------------------------------------------|----------------------------------------------------------------------------------------------------------------------------------------------------------------|-------|-----------------------------------------------------------------------------------------------------------------|
| `windows_os_hostname`                        | Labelled system hostname information as provided by ComputerSystem.DNSHostName and ComputerSystem.Domain                                                       | gauge | `hostname`, `domain`, `fqdn`                                                                                    |
| `windows_os_info`                            | Contains full product name & version in labels. Note that the `major_version` for Windows 11 is "10"; a build number greater than 22000 represents Windows 11. | gauge | `product`, `version`, `major_version`, `minor_version`, `build_number`, `revision`, `installation_type`         |
| `windows_os_install_time_timestamp_seconds`  | Unix timestamp of OS installation time                                                                                                                         | gauge | None                                                                                                            |
| `windows_os_reboot_required`                 | 1 if Windows has recorded that a reboot is required for the reason in the label, 0 otherwise                                                                   | gauge | `reason`                                                                                                        |

### Reboot required reasons

`windows_os_reboot_required` reads the registry locations that Windows uses to
record a pending reboot, one series per `reason`:

| `reason`              | Set when                                                                                                                                                       |
|-----------------------|----------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `component_servicing` | The key `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\RebootPending` exists: an update, feature or role change waits for a reboot. |
| `windows_update`      | The key `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired` exists: Windows Update installed updates that need a reboot. |
| `file_rename`         | The value `PendingFileRenameOperations` or `PendingFileRenameOperations2` of `HKLM\SYSTEM\CurrentControlSet\Control\Session Manager` lists files to replace or delete at the next boot. Installers and antivirus software set it often, so it alone is a weak signal. |
| `computer_rename`     | The computer name under `HKLM\SYSTEM\CurrentControlSet\Control\ComputerName\ComputerName` differs from the active one: the host was renamed. |

A reason whose registry location cannot be read is left out and fails the
collector's scrape (`windows_exporter_collector_success{collector="os"}`).

### Example metric

```
# HELP windows_os_hostname Labelled system hostname information as provided by ComputerSystem.DNSHostName and ComputerSystem.Domain
# TYPE windows_os_hostname gauge
windows_os_hostname{domain="",fqdn="PC",hostname="PC"} 1
# HELP windows_os_info Contains full product name & version in labels. Note that the "major_version" for Windows 11 is \\\"10\\\"; a build number greater than 22000 represents Windows 11.
# TYPE windows_os_info gauge
windows_os_info{build_number="19045",installation_type="Client",major_version="10",minor_version="0",product="Windows 10 Pro",revision="4842",version="10.0.19045"} 1
# HELP windows_os_install_time_timestamp_seconds Unix timestamp of OS installation time
# TYPE windows_os_install_time_timestamp_seconds gauge
windows_os_install_time_timestamp_seconds 1.6725312e+09
# HELP windows_os_reboot_required 1 if Windows has recorded that a reboot is required for the reason in the label, 0 otherwise
# TYPE windows_os_reboot_required gauge
windows_os_reboot_required{reason="component_servicing"} 0
windows_os_reboot_required{reason="computer_rename"} 0
windows_os_reboot_required{reason="file_rename"} 1
windows_os_reboot_required{reason="windows_update"} 0
```

## Useful queries

Hosts that wait for a reboot after updates or a role change:

```promql
max by (instance) (windows_os_reboot_required{reason=~"component_servicing|windows_update|computer_rename"}) == 1
```

## Alerting examples

**prometheus.rules**

```yaml
- alert: WindowsRebootRequired
  expr: max by (instance) (windows_os_reboot_required{reason=~"component_servicing|windows_update|computer_rename"}) == 1
  for: 24h
  labels:
    severity: info
  annotations:
    summary: "Reboot required on {{ $labels.instance }}"
    description: "{{ $labels.instance }} has waited more than 24 hours for a reboot to finish installing updates or configuration changes."
```
