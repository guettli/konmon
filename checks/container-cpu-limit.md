---
summary: "containers with a CPU limit: the kernel throttles them (CFS quota) as soon as they use the limit within a scheduling period, even while the node has idle CPU"
---

A CPU limit becomes a CFS quota: once a container has used its limit within a scheduling period, the kernel throttles it until the next one, even while the node has idle CPU. That shows up as latency spikes and slow starts, not as an error. Without a limit a container can use idle CPU, and under contention its CPU request still holds it to its share.

A limit of `0` is no limit (no CFS quota) and is not reported. Only long-running containers are checked: regular containers and native sidecars (init containers with `restartPolicy: Always`).

Pods of a workload are reported via the workload (Deployment, StatefulSet, DaemonSet, Job, CronJob). A default CPU limit which a LimitRange sets applies to the Pods only, so it is not seen here.

A limit can be on purpose: a container whose CPU request equals its limit (Guaranteed QoS) for the static CPU manager. See `allowGuaranteed`.

## Fix

Drop the CPU limit and set a CPU request (`resources.requests.cpu`) instead.

## Parameters

- `allowGuaranteed`: skip containers whose CPU request equals the CPU limit (Guaranteed QoS on purpose, e.g. for the static CPU manager). A missing request counts as equal: Kubernetes then sets the request to the limit.
