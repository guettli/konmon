// Reports Nodes whose loss (a drain, an upgrade, a failure) leaves Pods
// unscheduled: konmon takes the Node away, places its Pods on the other
// Nodes like the scheduler would, and names the Pods which fit nowhere and
// why. Every Node is tried, not only the largest: the worst one to lose is
// often the one with the most requests or the only one some Pods may run on.
//
// The Pods which move are those a controller recreates: not DaemonSet Pods,
// mirror (static) Pods, finished Pods, Pods being deleted, nor Pods without
// a controller (pod-unmanaged reports them; drain deletes them for good).
// They are placed one by one, the largest memory request first, on the
// first candidate Node in the order of their room before (most free share
// of CPU and memory first), as one at a time is what counts: a Pod which
// requests 4 CPUs does not fit if no single Node has 4 free, however much
// is free in total. Pods which fit nowhere are tried again while others
// could be placed (Pod affinity to a Pod placed later). Pods being deleted
// do not count: they are gone soon. A Node is a candidate if the scheduler
// would take the Pod there:
//
//   - it is Ready, not cordoned, the Pod tolerates its NoSchedule and
//     NoExecute taints and matches its nodeSelector and required node
//     affinity;
//   - the node affinity of its bound PersistentVolumes (a local PV, a
//     local-path volume, a disk of one zone) allows the Node;
//   - required Pod anti-affinity (both ways) and Pod affinity hold;
//   - topology spread constraints with whenUnsatisfiable DoNotSchedule hold.
//     The lost Node keeps counting as a domain with no Pods unless the
//     constraint has nodeTaintsPolicy Honor: a drained Node is cordoned, a
//     failed one tainted, and with the default (Ignore) the scheduler
//     counts it, so maxSkew 1 per hostname blocks the moved Pod;
//   - the requests (CPU, memory, extended resources, ephemeral storage) fit
//     into what other Pods leave unrequested, and a Pod slot is free
//     (allocatable pods).
//
// Not considered: host ports, preemption (priorities), the scoring of the
// scheduler, volume limits per Node, and Pending Pods which compete for the
// room. A finding is a likely outcome, not a sure one.
//
// With a cluster autoscaler (a Pod named cluster-autoscaler*, or Karpenter's
// NodePools) what a new Node fixes is not reported: a lack of CPU, memory
// or Pod slots, anti-affinity and topology spread per hostname. Nodes which are not Ready are not reported (other checks report
// their Pods), nor is a cluster without another Node for workloads (Ready,
// not cordoned, without NoSchedule and NoExecute taints): with one such
// Node its loss stops everything, by design. With the param node (as
// drain-check sets it) that Node is checked in any case.
//
// Ad hoc, before draining a node (or use konmon drain-check NODE):
//
//   konmon check node-loss-capacity --check-param node-loss-capacity.node=NODE
import {
  defineCheck,
  matchesNodeAffinity,
  matchesNodeSelectorTerms,
  matchesSelector,
  parseQuantity,
  podRequests,
  schedulableOn,
  toleratesTaint,
  KubeObject,
  LabelSelector,
} from "konmon";

type Amounts = Record<string, number>;

const nodepools = "nodepools.karpenter.sh";
const hostname = "kubernetes.io/hostname";

interface Term {
  labelSelector?: LabelSelector;
  namespaces?: string[];
  namespaceSelector?: LabelSelector;
  topologyKey: string;
}

interface AntiEntry {
  pod: KubeObject;
  term: Term;
}

