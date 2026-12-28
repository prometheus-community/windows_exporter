# container collector

Scoped notes for `internal/collector/container`. General rules are in the root
[AGENTS.md](../../../AGENTS.md).

## Recording

`TestCollectorFixture` replays the recordings of a Windows Server 2019 and a Windows
Server 2025 host with containerd and these containers:

- `lab-nano`: process isolated, started with `ctr run --config`, so the CRI does
  not list it and its Kubernetes labels are empty. The spec names an endpoint of
  an HNS network in `windows.network.endpointList`; without one there are no
  network metrics.
- `hostprocess`: a HostProcess container of the pod `lab-hostprocess`, started
  with `crictl runp`, `create` and `start`. It needs no CNI plugin.

Stopped pods and their containers are left out. Everything else the CRI, HCS and
HNS return is recorded, so check the IDs and pod names before you share it.

The recordings do not cover Hyper-V isolated containers, or process isolated
containers with Kubernetes labels.
