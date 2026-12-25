---
summary: "control-plane components whose leader-election Lease in kube-system is not renewed: critical for kube-controller-manager and kube-scheduler, warning for the cloud controller manager and for Leases left behind (not renewed for leftoverHours)"
---

The leader of `kube-controller-manager`, `kube-scheduler` and the cloud controller manager (`cloud-controller-manager`, `k3s-cloud-controller-manager`) renews its Lease in `kube-system` every few seconds. A Lease which was not renewed for `staleSeconds` (at least its `leaseDurationSeconds`) means the component runs in no replica, hangs, or cannot reach the API server.

The cluster seems fine for a while, but nothing is reconciled: without the controller manager no Pod of a Deployment, Job or DaemonSet is created or replaced, and nothing is garbage collected; without the scheduler new Pods stay `Pending`; without the cloud controller manager new Nodes (and LoadBalancer Services) are not set up.

A component which was turned off for good (`--leader-elect=false`, k3s `--disable-cloud-controller`, another cloud controller manager) leaves its Lease behind: after `leftoverHours` the finding is a warning which says to delete it.

Clusters whose control plane is hidden (managed Kubernetes) may have no such Leases; then nothing is reported. Not covered: Leases outside `kube-system` (OpenShift's scheduler), and a component which crashes and restarts within `staleSeconds` (it renews again).

`renewTime` is set by the leader's clock and compared with konmon's clock: keep `staleSeconds` well above the clock skew. If konmon's own watch of the Leases fails, the findings stay as they are. The finding is on the Namespace `kube-system` (one per Lease), so it is not shown with `-n kube-system`.

## Fix

Check the component's Pods (or the service on the control-plane nodes) and their logs: `kubectl -n kube-system get pods`. If the component was turned off or replaced on purpose, delete the Lease: `kubectl -n kube-system delete lease NAME`.

## Parameters

- `staleSeconds`: report a Lease which was not renewed for this long (at least its `leaseDurationSeconds`). 0 disables the check.
- `leftoverHours`: a Lease not renewed for this long is probably left behind: the finding is a warning which says to delete it. 0 turns this off.
