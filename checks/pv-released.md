---
summary: "PersistentVolumes which are Released (their claim was deleted, reclaim policy Retain) or Available (no claim): storage which is paid for and probably forgotten"
from: [k8sgpt, Popeye]
---

**Released:** the claim was deleted, and the reclaim policy (usually `Retain`) kept the volume and its data. With `Delete`, a volume is Released for a short while until the provisioner deletes it. A Released volume is not bound to a new claim by itself: it still names the old claim in `spec.claimRef`.

**Available:** the volume has no claim. A volume created by hand for a claim which does not exist yet is Available until the claim comes; that is normal for a short while.

## Fix

If the data is still needed, point `spec.claimRef` at the claim which should get it, or remove only `claimRef.uid` and `claimRef.resourceVersion`: then only that claim can bind it. Removing `spec.claimRef` entirely makes the volume Available to any matching claim, also one in another namespace, which then sees the retained data. If not, delete the PersistentVolume, and then the storage behind it: with `Retain`, deleting the PersistentVolume does not delete the disk.
