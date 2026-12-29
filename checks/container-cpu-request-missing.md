---
summary: "containers without a CPU request: the scheduler counts them as using no CPU, so a node can be packed with them, and under contention they get the smallest CPU share (2 of 1024)"
---

The scheduler places Pods by their requests. A container without a CPU request counts as using no CPU, so many of them can land on one node. When the CPUs of the node are busy, the kernel shares the time by the requests: a container without a request gets the smallest share (2 of 1024) and starves next to containers which have one. An explicit request of `0` is the same and is reported too.

A container with a CPU limit above 0 but no request gets the limit as its request from Kubernetes: that is reported by `container-cpu-limit`, not here.

Only long-running containers are checked: regular containers and native sidecars (init containers with `restartPolicy: Always`).

Pods of a workload are reported via the workload. A LimitRange of type `Container` with a CPU `defaultRequest` (or `default`, `max` or `min`, from which Kubernetes fills it in) in the namespace gives the Pods a request when they are created: then a container of a workload without a CPU request is not reported. Pods created before the LimitRange have no request, but their workload is no longer reported. With several LimitRanges in a namespace, one which gives a CPU request is enough: Kubernetes applies them in no fixed order, so a request of `0` from another one may win.

The check overlaps with `container-resources-missing` (off by default), which reports containers without any requests or limits.

## Fix

Set `resources.requests.cpu` in the container, based on what it uses (`kubectl top pod`). A CPU request without a CPU limit is fine.