interface State {
  nodes: KubeObject[];
  byName: Map<string, KubeObject>;
  // Active Pods (not finished, not being deleted) by Node and by namespace.
  podsOn: Map<string, KubeObject[]>;
  byNs: Map<string, KubeObject[]>;
  requests: Map<KubeObject, Amounts>;
  // Allocatable minus the requests of the Pods; "pods": free Pod slots.
  baseFree: Map<string, Amounts>;
  alloc: Map<string, Amounts>;
  nsLabels: Map<string, Readonly<Record<string, string>>>;
  autoscaler: boolean;
  // Pods by namespace and label (labelKey(ns, k, v)).
  byLabel: Map<string, KubeObject[]>;
  // The required anti-affinity terms of Pods, for the symmetric rule: by a
  // namespace and label they select (labelKey); other: with a
  // namespaceSelector or without matchLabels.
  antiByLabel: Map<string, AntiEntry[]>;
  antiOther: AntiEntry[];
  // Caches by the scheduling fields of a pod spec: the Nodes it may run
  // on (schedulableOn), and the Nodes which count for topology spread.
  schedulable: Map<string, Set<KubeObject>>;
  spreadNodes: Map<string, KubeObject[]>;
}

function labelKey(ns: string, k: string, v: string): string {
  return `${ns}\u0000${k}=${v}`;
}

// Where to file an anti-affinity term: the keys of the Pods it may select,
// or null if it is to be checked for every Pod.
function antiKeys(owner: KubeObject, term: Term): string[] | null {
  const ml = term.labelSelector?.matchLabels ?? {};
  const k = Object.keys(ml)[0];
  if (term.namespaceSelector != null || k === undefined) return null;
  return scopeNamespaces(owner, term).map((ns) => labelKey(ns, k, ml[k]));
}

function fileAnti(byLabel: Map<string, AntiEntry[]>, other: AntiEntry[], e: AntiEntry) {
  const keys = antiKeys(e.pod, e.term);
  if (keys === null) other.push(e);
  else for (const key of keys) push(byLabel, key, e);
}

// The state of the cluster, computed once per evaluation
// (ctx.resources() is the same array for all calls of one evaluation).
let cache: { key: unknown; state: State } | undefined;

function push<K, V>(m: Map<K, V[]>, k: K, v: V) {
  const list = m.get(k);
  if (list) list.push(v);
  else m.set(k, [v]);
}

function state(ctx: any): State {
  const key = ctx.resources();
  if (cache && cache.key === key) return cache.state;
  const nodes = ctx.list("nodes") as KubeObject[];
  const byName = new Map(nodes.map((n) => [n.metadata.name, n]));
  const podsOn = new Map<string, KubeObject[]>();
  const byNs = new Map<string, KubeObject[]>();
  const reqs = new Map<KubeObject, Amounts>();
  const byLabel = new Map<string, KubeObject[]>();
  const antiByLabel = new Map<string, AntiEntry[]>();
  const antiOther: AntiEntry[] = [];
  // Karpenter: its NodePools exist.
  let autoscaler = ctx.has(nodepools);
  for (const p of ctx.list("pods") as KubeObject[]) {
    const labels = p.metadata.labels ?? {};
    if (
      p.metadata.name.startsWith("cluster-autoscaler") ||
      labels["app.kubernetes.io/name"] === "cluster-autoscaler" ||
      labels["app"] === "cluster-autoscaler"
    ) {
      autoscaler = true;
    }
    const node = p.spec?.nodeName;
    if (!node || !active(p) || !byName.has(node)) continue;
    push(podsOn, node, p);
    const ns = p.metadata.namespace ?? "";
    push(byNs, ns, p);
    for (const [k, v] of Object.entries(labels)) push(byLabel, labelKey(ns, k, v), p);
    reqs.set(p, requests(p.spec));
    for (const term of antiTerms(p)) fileAnti(antiByLabel, antiOther, { pod: p, term });
  }
  const alloc = new Map<string, Amounts>();
  const baseFree = new Map<string, Amounts>();
  for (const n of nodes) {
    const a: Amounts = {};
    for (const [k, v] of Object.entries(n.status?.allocatable ?? {})) a[k] = parseQuantity(v) ?? 0;
    const free: Amounts = { ...a };
    const list = podsOn.get(n.metadata.name) ?? [];
    for (const p of list) for (const [k, v] of Object.entries(reqs.get(p)!)) free[k] = (free[k] ?? 0) - v;
    if (free.pods !== undefined) free.pods -= list.length;
    alloc.set(n.metadata.name, a);
    baseFree.set(n.metadata.name, free);
  }
  const nsLabels = new Map<string, Readonly<Record<string, string>>>();
  if (ctx.has("namespaces")) {
    for (const ns of ctx.list("namespaces") as KubeObject[]) nsLabels.set(ns.metadata.name, ns.metadata.labels ?? {});
  }
  const st: State = {
    nodes,
    byName,
    podsOn,
    byNs,
    requests: reqs,
    baseFree,
    alloc,
    nsLabels,
    autoscaler,
    byLabel,
    antiByLabel,
    antiOther,
    schedulable: new Map(),
    spreadNodes: new Map(),
  };
  cache = { key, state: st };
  return st;
}

