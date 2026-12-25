// Documented in helm-release-stuck.md. Helm stores a revision as a Secret
// named sh.helm.release.v1.<release>.v<revision> with the labels owner=helm,
// name, version and status, so the metadata is enough. Releases stored in
// ConfigMaps are not checked: konmon would have to store all ConfigMaps.
import { defineCheck, parseTime, Context, KubeObject } from "konmon";

// What a pending status means, and what helps. Stable texts.
const pending = new Map<string, string>([
  ["pending-install", "the install did not finish (helm was interrupted?); helm uninstall it to install it again"],
  ["pending-upgrade", "the upgrade did not finish (helm was interrupted?); further upgrades fail until helm rollback"],
  [
    "pending-rollback",
    "the rollback did not finish (helm was interrupted?); further upgrades fail until helm rollback",
  ],
  ["uninstalling", "the uninstall did not finish (helm was interrupted?); run helm uninstall again"],
]);

const fluxHelmReleases = "helmreleases.helm.toolkit.fluxcd.io";

function revision(obj: KubeObject): number {
  const v = Number(obj.metadata.labels?.version);
  return Number.isInteger(v) ? v : -1;
}

// Whether a Flux HelmRelease manages the release name in namespace ns.
function managedByFlux(ctx: Context<unknown>, ns: string, release: string): boolean {
  if (!ctx.has(fluxHelmReleases)) return false;
  return ctx.list(fluxHelmReleases).some((hr: KubeObject) => {
    const storage = hr.status?.storageNamespace ?? hr.spec?.storageNamespace ?? hr.metadata.namespace;
    if (storage !== ns) return false;
    const target = hr.spec?.targetNamespace;
    const names = [
      hr.spec?.releaseName,
      ...(hr.status?.history ?? []).map((h: any) => h?.name),
      target ? `${target}-${hr.metadata.name}` : hr.metadata.name,
    ];
    return names.includes(release);
  });
}

export default defineCheck({
  name: "helm-release-stuck",
  match: { resources: ["secrets"] },
  reads: [fluxHelmReleases],
  params: {
    pendingSeconds: 3600,
  },
  check(obj, ctx) {
    const labels = obj.metadata.labels ?? {};
    const release = labels.name;
    if (labels.owner !== "helm" || !release || obj.metadata.deletionTimestamp) return [];
    const status = labels.status ?? "";
    if (status !== "failed" && !pending.has(status)) return [];
    const mine = revision(obj);
    if (mine < 0) return [];
    const ns = obj.metadata.namespace ?? "";
    const newer = ctx
      .list("secrets", { namespace: ns, labels: { owner: "helm", name: release } })
      .some((o) => !o.metadata.deletionTimestamp && revision(o) > mine);
    if (newer || managedByFlux(ctx, ns, release)) return [];
    const details = { release, revision: String(mine) };
    if (status === "failed") {
      // modifiedAt: when helm marked it failed (Unix seconds, the clock of
      // the machine which ran helm).
      const m = labels.modifiedAt;
      const since = m && /^\d+$/.test(m) ? new Date(Number(m) * 1000) : parseTime(obj.metadata.creationTimestamp);
      return [{ message: `Helm release ${release}: revision ${mine} failed`, since, details }];
    }
    // A pending revision is created once and not updated: the cluster's
    // clock says when.
    const since = parseTime(obj.metadata.creationTimestamp);
    const limit = ctx.params.pendingSeconds;
    if (limit <= 0 || !since || ctx.now.getTime() - since.getTime() <= limit * 1000) return [];
    return [
      { message: `Helm release ${release}: revision ${mine} is ${status}: ${pending.get(status)}`, since, details },
    ];
  },
});
