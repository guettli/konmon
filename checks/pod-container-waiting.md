---
summary: "containers which cannot start: image pull errors, bad configuration (a missing ConfigMap key, an invalid image name), failing hooks"
from: [k8sgpt]
---

The container waits with a reason which means it will not start without a change: `ImagePullBackOff`, `ErrImagePull`, `ErrImageNeverPull`, `InvalidImageName`, `ImageInspectError`, `CreateContainerConfigError`, `CreateContainerError`, `PreCreateHookError`, `PreStartHookError` or `RunContainerError`. Init containers are checked too. The message adds the message of the kubelet, which usually names the cause.

An image pull can fail for a short time (a registry which is down, a rate limit) and succeed on the next try. `CrashLoopBackOff` is left to `pod-container-restarts`.

## Fix

Read the message, or the events of `kubectl describe pod NAME`. For image pull errors, check the image name and tag, and the `imagePullSecrets` for a private registry. For `CreateContainerConfigError`, create the missing ConfigMap, Secret or key the container references.