function active(p: KubeObject): boolean {
  const phase = p.status?.phase;
  return phase !== "Succeeded" && phase !== "Failed" && !p.metadata.deletionTimestamp;
}

function ready(node: KubeObject): boolean {
  return (node.status?.conditions ?? []).some((c: any) => c.type === "Ready" && c.status === "True");
}

// Whether a Pod of the lost Node comes back elsewhere: a controller other
// than a DaemonSet recreates it.
function moves(p: KubeObject): boolean {
  if (p.metadata.annotations?.["kubernetes.io/config.mirror"] !== undefined) return false;
  const owner = (p.metadata.ownerReferences ?? []).find((o) => o.controller);
  return owner !== undefined && owner.kind !== "DaemonSet" && owner.kind !== "Node";
}

// The requests of a pod spec by resource name, like the scheduler counts
// them: CPU and memory by podRequests, the others alike (the larger of the
// containers plus sidecars and of each init container; plus the overhead).
function requests(spec: any): Amounts {
  const r = podRequests(spec);
  const out: Amounts = { cpu: r.cpu, memory: r.memory };
  const names = new Set<string>();
  for (const c of [...(spec?.initContainers ?? []), ...(spec?.containers ?? [])]) {
    for (const k of Object.keys({ ...c.resources?.requests, ...c.resources?.limits })) names.add(k);
  }
  for (const k of Object.keys(spec?.overhead ?? {})) names.add(k);
  names.delete("cpu");
  names.delete("memory");
  const one = (c: any, k: string) =>
    parseQuantity(c.resources?.requests?.[k]) ?? parseQuantity(c.resources?.limits?.[k]) ?? 0;
  for (const k of names) {
    let app = 0;
    let sidecars = 0;
    let init = 0;
    for (const c of spec?.initContainers ?? []) {
      if (c.restartPolicy === "Always") sidecars += one(c, k);
      else init = Math.max(init, one(c, k) + sidecars);
    }
    for (const c of spec?.containers ?? []) app += one(c, k);
    const v = Math.max(app + sidecars, init) + (parseQuantity(spec?.overhead?.[k]) ?? 0);
    if (v > 0) out[k] = v;
  }
  return out;
}

function fmt(r: string, v: number): string {
  if (r === "cpu") return v >= 1 ? `${Number(v.toFixed(2))} CPU` : `${Math.round(v * 1000)}m CPU`;
  if (r === "memory" || r === "ephemeral-storage" || r.startsWith("hugepages-")) {
    const name = r === "memory" ? "memory" : r;
    if (Math.abs(v) >= 2 ** 30) return `${(v / 2 ** 30).toFixed(1)} GiB ${name}`;
    return `${(v / 2 ** 20).toFixed(0)} MiB ${name}`;
  }
  return `${Number(v.toFixed(2))} ${r}`;
}

function antiTerms(p: KubeObject): Term[] {
  return p.spec?.affinity?.podAntiAffinity?.requiredDuringSchedulingIgnoredDuringExecution ?? [];
}

function affinityTerms(p: KubeObject): Term[] {
  return p.spec?.affinity?.podAffinity?.requiredDuringSchedulingIgnoredDuringExecution ?? [];
}

// The namespaces a term without namespaceSelector selects Pods in.
function scopeNamespaces(owner: KubeObject, term: Term): string[] {
  return (term.namespaces ?? []).length > 0 ? term.namespaces! : [owner.metadata.namespace ?? ""];
}

