// Reports Pod affinity, Pod anti-affinity and topology spread selectors of
// a workload which match no Pod in the namespaces they select. The labels
// of a Pod are written twice, in the pod template and in these selectors,
// so a typo is easy (app: gw-intrn), or a chart renames its labels (app to
// app.kubernetes.io/name) and forgets one selector. Kubernetes accepts it,
// and the selector silently matches nothing: anti-affinity no longer keeps
// the replicas apart, a spread constraint no longer spreads, a required
// affinity keeps the Pods Pending.
//
// A selector counts as matching if it matches a Pod of a selected namespace
// or the pod template of a workload there (scaled to zero, a CronJob
// between runs), the workload's own template included: anti-affinity
// against its own Pods is the common case. The namespaces are the own one,
// or those of the term's namespaces and namespaceSelector. Selectors with
// labels which controllers add (pod-template-hash, job-name) are not
// checked; objects with a controller are checked at the controller (a
// Deployment, not its ReplicaSets). Argo Rollouts are checked like
// Deployments; the labels of their canary, stable, active and preview
// metadata count. The rules are those of `kubenorm norm` (package
// podselector), which checks rendered manifests before they are applied.
import {
  defineCheck,
  matchesSelector,
  podLabels,
  Context,
  Finding,
  KubeObject,
  LabelSelector,
  PodSelectors,
} from "konmon";

const workloads = [
  "deployments.apps",
  "statefulsets.apps",
  "daemonsets.apps",
  "replicasets.apps",
  "jobs.batch",
  "cronjobs.batch",
  "replicationcontrollers",
  "rollouts.argoproj.io",
];

type Labels = Readonly<Record<string, string>>;
type Selector = PodSelectors["selectors"][number];

// The distinct label sets of the Pods and pod templates per namespace, for
// one evaluation. All namespaces are indexed in one pass; if not all may be
// read (konmon check -n with RBAC for some namespaces), each namespace is
// listed on its own.
let cacheKey: unknown;
let byNamespace: Map<string, Labels[]> | null | undefined;
let perNamespace = new Map<string, Labels[]>();
let namespaceObjects: readonly KubeObject[] | undefined;

function fresh(ctx: Context<unknown>) {
  if (cacheKey === ctx.resources()) return;
  cacheKey = ctx.resources();
  byNamespace = undefined;
  perNamespace = new Map();
  namespaceObjects = undefined;
}

function index(ctx: Context<unknown>, namespace?: string): Map<string, Labels[]> {
  const result = new Map<string, Labels[]>();
  const seen = new Set<string>();
  const add = (ns: string, l: Labels) => {
    const k = ns + "\u0000" + JSON.stringify(Object.entries(l).sort());
    if (seen.has(k)) return;
    seen.add(k);
    let sets = result.get(ns);
    if (!sets) result.set(ns, (sets = []));
    sets.push(l);
  };
  const opts = namespace === undefined ? {} : { namespace };
  for (const p of ctx.list("pods", opts)) add(p.metadata.namespace ?? "", podLabels(p, "pods"));
  for (const w of workloads) {
    if (!ctx.has(w)) continue;
    const resource = w.split(".")[0];
    for (const o of ctx.list(w, opts)) {
      const ns = o.metadata.namespace ?? "";
      if (resource !== "rollouts") {
        add(ns, podLabels(o, resource));
        continue;
      }
      // A Rollout with workloadRef has no template: the Deployment counts.
      for (const l of ctx.podSelectors(o, resource)?.labelSets ?? []) add(ns, l);
    }
  }
  return result;
}

function labelSets(ctx: Context<unknown>, namespace: string): Labels[] {
  fresh(ctx);
  if (byNamespace === undefined) {
    try {
      byNamespace = index(ctx);
    } catch {
      byNamespace = null;
    }
  }
  if (byNamespace) return byNamespace.get(namespace) ?? [];
  let sets = perNamespace.get(namespace);
  if (!sets) {
    sets = index(ctx, namespace).get(namespace) ?? [];
    perNamespace.set(namespace, sets);
  }
  return sets;
}

