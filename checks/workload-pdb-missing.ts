// Documented in workload-pdb-missing.md.
//
// Ported from Popeye (github.com/derailed/popeye, Apache-2.0),
// internal/lint/pod.go (code 206), checked per workload instead of per Pod.
import { defineCheck, matchesSelector, podLabels } from "konmon";

const hpas = "horizontalpodautoscalers.autoscaling";

export default defineCheck({
  name: "workload-pdb-missing",
  severity: "info",
  enabled: false,
  match: { resources: ["deployments.apps", "statefulsets.apps"] },
  reads: ["poddisruptionbudgets.policy", hpas],
  check(obj, ctx) {
    let replicas: number = obj.spec?.replicas ?? 1;
    if (ctx.has(hpas)) {
      const kind = ctx.resource.resource === "deployments" ? "Deployment" : "StatefulSet";
      const hpa = ctx
        .list(hpas, { namespace: obj.metadata.namespace })
        .find((h) => h.spec?.scaleTargetRef?.kind === kind && h.spec?.scaleTargetRef?.name === obj.metadata.name);
      if (hpa) replicas = hpa.spec?.minReplicas ?? 1;
    }
    if (replicas < 2) return [];
    const labels = podLabels(obj, ctx.resource.resource);
    // policy/v1: an empty selector selects every Pod of the namespace, a
    // missing one none (matchesSelector does both).
    const pdbs = ctx.list("poddisruptionbudgets.policy", { namespace: obj.metadata.namespace });
    if (pdbs.some((b) => matchesSelector(labels, b.spec?.selector))) return [];
    return [
      {
        message: `${replicas} replicas, but no PodDisruptionBudget: a node drain may evict them all at once (if they share a node, or several nodes are drained together)`,
      },
    ];
  },
});