function inScope(s: State, owner: KubeObject, term: Term, ns: string): boolean {
  if (term.namespaceSelector != null) {
    return (term.namespaces ?? []).includes(ns) || matchesSelector(s.nsLabels.get(ns) ?? {}, term.namespaceSelector);
  }
  return scopeNamespaces(owner, term).includes(ns);
}

// Whether a term of owner (a Pod) selects the Pod other.
function termSelects(s: State, owner: KubeObject, term: Term, other: KubeObject): boolean {
  return (
    inScope(s, owner, term, other.metadata.namespace ?? "") &&
    matchesSelector(other.metadata.labels, term.labelSelector)
  );
}

// The simulated cluster after the loss of a Node.
class Sim {
  free = new Map<string, Amounts>();
  // Placed Pods, by namespace, and their Nodes.
  placedByNs = new Map<string, KubeObject[]>();
  where = new Map<KubeObject, string>();
  placedAntiByLabel = new Map<string, AntiEntry[]>();
  placedAntiOther: AntiEntry[] = [];

  // The other Nodes, the one with the most room first (like the
  // LeastAllocated score of the scheduler, at the start).
  order: KubeObject[];

  constructor(
    readonly s: State,
    readonly lost: string,
  ) {
    for (const [n, f] of s.baseFree) if (n !== lost) this.free.set(n, { ...f });
    const rooms = new Map(
      s.nodes.map((n) => [n, room(s.baseFree.get(n.metadata.name)!, s.alloc.get(n.metadata.name)!)]),
    );
    this.order = s.nodes
      .filter((n) => n.metadata.name !== lost)
      .sort((a, b) => rooms.get(b)! - rooms.get(a)! || a.metadata.name.localeCompare(b.metadata.name));
  }

  nodeOf(p: KubeObject): string | undefined {
    const n = this.where.get(p) ?? p.spec?.nodeName;
    return n === this.lost ? undefined : n;
  }

  // Calls fn for each Pod in the namespace after the loss, with its Node.
  eachInNs(ns: string, fn: (p: KubeObject, node: string) => void) {
    for (const p of this.s.byNs.get(ns) ?? []) {
      if (p.spec.nodeName !== this.lost) fn(p, p.spec.nodeName);
    }
    for (const p of this.placedByNs.get(ns) ?? []) fn(p, this.where.get(p)!);
  }

  // Calls fn for each Pod in the namespace which matches selector, after
  // the loss, with its Node. Uses the label index if it can.
  eachMatching(ns: string, selector: LabelSelector | undefined, fn: (p: KubeObject, node: string) => void) {
    const ml = selector?.matchLabels ?? {};
    const k = Object.keys(ml)[0];
    if (k === undefined) {
      this.eachInNs(ns, (p, node) => {
        if (matchesSelector(p.metadata.labels, selector)) fn(p, node);
      });
      return;
    }
    for (const p of this.s.byLabel.get(labelKey(ns, k, ml[k])) ?? []) {
      if (p.spec.nodeName !== this.lost && matchesSelector(p.metadata.labels, selector)) fn(p, p.spec.nodeName);
    }
    for (const p of this.placedByNs.get(ns) ?? []) {
      if (matchesSelector(p.metadata.labels, selector)) fn(p, this.where.get(p)!);
    }
  }

  // The namespaces a term of owner selects Pods in.
  namespaces(owner: KubeObject, term: Term): string[] {
    if (term.namespaceSelector == null) return scopeNamespaces(owner, term);
    const all = new Set([...this.s.byNs.keys(), ...this.placedByNs.keys()]);
    return [...all].filter((ns) => inScope(this.s, owner, term, ns));
  }

  // The topology domains (values of term.topologyKey) with a Pod the term
  // of owner selects.
  domains(owner: KubeObject, term: Term): Set<string> {
    const out = new Set<string>();
    if (term.labelSelector == null) return out;
    for (const ns of this.namespaces(owner, term)) {
      this.eachMatching(ns, term.labelSelector, (_p, node) => {
        const d = this.s.byName.get(node)?.metadata.labels?.[term.topologyKey];
        if (d !== undefined) out.add(d);
      });
    }
    return out;
  }

