# `fsrmquota` collector

## Protocol specifications

Behind the calls:

- [`MS-FSRM`](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-fsrm) File Server Resource Manager: quota limits, usage and peak; it covers the COM interfaces, not the `MSFT_FSRMQuota` class the collector queries.
