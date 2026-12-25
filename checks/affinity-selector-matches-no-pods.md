---
summary: Pod affinity, Pod anti-affinity and topology spread selectors of a workload which match no Pod in the namespaces they select
---

The labels of a Pod are written twice: in the pod template and in these selectors. So a typo is easy (`app: gw-intrn`), or a chart renames its labels (`app` to `app.kubernetes.io/name`) and forgets one selector. Kubernetes accepts it, and the selector silently matches nothing: anti-affinity no longer keeps the replicas apart, a spread constraint no longer spreads, and a required affinity keeps the Pods Pending.

The message names the field of the selector, and for a selector of the own namespace the labels of the workload's Pods, so a typo stands out.

A selector counts as matching if it matches a Pod of a selected namespace, or the pod template of a workload there (scaled to zero, a CronJob between runs). The workload's own template counts too: anti-affinity against its own Pods is the common case. The selected namespaces are the own one, or those of the term's `namespaces` and `namespaceSelector`. A namespace konmon may not read is not checked.

Selectors with labels which controllers add (`pod-template-hash`, `job-name`) are not checked. Objects with a controller are checked at the controller (a Deployment, not its ReplicaSets). Argo Rollouts are checked like Deployments; the labels of their canary, stable, active and preview metadata count.

The rules are those of `kubenorm norm` (package podselector), which checks rendered manifests before they are applied.

## Fix

Make the selector match the labels of the Pods it should select: fix the typo, or update the selector to the renamed labels.