  place(pod: KubeObject, node: string, need: Amounts) {
    const free = this.free.get(node)!;
    for (const [k, v] of Object.entries(need)) free[k] = (free[k] ?? 0) - v;
    if (free.pods !== undefined) free.pods -= 1;
    this.where.set(pod, node);
    push(this.placedByNs, pod.metadata.namespace ?? "", pod);
    for (const term of antiTerms(pod)) fileAnti(this.placedAntiByLabel, this.placedAntiOther, { pod, term });
  }
}

// The domains (by topologyKey) a Pod may not go to because of required
// anti-affinity: its own terms, and the terms of other Pods which select it.
function antiBlocked(sim: Sim, pod: KubeObject): Map<string, Set<string>> {
  const s = sim.s;
  const blocked = new Map<string, Set<string>>();
  const add = (key: string, d: string) => {
    const set = blocked.get(key) ?? new Set<string>();
    set.add(d);
    blocked.set(key, set);
  };
  for (const t of antiTerms(pod)) for (const d of sim.domains(pod, t)) add(t.topologyKey, d);
  const ns = pod.metadata.namespace ?? "";
  const entries = [...s.antiOther, ...sim.placedAntiOther];
  for (const [k, v] of Object.entries(pod.metadata.labels ?? {})) {
    const key = labelKey(ns, k, v);
    entries.push(...(s.antiByLabel.get(key) ?? []), ...(sim.placedAntiByLabel.get(key) ?? []));
  }
  for (const { pod: o, term } of entries) {
    const node = sim.nodeOf(o);
    if (node === undefined) continue;
    const d = s.byName.get(node)?.metadata.labels?.[term.topologyKey];
    if (d !== undefined && termSelects(s, o, term, pod)) add(term.topologyKey, d);
  }
  return blocked;
}

// The domains per term of the required Pod affinity; null: the Pod may go
// anywhere (no Pod matches all terms, but the Pod itself does: the first
// Pod of a group).
function affinityDomains(sim: Sim, pod: KubeObject): { key: string; domains: Set<string> }[] | null {
  const terms = affinityTerms(pod);
  if (terms.length === 0) return [];
  const list = terms.map((t) => ({ key: t.topologyKey, domains: sim.domains(pod, t) }));
  if (terms.every((t) => termSelects(sim.s, pod, t, pod))) {
    let any = false;
    for (const ns of sim.namespaces(pod, terms[0])) {
      sim.eachMatching(ns, terms[0].labelSelector, (p) => {
        if (!any && terms.every((t) => termSelects(sim.s, pod, t, p))) any = true;
      });
    }
    if (!any) return null;
  }
  return list;
}

interface Spread {
  key: string;
  maxSkew: number;
  // Matching Pods by domain of the eligible Nodes.
  counts: Map<string, number>;
  min: number;
  // 1 if the Pod matches its own selector.
  self: number;
}

