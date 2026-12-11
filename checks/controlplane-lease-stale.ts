// Reports control-plane components whose leader-election Lease in
// kube-system is not renewed: critical for kube-controller-manager and
// kube-scheduler, warning for the cloud controller manager and for Leases
// left behind (not renewed for leftoverHours).
//
// The leader renews its Lease every few seconds. One which was not renewed
// for staleSeconds (at least its leaseDurationSeconds) means the component
// runs in no replica, hangs, or cannot reach the API server. The cluster
// seems fine for a while, but nothing is reconciled: without the controller
// manager no Pod of a Deployment, Job or DaemonSet is created or replaced
// and nothing is garbage collected; without the scheduler new Pods stay
// Pending.
//
// A component which was turned off for good (--leader-elect=false, k3s
// --disable-cloud-controller, another cloud controller manager) leaves its
// Lease behind: after leftoverHours the finding is a warning which says to
// delete it. Clusters whose control plane is hidden (managed Kubernetes)
// may have no such Leases; then nothing is reported. Not covered: Leases
// outside kube-system (OpenShift's scheduler), and a component which
// crashes and restarts within staleSeconds (it renews again).
//
// renewTime is set by the leader's clock, and compared with konmon's: keep
// staleSeconds well above the clock skew. If konmon's own watch of the
// Leases fails, the findings stay as they are. The finding is on the
// Namespace kube-system (one per Lease), so it is not shown with
// -n kube-system.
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
    // A Lease not renewed for this long is probably left behind: warning.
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
