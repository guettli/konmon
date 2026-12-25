---
summary: "objects which have been in deletion for too long: usually a finalizer whose controller is gone or failing"
from:
  - check-conditions
---

Kubernetes sets `metadata.deletionTimestamp` when an object is deleted, but removes the object only once its `metadata.finalizers` are empty. Each finalizer belongs to a controller which cleans up (e.g. a cloud volume or load balancer, or child objects) and then removes its finalizer. An object which stays in deletion usually waits for a controller which is gone (uninstalled before the objects it manages), failing, or blocked on what it cleans up. The detail `finalizers` lists the finalizers left.

A Namespace in deletion waits for all objects in it. A Pod in deletion waits for its kubelet; on a Node which is down it stays until the Node comes back or is removed.

ConfigMaps, Events, ServiceAccounts, PersistentVolumes, CronJobs, ControllerRevisions and a few other types are not checked, so that this check alone does not make konmon watch and store them (the same types as the `conditions` check).

## Fix

Find the controller of the finalizer and make it run again, or check its logs for why it cannot clean up. Remove a finalizer by hand only when you are sure its cleanup is done or not needed, since its resources may be left behind: `kubectl patch KIND NAME --type=merge -p '{"metadata":{"finalizers":null}}'`.

A Namespace is usually held by `spec.finalizers: [kubernetes]`, which the patch does not remove. Look at its `status.conditions` (e.g. `NamespaceDeletionDiscoveryFailure`: an APIService is unavailable) and at the objects left in it.

## Parameters

- `olderThanSeconds`: report an object when its `deletionTimestamp` is older than this. 0 disables the check.