// The topology spread constraints (DoNotSchedule) of pod, with the
// matching Pods per domain after the loss.
function spreads(sim: Sim, pod: KubeObject): Spread[] {
  const s = sim.s;
  const constraints = (pod.spec?.topologySpreadConstraints ?? []).filter(
    (c: any) => c.whenUnsatisfiable === "DoNotSchedule" && c.labelSelector != null,
  );
  // Only Nodes with all topology keys count, like the scheduler.
  const keys: string[] = constraints.map((c: any) => c.topologyKey);
  const out: Spread[] = [];
  for (const c of constraints) {
    const key: string = c.topologyKey;
    const matchLabels: Record<string, string> = { ...c.labelSelector.matchLabels };
    for (const k of c.matchLabelKeys ?? []) {
      const v = pod.metadata.labels?.[k];
      if (v !== undefined) matchLabels[k] = v;
    }
    const selector: LabelSelector = { matchLabels, matchExpressions: c.labelSelector.matchExpressions ?? [] };
    const perNode = new Map<string, number>();
    sim.eachMatching(pod.metadata.namespace ?? "", selector, (_p, node) => {
      perNode.set(node, (perNode.get(node) ?? 0) + 1);
    });
    const counts = new Map<string, number>();
    const honorTaints = c.nodeTaintsPolicy === "Honor";
    for (const n of spreadNodes(s, pod, keys, (c.nodeAffinityPolicy ?? "Honor") === "Honor", honorTaints)) {
      // The lost Node is cordoned (drain) or tainted (failure).
      if (honorTaints && n.metadata.name === sim.lost && !toleratesTaint(pod.spec, unschedulableTaint)) continue;
      const labels = n.metadata.labels!;
      const d = labels[key];
      counts.set(d, (counts.get(d) ?? 0) + (perNode.get(n.metadata.name) ?? 0));
    }
    let min = counts.size > 0 ? Math.min(...counts.values()) : 0;
    if (c.minDomains !== undefined && counts.size < c.minDomains) min = 0;
    const self = matchesSelector(pod.metadata.labels, selector) ? 1 : 0;
    out.push({ key, maxSkew: c.maxSkew ?? 1, counts, min, self });
  }
  return out;
}

const unschedulableTaint = { key: "node.kubernetes.io/unschedulable", effect: "NoSchedule" };

// The Nodes which count for the topology spread of a Pod: with all keys,
// matching its node affinity (nodeAffinityPolicy Honor) and with tolerated
// taints (nodeTaintsPolicy Honor).
function spreadNodes(s: State, pod: KubeObject, keys: string[], honorAffinity: boolean, honorTaints: boolean) {
  const spec = pod.spec ?? {};
  const sig = JSON.stringify([
    keys,
    honorAffinity ? [spec.nodeSelector, spec.affinity?.nodeAffinity] : null,
    honorTaints ? spec.tolerations : null,
  ]);
  let nodes = s.spreadNodes.get(sig);
  if (nodes) return nodes;
  nodes = s.nodes.filter((n) => {
    const labels = n.metadata.labels ?? {};
    if (!keys.every((k) => labels[k] !== undefined)) return false;
    if (honorAffinity && !matchesNodeAffinity(spec, n)) return false;
    if (!honorTaints) return true;
    return !(n.spec?.taints ?? []).some(
      (t: any) => (t.effect === "NoSchedule" || t.effect === "NoExecute") && !toleratesTaint(spec, t),
    );
  });
  s.spreadNodes.set(sig, nodes);
  return nodes;
}

// The Nodes a Pod may run on by schedulableOn.
function schedulableNodes(s: State, pod: KubeObject): Set<KubeObject> {
  const spec = pod.spec ?? {};
  const sig = JSON.stringify([spec.nodeSelector, spec.affinity?.nodeAffinity, spec.tolerations]);
  let nodes = s.schedulable.get(sig);
  if (nodes) return nodes;
  nodes = new Set(s.nodes.filter((n) => schedulableOn(spec, n)));
  s.schedulable.set(sig, nodes);
  return nodes;
}

// The topologyKey of the first spread constraint a placement on node
// breaks, or undefined.
function spreadBroken(s: State, list: Spread[], node: string): string | undefined {
  for (const c of list) {
    const domain = s.byName.get(node)?.metadata.labels?.[c.key];
    if (domain === undefined) return c.key;
    if (!c.counts.has(domain)) continue;
    if ((c.counts.get(domain) ?? 0) + c.self - c.min > c.maxSkew) return c.key;
  }
  return undefined;
}