// The namespaces a selector selects; undefined if they are not known.
function selectedNamespaces(ctx: Context<unknown>, s: Selector): string[] | undefined {
  if (s.namespaceSelector === null) return [...s.namespaces];
  if (!ctx.has("namespaces")) return undefined;
  fresh(ctx);
  namespaceObjects ??= ctx.list("namespaces");
  const names = new Set(s.namespaces);
  for (const n of namespaceObjects) {
    const labels = { ...(n.metadata.labels ?? {}), "kubernetes.io/metadata.name": n.metadata.name };
    if (matchesSelector(labels, s.namespaceSelector)) names.add(n.metadata.name);
  }
  return [...names];
}

function format(l: Labels): string {
  const parts = Object.keys(l)
    .sort()
    .map((k) => `${k}=${l[k]}`);
  return parts.length === 0 ? "none" : parts.join(",");
}

function formatSelector(s: LabelSelector): string {
  const parts = Object.keys(s.matchLabels ?? {})
    .sort()
    .map((k) => `${k}=${s.matchLabels![k]}`);
  for (const e of s.matchExpressions ?? []) {
    const values = (e.values ?? []).join(",");
    if (e.operator === "In" || e.operator === "NotIn") parts.push(`${e.key} ${e.operator.toLowerCase()} (${values})`);
    else parts.push(e.operator === "Exists" ? e.key : `!${e.key}`);
  }
  return parts.length === 0 ? "all" : parts.join(",");
}

// Where the selector looks, in words; stable while namespaces come and go.
function where(s: Selector): string {
  if (s.ownNamespaceOnly) return "in the namespace";
  const parts: string[] = [];
  if (s.namespaces.length > 0) parts.push(`in the namespaces ${[...s.namespaces].sort().join(", ")}`);
  if (s.namespaceSelector !== null)
    parts.push(`in the namespaces with the labels ${formatSelector(s.namespaceSelector)}`);
  return parts.join(" or ");
}

// Whether the selector matches a Pod or pod template; undefined if that is
// not known: a selected namespace is not looked into, or may not be read.
function matches(ctx: Context<unknown>, s: Selector, namespace: string): boolean | undefined {
  if (s.ownNamespaceOnly) return labelSets(ctx, namespace).some((l) => matchesSelector(l, s.labelSelector));
  try {
    const namespaces = selectedNamespaces(ctx, s);
    if (!namespaces) return undefined;
    let known = true;
    for (const ns of namespaces) {
      if (!ctx.coversNamespace(ns)) {
        known = false;
        continue;
      }
      if (labelSets(ctx, ns).some((l) => matchesSelector(l, s.labelSelector))) return true;
    }
    return known ? false : undefined;
  } catch {
    // Another namespace may not be read: the other selectors are checked.
    return undefined;
  }
}

export default defineCheck({
  name: "affinity-selector-matches-no-pods",
  match: { resources: ["pods", ...workloads] },
  reads: ["pods", "namespaces", ...workloads],
  check(obj, ctx) {
    if ((obj.metadata.ownerReferences ?? []).some((r: { controller?: boolean }) => r.controller)) return [];
    const t = ctx.podSelectors(obj, ctx.resource.resource);
    if (!t || t.selectors.length === 0) return [];
    const findings: Finding[] = [];
    const namespace = obj.metadata.namespace ?? "";
    for (const s of t.selectors) {
      if (matches(ctx, s, namespace) !== false) continue;
      const hint = s.ownNamespaceOnly ? `, the labels of its Pods are: ${format(t.labels)}` : "";
      findings.push({
        key: s.path,
        message: `${s.path} (${s.selector}) matches no Pod ${where(s)}${hint}`,
        details: { path: s.path, selector: s.selector },
      });
    }
    return findings;
  },
});
