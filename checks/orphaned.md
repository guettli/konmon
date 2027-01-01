---
summary: "resources which neither a controller nor a GitOps tool manages: created by hand (kubectl apply, a plain helm install, the Rancher UI) and not in git"
from: [korphan]
---

An object which nobody manages is not in git: it is lost when the cluster is rebuilt, and nobody knows why it is there. The check assumes that everything in the cluster comes from git, so it is off by default and its findings are info. Enable it with `--enable-check orphaned`.

The message adds how the object most likely got into the cluster, so you know where to look: `likely: helm release NAMESPACE/NAME`, `kubectl apply`, `rancher UI/API (norman) by USER`, `manager X` (a field manager in `metadata.managedFields`). None of these make it managed. The objects of one Helm release are one line in the text output (`--group=false` lists them): one decision, to put the release into git or uninstall it.

A resource is managed, and not reported, if it:

- has an `ownerReference`;
- carries the tracking label or annotation of a GitOps tool (Flux, Argo CD, Fleet), or the tool is its field manager (`kustomize-controller`, `argocd-controller`; a write to a subresource like `status` does not count). The marks count whether the tool is installed in this cluster or not: it may run in another cluster and apply to this one. So a stale mark, of a deleted Application or an uninstalled tool, hides an orphan;
- was created by the control plane, the kubelet or the distribution (RKE2's bootstrap RBAC and NetworkPolicies, Calico's defaults, what `argocd cluster add` creates);
- belongs to a Helm release of a HelmChart (the helm-controller of k3s and RKE2) which is managed itself, or to a system chart Rancher installs itself (fleet, rancher-webhook, in their `cattle-*` namespace). A plain `helm install`, Rancher itself and apps of the Rancher UI are reported;
- is reconciled by an operator which sets no `ownerReference`: a label in the domain of an installed operator's API group, cert-manager Secrets, GitOps credentials, leader-election ConfigMaps, istiod's CA, kinds on the skip list. Rancher counts as such an operator for what only Rancher itself wrote in its own places (cattle.io groups and CRDs, its namespaces and roles), unless a user created it through the Rancher API (`field.cattle.io/creatorId`);
- was written only by controllers which run in the cluster: each field manager in `metadata.managedFields` (without writes to a subresource) is named like a Deployment, StatefulSet or DaemonSet, or like one of their containers or images (`fleetagent` for the Deployment `fleet-agent`, the kubebuilder default `manager` for a container `manager`). kubectl commands which only change objects (`kubectl-edit`, `kubectl-patch`, `kubectl-label`, ...) are left out: editing what a controller made is drift, not an orphan. A write by a client of a person keeps the object reported, even if a workload has the same name: any other kubectl command (`kubectl-client-side-apply`, `kubectl-create`), `helm`, `curl`, `Go-http-client`, `python-requests`, `OpenAPI-Generator`, `Mozilla`, `k9s`. A tool of your own which runs in the cluster and writes under its container's name is taken for a controller;
- is a PersistentVolumeClaim of a `volumeClaimTemplate` of an existing StatefulSet, within its replicas.

A Pod or Job without owner is only reported once it is older than `maxDebugPodAge`: `kubectl run` for debugging is fine for a while. A finished Job with `ttlSecondsAfterFinished` is never reported: it deletes itself.

An operator counts as installed if konmon watches one of its types, not if discovery lists its group. So with RBAC which hides the types of cert-manager, or `--exclude-resource` of all of them, its TLS Secrets are reported.

Unlike korphan, the marks of GitOps tools count even if the tool is not in the cluster, and labels which an operator adds to objects it only reads do not make an object managed.

## Fix

Put the object into git (and let the GitOps tool apply it), or delete it if it is not needed. If it is fine as it is, set the annotation `korphan.guettli.github.io/ignore` with a reason on it; without a reason it is still reported. For a tool konmon does not know, use the parameters below.

## Parameters

- `maxDebugPodAge`: a Pod or Job without owner younger than this is not reported. A duration like `2h` or `1h30m`.
- `managerLabels`: label keys whose presence marks an object as managed, for tools konmon does not know.
- `managerAnnotations`: annotation keys whose presence marks an object as managed, for tools konmon does not know. `["meta.helm.sh/release-name"]` accepts plain helm installs.
- `fieldManagers`: field managers (`metadata.managedFields`) which mark an object as managed, for tools konmon does not know.
- `skipKinds`: more kinds which an operator manages, as `group/Kind` (`Kind` for the core group). Objects of these kinds are not reported.
- `ignoreNames`: globs of object names which are never reported (`*` and `?` do not match `/`).