// The node affinity of the bound PersistentVolumes of pod: per claim name,
// the NodeSelectorTerms.
function volumeTerms(ctx: any, pod: KubeObject): { claim: string; terms: any[] }[] {
  const out: { claim: string; terms: any[] }[] = [];
  for (const v of pod.spec?.volumes ?? []) {
    const claim = v.persistentVolumeClaim?.claimName;
    if (!claim) continue;
    const pvc = ctx.get("persistentvolumeclaims", pod.metadata.namespace, claim);
    const pvName = pvc?.spec?.volumeName;
    if (!pvName) continue;
    const pv = ctx.get("persistentvolumes", null, pvName);
    const terms = pv?.spec?.nodeAffinity?.required?.nodeSelectorTerms;
    if (Array.isArray(terms) && terms.length > 0) out.push({ claim, terms });
  }
  return out;
}

interface Result {
  pod: KubeObject;
  reason: string;
  // A new Node would fix it (a lack of CPU, memory or Pod slots, or
  // anti-affinity or spread per hostname): a cluster autoscaler adds one.
  newNode: boolean;
}

function room(free: Amounts, alloc: Amounts): number {
  // The smaller free share of CPU and memory, like LeastAllocated.
  const share = (r: string) => (alloc[r] > 0 ? free[r] / alloc[r] : 0);
  return Math.min(share("cpu"), share("memory"));
}

// Tries to place pod; returns why it fits nowhere, or undefined if placed.
function tryPlace(ctx: any, sim: Sim, lost: KubeObject, pod: KubeObject): Result | undefined {
  const s = sim.s;
  const need = s.requests.get(pod)!;
  const vols = volumeTerms(ctx, pod);
  const blocked = antiBlocked(sim, pod);
  const affinity = affinityDomains(sim, pod) ?? [];
  const spread = spreads(sim, pod);
  // One pass over the Nodes: stage is how far the best Node got through
  // the constraints, like the filters of the scheduler one after another.
  // The first Node which takes the Pod wins.
  const wanted = Object.keys(need).filter((r) => need[r] > 0);
  const schedulable = schedulableNodes(s, pod);
  let stage = 0;
  let claim: string | undefined;
  let spreadKey: string | undefined;
  const cands: KubeObject[] = [];
  for (const n of sim.order) {
    if (!schedulable.has(n)) continue;
    if (stage < 1) stage = 1;
    if (vols.length > 0) {
      const bad = vols.find((v) => !matchesNodeSelectorTerms(n, v.terms));
      if (bad) {
        claim ??= bad.claim;
        continue;
      }
    }
    if (stage < 2) stage = 2;
    const labels = n.metadata.labels ?? {};
    let ok = true;
    for (const [key, set] of blocked) if (labels[key] !== undefined && set.has(labels[key])) ok = false;
    if (!ok) continue;
    if (stage < 3) stage = 3;
    if (!affinity.every((a) => labels[a.key] !== undefined && a.domains.has(labels[a.key]))) continue;
    if (stage < 4) stage = 4;
    if (spread.length > 0) {
      const k = spreadBroken(s, spread, n.metadata.name);
      if (k !== undefined) {
        if (stage === 4) spreadKey ??= k;
        continue;
      }
    }
    const f = sim.free.get(n.metadata.name)!;
    if ((f.pods ?? 1) >= 1 && wanted.every((r) => (f[r] ?? 0) >= need[r] - 1e-9)) {
      sim.place(pod, n.metadata.name, need);
      return undefined;
    }
    cands.push(n);
  }
  if (cands.length === 0) {
    switch (stage) {
      case 0:
        return { pod, reason: "no other Node matches its nodeSelector, node affinity and tolerations", newNode: false };
      case 1: {
        const onLost = vols.find((v) => v.claim === claim && matchesNodeSelectorTerms(lost, v.terms));
        const pinned = onLost ? " (bound to this Node)" : "";
        return {
          pod,
          reason: `the PersistentVolume of its claim ${claim}${pinned} allows no other Node`,
          newNode: false,
        };
      }
      case 2:
        return {
          pod,
          reason: "required Pod anti-affinity rules out every other Node",
          newNode: [...blocked.keys()].every((k) => k === hostname),
        };
      case 3:
        return { pod, reason: "required Pod affinity rules out every other Node", newNode: false };
      default:
        return {
          pod,
          reason: `its topology spread constraint (${spreadKey}, DoNotSchedule) rules out every other Node`,
          newNode: spreadKey === hostname,
        };
    }
  }
  const free = (n: KubeObject) => sim.free.get(n.metadata.name)!;
  const fits = (n: KubeObject, r: string) => (free(n)[r] ?? 0) >= need[r] - 1e-9;
  const short = wanted.filter((r) => !cands.some((n) => fits(n, r)));
  let reason: string;
  if (short.length > 0) {
    reason = short
      .map((r) => {
        const most = Math.max(...cands.map((n) => free(n)[r] ?? 0), 0);
        return `needs ${fmt(r, need[r])}, at most ${fmt(r, most)} free on a Node it may run on`;
      })
      .join("; ");
  } else if (!cands.some((n) => (free(n).pods ?? 1) >= 1)) {
    reason = "no Node it may run on has a free Pod slot (allocatable pods)";
  } else {
    reason = `no Node it may run on has room for all of ${wanted.map((r) => fmt(r, need[r])).join(", ")}`;
  }
  return { pod, reason, newNode: short.every((r) => r === "cpu" || r === "memory") };
}

