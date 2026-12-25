---
summary: "Pods which reference a Secret which does not exist (and is not optional): a container which starts (again) cannot get it, or the volume cannot be mounted"
from: [Popeye]
---

A running container keeps what it got when it started. The next start fails: a container with an env reference to a missing Secret is not created (`CreateContainerConfigError`), and a Pod with a missing Secret volume stays in `ContainerCreating`. The Secret was often deleted, renamed, or not created yet by the tool which makes it (an operator, external-secrets).

The references checked are `env`, `envFrom`, `secret` and `projected` volumes, the `nodePublishSecretRef` of inline CSI volumes, and `imagePullSecrets`. The `secretRef`s of deprecated in-tree volume plugins (`cephfs`, `rbd`, ...) are not checked. References marked `optional: true` are fine.

Only the name is checked: konmon sees only the metadata of Secrets, so a missing key is not seen. A missing image pull Secret is info only: the kubelet pulls without it, which works for public images.

Finished Pods (e.g. of a Job) are not reported: they do not start again. Neither are Pods being deleted (`helm uninstall` deletes the Secret and the Deployment at once).

konmon watches the metadata of all Secrets for this check. Without `list` permission on Secrets, the check is skipped.

## Fix

Create the Secret, or correct its name in the Pod's workload. If the Pod can run without it, mark the reference `optional: true`.
