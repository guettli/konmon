// Reports control-plane components whose leader-election Lease in
// kube-system is not renewed: kube-controller-manager, kube-scheduler or
// the cloud controller manager does not run (in any replica), hangs, or
// cannot reach the API server. The cluster seems fine for a while, but
// nothing is reconciled: without the controller manager no Pod of a
// Deployment, Job or DaemonSet is created or replaced and nothing is
// garbage collected; without the scheduler new Pods stay Pending.
//
// The leader renews its Lease every few seconds; a Lease which has not been
// renewed for staleSeconds (at least its leaseDurationSeconds) means no
// replica leads. Clusters whose control plane is hidden (managed
// Kubernetes) may have no such Leases; then nothing is reported. A
// component which was turned off for good leaves its Lease behind: delete
// it. The finding is on the Namespace kube-system, one per Lease.
import { defineCheck, parseTime } from "konmon";

const leases = "leases.coordination.k8s.io";

// The Leases, and what stops without them. Stable texts.
const components = new Map<string, string>([
  [
    "kube-controller-manager",
    "nothing is reconciled (Pods of Deployments, Jobs and DaemonSets, Node lifecycle, garbage collection)",
  ],
  ["kube-scheduler", "new Pods are not scheduled"],
  ["cloud-controller-manager", "new Nodes and LoadBalancer Services are not set up"],
  ["k3s-cloud-controller-manager", "new Nodes are not set up"],
]);

const critical = new Set(["kube-controller-manager", "kube-scheduler"]);

export default defineCheck({
  name: "controlplane-lease-stale",
  match: { resources: ["namespaces"] },
  reads: [leases],
  params: {
    // Report a Lease which was not renewed for this long. 0 disables the
    // check.
    staleSeconds: 300,
  },
  check(ns, ctx) {
    const limit = ctx.params.staleSeconds;
    if (limit <= 0 || ns.metadata.name !== "kube-system" || !ctx.has(leases)) return [];
    const findings = [];
    for (const [name, effect] of components) {
      const lease = ctx.get(leases, "kube-system", name);
      if (!lease || lease.metadata.deletionTimestamp) continue;
      const renewed = parseTime(lease.spec?.renewTime) ?? parseTime(lease.spec?.acquireTime);
      if (!renewed) continue;
      const duration = Number(lease.spec?.leaseDurationSeconds) || 0;
      const stale = Math.max(limit, duration) * 1000;
      if (ctx.now.getTime() - renewed.getTime() <= stale) continue;
      const holder: string = lease.spec?.holderIdentity ?? "";
      const details: Record<string, string> = { lease: name };
      if (holder) details.holder = holder;
      findings.push({
        key: name,
        message: `Lease ${name} is not renewed: no ${name} leads, ${effect}`,
        since: renewed,
        severity: critical.has(name) ? ("critical" as const) : ("warning" as const),
        details,
      });
    }
    return findings;
  },
});
