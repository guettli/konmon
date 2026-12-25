---
summary: "Nodes whose disk stays almost full: the kubelet's filesystem (nodefs) or the one of the container images (imagefs, if separate) has used 85% of its space or inodes for 15 minutes, counted like the kubelet does (capacity minus available)"
---

The kubelet deletes unused images from 85% on (image garbage collection, every 5 minutes, down to 80%). It evicts Pods when nodefs has less than 10% or imagefs less than 15% free; the `conditions` check reports that as `DiskPressure`. A root disk which stays above 85% is one which image garbage collection cannot clean up, and this finding comes before Pods are evicted. For a separate image disk, 85% is where eviction starts.

Besides the images (without a separate imagefs), nodefs holds container logs and `emptyDir` volumes. Volumes of local-path and similar provisioners live on nodefs too.

A full inode table has the same effect as a full disk: no new files can be created. Many small files (e.g. in an `emptyDir` or a local-path volume) use up the inodes before the space.

The numbers come from the summary API of each kubelet, read via the API server proxy (`get` on `nodes/proxy`) every `--volume-stats-interval`. Without this permission, or while the numbers are out of date, the previous findings stay.

## Fix

Find what uses the space on the node: large `emptyDir` or local-path volumes, container logs, many large images in use. Delete what is not needed, or give the node a bigger disk.

## Parameters

- `percent`: report a filesystem when this share of its space or inodes is used. The default matches the kubelet's image garbage collection threshold.
