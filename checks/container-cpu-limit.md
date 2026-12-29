---
summary: "containers with a CPU limit, and LimitRanges which give containers one: the kernel throttles them (CFS quota) as soon as they use the limit within a scheduling period, even while the node has idle CPU"
---

A CPU limit becomes a CFS quota: once a container has used its limit within a scheduling period, the kernel throttles it until the next one, even while the node has idle CPU. That shows up as latency spikes and slow starts, not as an error. Without a limit a container can use idle CPU, and under contention its CPU request still holds it to its share.

A limit of `0` is no limit (no CFS quota) and is not reported. Only long-running containers are checked: regular containers and native sidecars (init containers with `restartPolicy: Always`).

Pods of a workload are reported via the workload (Deployment, StatefulSet, DaemonSet, Job, CronJob). A LimitRange of type `Container` with a CPU `default` (or `max`, from which Kubernetes fills in the default) gives every container without a CPU limit one when its Pod is created: it is reported once, at the LimitRange, not at each workload of the namespace. `allowGuaranteed` does not apply to the LimitRange: a container with its own CPU request gets the default limit, not a limit equal to its request.

A standalone Pod whose CPU limit a LimitRange set (the annotation `kubernetes.io/limit-ranger` says so) is not reported either, while a LimitRange in its namespace still gives that limit. After the LimitRange is gone or gives another limit, the Pod is reported for the limit it kept. With several LimitRanges the annotation names only what the last one set: a Pod may then be reported at both places.

A limit can be on purpose: a container whose CPU request equals its limit (Guaranteed QoS) for the static CPU manager. See `allowGuaranteed`.

## Fix

Drop the CPU limit and set a CPU request (`resources.requests.cpu`) instead. For a LimitRange, drop `default.cpu` and `max.cpu` of its `Container` item; a `defaultRequest.cpu` is fine.

## Parameters

- `allowGuaranteed`: skip containers whose CPU request equals the CPU limit (Guaranteed QoS on purpose, e.g. for the static CPU manager). A missing request counts as equal: Kubernetes then sets the request to the limit.
