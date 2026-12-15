// Reports Pod affinity, Pod anti-affinity and topology spread selectors of
// a workload which match no Pod of its namespace. The labels of a Pod are
// written twice, in the pod template and in these selectors, so a typo is
// easy (app: gw-intrn), or a chart renames its labels (app to
// app.kubernetes.io/name) and forgets one selector. Kubernetes accepts it,
// and the selector silently matches nothing: anti-affinity no longer keeps
// the replicas apart, a spread constraint no longer spreads, a required
// affinity keeps the Pods Pending.
//
// A selector counts as matching if it matches a Pod of the namespace or the
// pod template of a workload there (scaled to zero, a CronJob between
// runs), the workload's own template included: anti-affinity against its
// own Pods is the common case. Only selectors of the own namespace are
// checked, without labels which controllers add (pod-template-hash,
// job-name); objects with a controller are checked at the controller (a
// Deployment, not its ReplicaSets). The rules are those of `kubenorm norm`
// (package podselector), which checks rendered manifests before they are
// applied.
import { defineCheck, matchesSelector, podLabels, Context, Finding } from "konmon";

const workloads = [
  "deployments.apps",
  "statefulsets.apps",
  "daemonsets.apps",
  "replicasets.apps",
  "jobs.batch",
  "cronjobs.batch",
  "replicationcontrollers",
];

type Labels = Readonly<Record<string, string>>;

// The distinct label sets of the Pods and pod templates per namespace, for
// one evaluation.
let cacheKey: unknown;
let cache = new Map<string, Labels[]>();

function labelSets(ctx: Context<unknown>, namespace: string): Labels[] {
  if (cacheKey !== ctx.resources()) {
    cacheKey = ctx.resources();
    cache = new Map();
  }
  let sets = cache.get(namespace);
  if (sets) return sets;
  const seen = new Set<string>();
  sets = [];
  const add = (l: Labels) => {
    const k = JSON.stringify(Object.entries(l).sort());
    if (seen.has(k)) return;
    seen.add(k);
    sets!.push(l);
  };
  for (const p of ctx.list("pods", { namespace })) add(podLabels(p, "pods"));
  for (const w of workloads) {
    if (!ctx.has(w)) continue;
    const resource = w.split(".")[0];
    for (const o of ctx.list(w, { namespace })) add(podLabels(o, resource));
  }
  cache.set(namespace, sets);
  return sets;
}

function format(l: Labels): string {
  const parts = Object.keys(l)
    .sort()
    .map((k) => `${k}=${l[k]}`);
  return parts.length === 0 ? "none" : parts.join(",");
}

export default defineCheck({
  name: "affinity-selector-matches-no-pods",
  match: { resources: ["pods", ...workloads] },
  reads: ["pods", ...workloads],
  check(obj, ctx) {
    if ((obj.metadata.ownerReferences ?? []).some((r: { controller?: boolean }) => r.controller)) return [];
    const t = ctx.podSelectors(obj, ctx.resource.resource);
    if (!t || t.selectors.length === 0) return [];
    const sets = labelSets(ctx, obj.metadata.namespace ?? "");
    const findings: Finding[] = [];
    for (const s of t.selectors) {
      if (sets.some((l) => matchesSelector(l, s.labelSelector))) continue;
      findings.push({
        key: s.path,
        message: `${s.path} (${s.selector}) matches no Pod in the namespace, the labels of its Pods are: ${format(t.labels)}`,
        details: { path: s.path, selector: s.selector },
      });
    }
    return findings;
  },
});
