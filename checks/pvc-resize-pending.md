---
summary: "PersistentVolumeClaims whose resize does not finish: more storage is requested (spec.resources.requests.storage) than the volume has (status.capacity.storage) for 15 minutes, and no resize condition says why"
---

After `spec.resources.requests.storage` of a bound claim is raised, the volume is expanded, and `status.capacity.storage` shows the new size. Until then, the application has less space than requested.

The `conditions` check reports the resize conditions (`Resizing`, `FileSystemResizePending`, `ControllerResizeError`, `NodeResizeError`, also with an infeasible resize). This check finds a resize which shows none of them. The message tells the likely cause:

- the state of the resize (`status.allocatedResourceStatuses`), when Kubernetes reports one;
- a volume created from a snapshot or a clone (`dataSource`, `dataSourceRef`) which is smaller than requested;
- otherwise: the CSI driver probably does not support expansion (no resizer).

## Fix

Check that the CSI driver supports expansion and runs its resizer (the `csi-resizer` sidecar). The events of the claim may tell more: `kubectl describe pvc NAME`.
