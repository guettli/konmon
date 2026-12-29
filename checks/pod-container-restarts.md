---
summary: Pod containers which restarted often and are unhealthy right now
from:
  - check-conditions
---

A container which starts again and again does not show up in `status.conditions` of the Pod, so the `conditions` check does not see it. This check reports a container (also an init or ephemeral container) with many restarts (`restartCount`) while it is in trouble: waiting (e.g. `CrashLoopBackOff`) or not ready.

Once the container is ready again, the finding resolves: `restartCount` only grows, so a recovered Pod would be reported forever otherwise. A finished Pod (e.g. a Job's Pod which succeeded after retries) is not reported.

If the last restart came from a reboot of the Node (the container was ended with reason `Unknown` when konmon saw the Node boot again), the message says so: the restarts are not (all) the container's fault. This needs containerd; CRI-O ends such containers with `ContainerStatusUnknown`, which is not recognized.

## Fix

Look at the logs of the previous run of the container: `kubectl logs POD -c CONTAINER --previous`, and at `kubectl describe pod POD` (last state, exit code, `OOMKilled`, failing probes).

## Parameters

- `restarts`: report a container after this many restarts. 0 disables the check.
