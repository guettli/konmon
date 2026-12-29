---
summary: "Node taints (NoSchedule, NoExecute) which no Pod tolerates: only Pods which tolerate all taints (CNI, log and monitoring agents) can be scheduled there, usually a leftover of maintenance or of a removed workload"
from: [Popeye]
---

A taint which no Pod tolerates keeps workloads off the Node: it runs only the agents which tolerate everything, and its capacity is wasted. Usually someone tainted the Node for maintenance and forgot to remove the taint, or the workload the Node was reserved for was removed.

Only tolerations of a key count. A wildcard toleration (no key, operator `Exists`; also one per effect, as many DaemonSets have) tolerates every taint and says nothing about whether this one is still wanted.

`PreferNoSchedule` taints are not reported. Neither are taints which Kubernetes, Cluster API, cluster autoscalers (also Karpenter) or agents (Cilium) set by themselves, nor the control-plane taint.

The Pods of a Job count even when finished; other finished Pods do not: Failed (often Evicted) Pods of a removed workload stay until the Pod garbage collector deletes them, and would hide the leftover taint. The Pod templates of CronJobs which are not suspended count too, so a Node reserved for a CronJob is not reported between two runs.

The check is off by default: a taint which reserves a Node for a workload that is not running right now is legitimate. Enable it with `--enable-check taint-not-tolerated`.

## Fix

If the taint is a leftover, remove it: `kubectl taint nodes NODE KEY:EFFECT-`.
