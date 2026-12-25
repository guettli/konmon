// Documented in pod-multiple-pdbs.md.
//
// Ported from Popeye (github.com/derailed/popeye, Apache-2.0),
// internal/lint/pod.go (code 209).
import { defineCheck, matchesSelector } from "konmon";

export default defineCheck({
  name: "pod-multiple-pdbs",
  match: { resources: ["pods"] },
  reads: ["poddisruptionbudgets.policy"],
  params: {
    node: "",
  },
  check(pod, ctx) {
    if (!ctx.has("poddisruptionbudgets.policy")) return [];
    if (ctx.params.node !== "" && pod.spec?.nodeName !== ctx.params.node) return [];
    // The eviction API checks budgets only for Running Pods (and Unknown):
    // finished and terminating Pods are evicted anyway. Pending Pods stay
    // reported: they block a drain once they run.
    const phase = pod.status?.phase;
    if (phase === "Succeeded" || phase === "Failed" || pod.metadata.deletionTimestamp) return [];
    const names = ctx
      .list("poddisruptionbudgets.policy", { namespace: pod.metadata.namespace })
      // An empty selector selects every Pod of the namespace.
      .filter((pdb) => matchesSelector(pod.metadata.labels, pdb.spec?.selector))
      .map((pdb) => pdb.metadata.name)
      .sort();
    if (names.length < 2) return [];
    return [
      {
        message: `Pod is selected by ${names.length} PodDisruptionBudgets (${names.join(", ")}): it cannot be evicted`,
      },
    ];
  },
});
