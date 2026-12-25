---
summary: "suspended CronJobs and Jobs, and cordoned Nodes: often a manual action which was not undone"
from: [k8sgpt, Popeye]
---

A CronJob or Job with `spec.suspend: true` does not start new runs or Pods. A cordoned Node (`spec.unschedulable: true`, set by `kubectl cordon` or `kubectl drain`) gets no new Pods.

Both are often set by hand during maintenance or an incident and then forgotten. The finding is info and never alerts. A suspended Job or CronJob which is meant to be started later, or a Node which is cordoned on purpose, is fine.

## Fix

If it is no longer needed: `kubectl patch cronjob -n NAMESPACE NAME -p '{"spec":{"suspend":false}}'` (the same for a Job) or `kubectl uncordon NODE`. If it is managed by GitOps, change it in git instead.
