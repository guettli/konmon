---
summary: "resource requests and limits whose value is almost certainly a mistake: 1000 CPU cores, or 1m memory (a thousandth of a byte, instead of 1Mi)"
---

A unit suffix is easy to get wrong. `cpu: 1000` asks for 1000 cores, and no node has that many. `memory: 1m` is a thousandth of a byte, and `memory: 512` is 512 bytes: far too little for any container. For a tiny memory value of plain digits the message guesses what was meant (`did you mean 512Mi?`).

Only `cpu` and `memory` are looked at, in `requests` and `limits` of all containers and init containers. An explicit 0 means "no request" and is legal. A missing CPU request is reported by `container-cpu-request-missing`; a container without any requests or limits by `container-resources-missing` (off by default).

The Pods of a workload, the ReplicaSets of a Deployment and the Jobs of a CronJob are reported via the workload. Objects of other owners (an operator's custom resource, an Argo Rollout, a static Pod's Node) are reported themselves.

## Fix

Correct the value in the workload, e.g. `memory: 1Mi` instead of `1m`, `cpu: 100m` instead of `100`. If the value is right, raise or lower the threshold, e.g. `--check-param container-resources-strange.maxMemory=2Ti`.

## Parameters

- `maxCpu`: report more CPU than this many cores. Like all parameters of this check, a Kubernetes quantity ("64", "1m", "1Ti"); 0 disables the rule.
- `minCpu`: report less CPU than this, but more than nothing. 0 disables the rule.
- `maxMemory`: report more memory than this. 0 disables the rule.
- `minMemory`: report less memory than this, but more than nothing: usually a missing `Mi` or `Gi` suffix. 0 disables the rule.
