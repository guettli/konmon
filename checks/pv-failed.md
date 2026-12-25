---
summary: "PersistentVolumes in phase Failed: automatic reclamation failed"
from: [k8sgpt]
---

A PersistentVolume goes to phase `Failed` when its claim was deleted and the reclaim policy (`spec.persistentVolumeReclaimPolicy`) could not be carried out, e.g. the provisioner could not delete the volume in the storage backend. The message of the finding includes `status.message` of the volume when it has one.

The volume, and possibly the storage behind it, stays until someone cleans it up. With policy `Delete` the storage may still exist and cost money.

## Fix

Read the message and the events of the volume (`kubectl describe pv NAME`), and the logs of the CSI driver or provisioner. Delete the storage in the backend if it still exists, then delete the PersistentVolume.
