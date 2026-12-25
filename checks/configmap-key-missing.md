---
summary: "Pods which reference a ConfigMap, or a key of it, which does not exist (and is not optional): the container cannot start"
from:
  - Popeye
---

A container of the Pod takes environment variables (`env[].valueFrom.configMapKeyRef`, `envFrom[].configMapRef`) or a volume (`configMap`, or a `configMap` source of a `projected` volume) from a ConfigMap which does not exist, or which lacks a key the Pod names. The kubelet does not start the container until it appears: it waits with `CreateContainerConfigError`, or the Pod hangs in `ContainerCreating` for a volume.

A reference marked `optional: true` is not reported. An environment variable takes its value from `data` only, so a key which is only in `binaryData` is reported for `configMapKeyRef`; a volume item may come from either.

Finished Pods (`Succeeded`, `Failed`) and terminating Pods are not checked: a Job's Pod may outlive a ConfigMap pruned since, and `helm uninstall` deletes the ConfigMap and the Deployment at once.

konmon keeps all ConfigMaps of the cluster in memory for this check (not in its database). Disable it on clusters with many large ConfigMaps.

## Fix

Create the ConfigMap or add the missing key (in the Pod's namespace), correct the name in the Pod's template, or mark the reference `optional: true` if the Pod can run without it.