function simulate(ctx: any, s: State, lost: KubeObject): Result[] {
  const sim = new Sim(s, lost.metadata.name);
  let pending = (s.podsOn.get(lost.metadata.name) ?? []).filter(moves);
  const need = (p: KubeObject) => s.requests.get(p)!;
  pending.sort(
    (a, b) =>
      need(b).memory - need(a).memory ||
      need(b).cpu - need(a).cpu ||
      `${a.metadata.namespace}/${a.metadata.name}`.localeCompare(`${b.metadata.namespace}/${b.metadata.name}`),
  );
  // Again and again while Pods are placed: the scheduler retries a Pod
  // whose affinity a Pod placed later satisfies.
  let results: Result[] = [];
  for (;;) {
    results = [];
    for (const pod of pending) {
      const r = tryPlace(ctx, sim, lost, pod);
      if (r) results.push(r);
    }
    if (results.length === 0 || results.length === pending.length) break;
    pending = results.map((r) => r.pod);
  }
  return results;
}

export default defineCheck({
  name: "node-loss-capacity",
  match: { resources: ["nodes"] },
  reads: ["pods", "persistentvolumeclaims", "persistentvolumes", "namespaces", nodepools],
  // The simulation is expensive on large clusters, and capacity changes
  // slowly: konmon run runs it every 10 minutes, not every evaluation.
  intervalSeconds: 600,
  // Rollouts (surge Pods) and drains fill Nodes for a while: a finding
  // fires when the next run, 10 minutes later, still sees it.
  forSeconds: 600,
  params: {
    // Only check this Node. "": all Nodes.
    node: "",
    // How many Pods to name in the message.
    topPods: 5,
  },
  check(node, ctx) {
    const name = node.metadata.name;
    if (ctx.params.node !== "" && ctx.params.node !== name) return [];
    const s = state(ctx);
    if (!s.byName.has(name)) return [];
    if (ctx.params.node === "") {
      if (!ready(node) || node.metadata.deletionTimestamp) return [];
      // One Node for workloads: its loss stops them, by design of the cluster.
      if (!s.nodes.some((n) => n.metadata.name !== name && schedulableOn({}, n))) return [];
    }
    let results = simulate(ctx, s, node);
    if (s.autoscaler) results = results.filter((r) => !r.newNode);
    if (results.length === 0) return [];
    const top = results
      .slice(0, ctx.params.topPods)
      .map((r) => `${r.pod.metadata.namespace}/${r.pod.metadata.name} (${r.reason})`);
    const more = results.length > top.length ? `, and ${results.length - top.length} more` : "";
    const n = results.length;
    return [
      {
        message: `losing this Node (drain, upgrade, failure) leaves ${n} ${n === 1 ? "Pod" : "Pods"} unscheduled: ${top.join(", ")}${more}`,
        details: {
          pods: results.map((r) => `${r.pod.metadata.namespace}/${r.pod.metadata.name}`).join(","),
        },
      },
    ];
  },
});
