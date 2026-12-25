---
summary: "PersistentVolumeClaims whose volume is almost full: the used space or the used inodes reach a threshold (default 90%)"
---

When a volume is full, the application cannot write any more: databases stop or crash, and logs and uploads fail. Running out of inodes has the same effect while space is still free, e.g. with many small files. Like `df`, the share counts blocks reserved for root as not available.

The numbers come from the kubelet of the Node which mounts the volume, so only mounted volumes are checked. Read-only volumes (access mode `ReadOnlyMany` only, or every running Pod mounts them read-only) are skipped: a read-only image is full by design.

On a shared filesystem the kubelet reports the whole filesystem for a `local` PV, and nothing for a `hostPath` PV. So volumes of provisioners which make a directory on the node's filesystem (local-path, OpenEBS LocalPV hostpath) are skipped: their fill level is the node's (watch that with node-exporter or similar), and every such PVC on the node would report the same. A `local` PV on a disk of its own (hand-written, or the local-static-provisioner) is checked.

The `pvc-full-soon` check reports volumes which grow steadily and will be full soon.

## Fix

Delete data which is no longer needed, or expand the volume: raise `spec.resources.requests.storage` of the PVC, if its StorageClass has `allowVolumeExpansion: true`.

## Parameters

- `percent`: report a volume once its used space or its used inodes reach this share (in %).
- `sharedFilesystems`: true checks volumes of local-path and OpenEBS LocalPV hostpath too, although their numbers are those of the node's filesystem.
