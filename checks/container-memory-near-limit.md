---
summary: "containers whose memory use (working set) stays at a share of their memory limit (default 90%) for 15 minutes: at the limit the kernel OOM-kills them unless it can reclaim page cache"
from:
  - Popeye
---

When a container reaches its memory limit, the kernel kills it (`OOMKilled`) unless it can reclaim page cache, and the kubelet restarts it. A short peak is normal, so only a level which stays for 15 minutes is reported.

The working set includes active page cache, so databases and programs which size their heap to the limit (JVM, `GOMEMLIMIT`) may sit there harmlessly: raise `percent`, or disable the check for them in the config file.

The use comes from the metrics API (metrics-server), sampled every `--usage-interval`; the latest sample counts. The limit is the applied one (in the status, after an in-place resize), else the one of the spec. Only running Pods are checked, including sidecars (init containers with `restartPolicy: Always`). Containers without a memory limit are not checked: they are bounded by the Node, not by a limit.

## Fix

Raise the memory limit of the container, or find out why it uses so much memory (a leak, a cache without a bound, a heap sized too close to the limit).

## Parameters

- `percent`: report a container whose working set is at least this share (in %) of its memory limit.
