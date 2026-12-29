---
summary: "PersistentVolumeClaims whose volume will be full soon at the growth of the last days: warning within 7 days, critical within 2 days"
---

`pvc-almost-full` says "it is at 90%"; this check says "it will be full on Tuesday", for a large volume which fills fast and a small one which fills slowly alike. A full volume makes writes fail: a database stops, an app crashes.

The growth is a straight line through the hourly samples which `konmon run` stores (the last 3 days, at least one day of them). Only steady growth counts: not a one-off copy, not a volume which stopped growing in the last day. `konmon check` has no samples, so it does not report this. A date in the past (old samples, or the volume is full) is left to `pvc-almost-full`.

Volumes of provisioners which make a directory on the node's filesystem (local-path, OpenEBS LocalPV hostpath) are skipped, as by `pvc-almost-full`: their numbers are the node's.

## Fix

Find out what grows (logs, old data, a backlog), and delete or limit it, or expand the volume (`spec.resources.requests.storage`, if the StorageClass has `allowVolumeExpansion: true`).

## Parameters

- `warningDays`: warning when the volume will be full within this many days.
- `criticalDays`: critical when the volume will be full within this many days.
