---
summary: "containers without any resource requests or limits: the scheduler cannot place them sensibly and they are evicted first"
from: [Popeye]
---

A container without requests and limits counts as using nothing for the scheduler, so a node can be packed with such containers. When all containers of a Pod have neither, the Pod is in QoS class `BestEffort`: when a node runs short of memory, the kubelet evicts these Pods first.

The check is off by default: in most clusters most containers have no requests, which is noise. Enable it with `--enable-check container-resources-missing`. Missing limits alone are not reported: CPU limits are often left out on purpose. The `container-cpu-request-missing` check (on by default) reports containers without a CPU request.

Pods of a workload, ReplicaSets of a Deployment and Jobs of a CronJob are reported via the workload. Objects of other owners (the custom resource of an operator, an Argo Rollout, the Node of a static Pod) are reported themselves.

A LimitRange of type `Container` in the namespace with a `defaultRequest`, `default`, `max` or `min` of any resource (also only `ephemeral-storage`) gives the Pods requests or limits when they are created: then the containers of a workload are not reported. Pods created before the LimitRange have none, but their workload is no longer reported.

## Fix

Set `resources.requests` (at least `cpu` and `memory`) in the container, based on what it uses (`kubectl top pod`).
