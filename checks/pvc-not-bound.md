---
summary: PersistentVolumeClaims which are Lost, or Pending for longer than a grace period
from: [k8sgpt]
---

**Lost:** the PersistentVolume the claim was bound to is gone. Pods which use the claim do not start.

**Pending:** no volume was bound to the claim: no matching PersistentVolume exists, the provisioner of the StorageClass failed, or the StorageClass does not exist (the message says so). Pods which use the claim stay Pending.

A Pending claim of a StorageClass with `volumeBindingMode: WaitForFirstConsumer` which no Pod uses is fine and not reported: it binds when a Pod needs it. A claim of a generic ephemeral volume counts as used by its Pod.

## Fix

Look at the events of the claim: `kubectl describe pvc -n NAMESPACE NAME`. Check that the StorageClass exists and that its provisioner runs; a claim without `storageClassName` gets the default StorageClass. Only a claim with `storageClassName: ""`, or one in a cluster without a default class, needs a matching PersistentVolume made in advance: check that it exists.

## Parameters

- `pendingGraceSeconds`: report a Pending claim only when it is older than this. Provisioning a volume takes a while.
