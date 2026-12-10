// Reports Helm releases whose newest revision is stuck or failed:
//
//   - pending-install, pending-upgrade or pending-rollback for longer than
//     pendingSeconds: helm was killed (or its Pod, e.g. of a CI job) while
//     it worked; every further helm upgrade fails with "another operation
//     (install/upgrade/rollback) is in progress" until the revision is
//     rolled back or deleted.
//   - uninstalling for longer than pendingSeconds.
//   - failed: the last install, upgrade or rollback failed; the cluster may
//     run a mix of the old and the new revision.
//
// Helm stores a revision as a Secret named
// sh.helm.release.v1.<release>.v<revision> with the labels owner=helm,
// name, version and status, so the metadata is enough. Releases stored in
// ConfigMaps (HELM_DRIVER=configmap) are not checked: konmon would have to
// store all ConfigMaps. Only the newest revision of a release is checked: an old failed
// revision which a later upgrade fixed is history. A HelmRelease of Flux or
// a HelmChart of k3s which fails is also reported by the conditions check.
import { defineCheck, parseTime, KubeObject } from "konmon";

const pending = new Set(["pending-install", "pending-upgrade", "pending-rollback", "uninstalling"]);

function revision(obj: KubeObject): number {
  const v = Number(obj.metadata.labels?.version);
  return Number.isInteger(v) ? v : -1;
}

// When Helm wrote the revision: the labels modifiedAt and createdAt are
// Unix seconds (Helm 3); else when the object was created.
function written(obj: KubeObject): Date | undefined {
  const labels = obj.metadata.labels ?? {};
  for (const key of ["modifiedAt", "createdAt"]) {
    const s = labels[key];
    if (s && /^\d+$/.test(s)) return new Date(Number(s) * 1000);
  }
  return parseTime(obj.metadata.creationTimestamp);
}

export default defineCheck({
  name: "helm-release-stuck",
  match: { resources: ["secrets"] },
  params: {
    // Report a pending revision after this long. Helm's default --timeout
    // is 5 minutes. 0 disables pending revisions.
    pendingSeconds: 900,
  },
  check(obj, ctx) {
    const labels = obj.metadata.labels ?? {};
    if (labels.owner !== "helm" || !labels.name || obj.metadata.deletionTimestamp) return [];
    const status = labels.status ?? "";
    if (status !== "failed" && !pending.has(status)) return [];
    const mine = revision(obj);
    if (mine < 0) return [];
    const newer = ctx
      .list("secrets", { namespace: obj.metadata.namespace, labels: { owner: "helm", name: labels.name } })
      .some((o) => !o.metadata.deletionTimestamp && revision(o) > mine);
    if (newer) return [];
    const since = written(obj);
    const release = labels.name;
    if (status === "failed") {
      return [
        {
          message: `Helm release ${release}: revision ${mine} failed`,
          since,
          details: { release, revision: String(mine) },
        },
      ];
    }
    const limit = ctx.params.pendingSeconds;
    if (limit <= 0 || !since || ctx.now.getTime() - since.getTime() <= limit * 1000) return [];
    return [
      {
        message: `Helm release ${release}: revision ${mine} is ${status}; helm was interrupted? Further upgrades fail until it is rolled back`,
        since,
        details: { release, revision: String(mine) },
      },
    ];
  },
});
