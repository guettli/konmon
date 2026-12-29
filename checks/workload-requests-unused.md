---
summary: "containers of Deployments, StatefulSets and DaemonSets which request far more CPU or memory than they used in the last 7 days (from the database of konmon run), but only while a Node they run on is tight: its Pods request at least tightPercent of its allocatable CPU or memory"
---

The scheduler counts requests, not use, so requests which a container does not use keep other Pods off the Node although it has room. In a cluster with room to spare, generous requests harm nobody and are not reported: only while a Node the workload runs on is tight. Each resource counts on its own: a CPU request is reported only while one of these Nodes is tight on CPU, a memory request only while one is tight on memory. A Node is tight now and then, e.g. during a rollout, so a finding is reported only after an hour.

The use comes from the hourly samples which `konmon run` records from the metrics API (metrics-server): CPU is the 95th percentile of the hourly averages over all Pods of the workload, memory the highest working set. For CPU also the highest single sample (of any Pod, e.g. a busy primary among idle replicas) must stay below the request divided by `factor`. The request is the largest one of the running Pods (after VPA, a LimitRange or an in-place resize), else the one of the template. The check needs the database: `konmon check` reports nothing without `--use-db`.

A container which needs its request rarely (a nightly peak older than 7 days, a JVM at start) may look idle: raise `factor`, or disable the check for it in the config file.

## Fix

Lower the request of the container in the workload's template. `konmon suggest-requests` suggests values.

## Parameters

- `tightPercent`: a Node is tight if its Pods request at least this share (in %) of its allocatable CPU or memory.
- `factor`: report a request of at least this many times the use.
- `minCPUMillis`: report a CPU request only if it is at least this many millicores above the use.
- `minMemoryMiB`: report a memory request only if it is at least this many MiB above the use.
- `minHours`: judge only containers with at least this many hours of samples.
