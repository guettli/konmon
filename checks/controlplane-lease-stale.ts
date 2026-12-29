// Documented in controlplane-lease-stale.md.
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
    staleSeconds: 300,
    leftoverHours: 24,
  },
  check(ns, ctx) {
    const { staleSeconds: limit, leftoverHours } = ctx.params;
    if (limit <= 0 || ns.metadata.name !== "kube-system" || !ctx.has(leases)) return [];
    const findings = [];
    for (const [name, effect] of components) {
      const lease = ctx.get(leases, "kube-system", name);
      if (!lease || lease.metadata.deletionTimestamp) continue;
      const renewed = parseTime(lease.spec?.renewTime) ?? parseTime(lease.spec?.acquireTime);
      if (!renewed) continue;
      const age = ctx.now.getTime() - renewed.getTime();
      const duration = Number(lease.spec?.leaseDurationSeconds) || 0;
      if (age <= Math.max(limit, duration) * 1000) continue;
      const holder: string = lease.spec?.holderIdentity ?? "";
      const details: Record<string, string> = { lease: name };
      if (holder) details.holder = holder;
      const last = holder ? `last holder ${holder}` : "released";
      const leftover = leftoverHours > 0 && age > leftoverHours * 3600 * 1000;
      findings.push({
        key: name,
        message: leftover
          ? `Lease ${name} was not renewed for over ${leftoverHours}h (${last}): if ${name} was turned off or replaced, delete the Lease; else ${effect}`
          : `Lease ${name} was not renewed (${last}): ${name} runs in no replica or cannot reach the API server; ${effect}`,
        since: renewed,
        severity: critical.has(name) && !leftover ? ("critical" as const) : ("warning" as const),
        details,
      });
    }
    return findings;
  },
});
