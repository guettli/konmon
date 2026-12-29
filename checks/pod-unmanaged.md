---
summary: "Pods which no controller manages: they are not recreated when they or their node die"
from:
  - Popeye
---

The Pod has no owner reference with `controller: true` (no ReplicaSet, StatefulSet, DaemonSet, Job or other controller). When it is deleted or evicted, or its Node dies, nothing creates it again. Such a Pod is usually a leftover of `kubectl run`, of `kubectl debug` (a debug copy, or the Pod of `kubectl debug node/...`), or a Pod written by hand where a Deployment was meant.

Static Pods (mirror Pods, with the annotation `kubernetes.io/config.mirror`) are managed by the kubelet and not reported. Finished Pods (`Succeeded`, `Failed`) are not reported either.

## Fix

Delete the Pod if it is a leftover. If it should keep running, run it from a Deployment (or another controller) instead.
