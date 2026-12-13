// Reports Pods which are not scheduled for lack of CPU or memory
// ("Insufficient cpu/memory") although a Node has room for them by the real
// use: the scheduler counts requests, never use. On such a Node the Pods
// request much more than they use. The finding names the Node, its
// unrequested and its unused share, the Pods with the largest requests
// above their use there, and requests which are easy to miss: set by a
// LimitRange (annotation kubernetes.io/limit-ranger), an init container
// which requests more than the containers, the Pod overhead of the
// RuntimeClass, and Pods being deleted which still count.
//
// A real shortage (no Node has room by use either) is not reported here:
// the check conditions reports the Pod as PodScheduled=False anyway.
//
// Pods which also lack another resource ("Insufficient nvidia.com/gpu",
// "Insufficient ephemeral-storage") are skipped. The use is what the
// metrics API (metrics-server) reports for the containers, plus the Pod
// overhead; a Pod without a measurement counts with its requests.
// Without metrics-server the use equals the requests, so nothing is
// reported. Nodes are candidates if they are Ready, not cordoned, their
// NoSchedule and NoExecute taints are tolerated, and they match the
// nodeSelector and the required node affinity of the Pod; other
// constraints (Pod affinity, topology spread, ports, the zone of volumes)
// are not considered, so the Node named is a likely one, not a sure one.
// Also left out: Nodes at their Pod limit (allocatable pods), and Nodes
// without an extended resource the Pod requests.
import { defineCheck, parseQuantity, podRequests, KubeObject } from "konmon";

type Res = "cpu" | "memory";

function fmt(r: Res, v: number): string {
  if (r === "cpu") return `${Math.round(v * 1000)}m`;
  if (Math.abs(v) >= 2 ** 30) return `${(v / 2 ** 30).toFixed(1)} GiB`;
  return `${(v / 2 ** 20).toFixed(1)} MiB`;
}

function ready(node: KubeObject): boolean {
  return (node.status?.conditions ?? []).some((c: any) => c.type === "Ready" && c.status === "True");
}

function tolerates(pod: KubeObject, taint: any): boolean {
  return (pod.spec?.tolerations ?? []).some((t: any) => {
    if (t.effect && t.effect !== taint.effect) return false;
    if (!t.key) return t.operator === "Exists";
    if (t.key !== taint.key) return false;
    return t.operator === "Exists" || (t.value ?? "") === (taint.value ?? "");
  });
}

function matchesTerm(node: KubeObject, term: any): boolean {
  const labels = node.metadata.labels ?? {};
  const exprs = [
    ...(term.matchExpressions ?? []).map((e: any) => ({ e, value: labels[e.key] as string | undefined })),
    ...(term.matchFields ?? []).map((e: any) => ({
      e,
      value: e.key === "metadata.name" ? node.metadata.name : undefined,
    })),
  ];
  if (exprs.length === 0) return false;
  return exprs.every(({ e, value }: { e: any; value: string | undefined }) => {
    const values: string[] = e.values ?? [];
    switch (e.operator) {
      case "In":
        return value !== undefined && values.includes(value);
      case "NotIn":
        return value === undefined || !values.includes(value);
      case "Exists":
        return value !== undefined;
      case "DoesNotExist":
        return value === undefined;
      case "Gt":
        return value !== undefined && Number(value) > Number(values[0]);
      case "Lt":
        return value !== undefined && Number(value) < Number(values[0]);
      default:
        return false;
    }
  });
}

function candidate(pod: KubeObject, node: KubeObject): boolean {
  if (node.spec?.unschedulable || node.metadata.deletionTimestamp || !ready(node)) return false;
  for (const t of node.spec?.taints ?? []) {
    if ((t.effect === "NoSchedule" || t.effect === "NoExecute") && !tolerates(pod, t)) return false;
  }
  const labels = node.metadata.labels ?? {};
  for (const [k, v] of Object.entries(pod.spec?.nodeSelector ?? {})) {
    if (labels[k] !== v) return false;
  }
  const terms = pod.spec?.affinity?.nodeAffinity?.requiredDuringSchedulingIgnoredDuringExecution?.nodeSelectorTerms;
  if (Array.isArray(terms) && terms.length > 0 && !terms.some((t: any) => matchesTerm(node, t))) return false;
  return true;
}

// Extended resources the Pod requests (nvidia.com/gpu, ...).
function extended(pod: KubeObject): string[] {
  const names = new Set<string>();
  for (const c of [...(pod.spec?.initContainers ?? []), ...(pod.spec?.containers ?? [])]) {
    for (const k of Object.keys({ ...c.resources?.requests, ...c.resources?.limits })) {
      if (k !== "cpu" && k !== "memory" && k !== "ephemeral-storage" && !k.startsWith("hugepages-")) names.add(k);
    }
  }
  return [...names];
}

function active(pod: KubeObject): boolean {
  const phase = pod.status?.phase;
  return phase !== "Succeeded" && phase !== "Failed";
}

interface PodLoad {
  pod: KubeObject;
  requests: Record<Res, number>;
  used: Record<Res, number>;
}

// The use of a Pod; its requests if it was not measured (yet).
function load(pod: KubeObject, ctx: any): PodLoad {
  const requests = podRequests(pod.spec);
  let u = null;
  try {
    u = ctx.containerUsage(pod);
  } catch {
    // Out of date for this Pod: count its requests.
  }
  if (!u) return { pod, requests, used: { ...requests } };
  const overhead = podRequests({ overhead: pod.spec?.overhead });
  const used = { cpu: overhead.cpu, memory: overhead.memory };
  for (const c of Object.values(u.containers) as any[]) {
    used.cpu += c.cpuCores;
    used.memory += c.memoryBytes;
  }
  return { pod, requests, used };
}

// The loads of the Pods on each Node, computed once per evaluation
// (ctx.resources() is the same array for all calls of one evaluation).
let cache: { key: unknown; byNode: Map<string, PodLoad[]> } | undefined;

function loadsByNode(ctx: any): Map<string, PodLoad[]> {
  const key = ctx.resources();
  if (cache && cache.key === key) return cache.byNode;
  const byNode = new Map<string, PodLoad[]>();
  for (const p of ctx.list("pods")) {
    const node = p.spec?.nodeName;
    if (!node || !active(p)) continue;
    const loads = byNode.get(node) ?? [];
    loads.push(load(p, ctx));
    byNode.set(node, loads);
  }
  cache = { key, byNode };
  return byNode;
}

export default defineCheck({
  name: "pod-unschedulable-requests",
  match: { resources: ["pods"] },
  reads: ["nodes"],
  uses: ["container-usage"],
  // The cluster autoscaler may add a Node meanwhile.
  forSeconds: 300,
  params: {
    // Fits by use: after the Pod this share of the Node stays unused.
    headroomPercent: 10,
    // How many Pods with requests above their use to name.
    topPods: 3,
  },
  check(pod, ctx) {
    if (pod.spec?.nodeName || pod.metadata.deletionTimestamp || !active(pod)) return [];
    const cond = (pod.status?.conditions ?? []).find(
      (c: any) => c.type === "PodScheduled" && c.status === "False" && c.reason === "Unschedulable",
    );
    if (!cond || typeof cond.message !== "string") return [];
    const short: Res[] = [];
    if (/Insufficient cpu\b/.test(cond.message)) short.push("cpu");
    if (/Insufficient memory\b/.test(cond.message)) short.push("memory");
    if (short.length === 0 || !ctx.has("nodes")) return [];
    // Also short of another resource: lower CPU or memory requests do not help.
    for (const m of cond.message.matchAll(/Insufficient ([^\s,.]+)/g)) {
      if (m[1] !== "cpu" && m[1] !== "memory") return [];
    }
    // Throws if the use is not known at all: the previous findings stay.
    ctx.containerUsage(pod);

    const need = podRequests(pod.spec);
    const wants = extended(pod);
    const nodes = ctx
      .list("nodes")
      .filter((n) => candidate(pod, n) && wants.every((k) => (parseQuantity(n.status?.allocatable?.[k]) ?? 0) > 0));
    if (nodes.length === 0) return [];
    const byNode = loadsByNode(ctx);

    interface Fit {
      node: KubeObject;
      loads: PodLoad[];
      alloc: Record<Res, number>;
      requested: Record<Res, number>;
      used: Record<Res, number>;
    }
    const fits: Fit[] = [];
    for (const node of nodes) {
      const loads = byNode.get(node.metadata.name) ?? [];
      const maxPods = parseQuantity(node.status?.allocatable?.pods);
      if (maxPods !== undefined && loads.length >= maxPods) continue;
      const alloc = {
        cpu: parseQuantity(node.status?.allocatable?.cpu) ?? 0,
        memory: parseQuantity(node.status?.allocatable?.memory) ?? 0,
      };
      const requested = { cpu: 0, memory: 0 };
      const used = { cpu: 0, memory: 0 };
      for (const l of loads) {
        for (const r of ["cpu", "memory"] as Res[]) {
          requested[r] += l.requests[r];
          used[r] += l.used[r];
        }
      }
      // It fits by requests: the scheduler will place it on the next try.
      if (short.every((r) => alloc[r] - requested[r] >= need[r])) return [];
      const fitsByUse = short.every(
        (r) => alloc[r] > 0 && alloc[r] - used[r] - need[r] >= (alloc[r] * ctx.params.headroomPercent) / 100,
      );
      if (fitsByUse) fits.push({ node, loads, alloc, requested, used });
    }
    if (fits.length === 0) return [];
    const r0 = short[0];
    fits.sort(
      (a, b) =>
        b.alloc[r0] - b.used[r0] - (a.alloc[r0] - a.used[r0]) ||
        a.node.metadata.name.localeCompare(b.node.metadata.name),
    );
    const best = fits[0];

    const parts = short.map((r) => {
      const unrequested = Math.max(best.alloc[r] - best.requested[r], 0);
      const unused = best.alloc[r] - best.used[r];
      return `${fmt(r, unrequested)} ${r} unrequested but ${fmt(r, unused)} unused, the Pod requests ${fmt(r, need[r])}`;
    });
    const waste = best.loads
      .map((l) => ({ l, gap: l.requests[r0] - l.used[r0] }))
      .filter((x) => x.gap > 0)
      .sort((a, b) => b.gap - a.gap || a.l.pod.metadata.name.localeCompare(b.l.pod.metadata.name))
      .slice(0, ctx.params.topPods)
      .map(
        ({ l }) =>
          `${l.pod.metadata.namespace}/${l.pod.metadata.name} (${fmt(r0, l.requests[r0])} requested, ${fmt(r0, l.used[r0])} used)`,
      );

    // Requests which are easy to miss.
    const hidden: string[] = [];
    const limitRanger = pod.metadata.annotations?.["kubernetes.io/limit-ranger"];
    if (limitRanger) hidden.push(`a LimitRange set requests of this Pod (${limitRanger})`);
    const plain = podRequests({ ...pod.spec, initContainers: [], overhead: undefined });
    const sidecars = podRequests({
      containers: (pod.spec?.initContainers ?? []).filter((c: any) => c.restartPolicy === "Always"),
    });
    const overhead = podRequests({ overhead: pod.spec?.overhead });
    for (const r of short) {
      if (need[r] - overhead[r] > plain[r] + sidecars[r]) {
        hidden.push(`an init container requests more ${r} (${fmt(r, need[r] - overhead[r])}) than the containers`);
      }
      if (overhead[r] > 0) hidden.push(`the Pod overhead of its RuntimeClass adds ${fmt(r, overhead[r])} ${r}`);
      const deleting = best.loads
        .filter((l) => l.pod.metadata.deletionTimestamp)
        .reduce((sum, l) => sum + l.requests[r], 0);
      if (deleting > 0)
        hidden.push(`Pods being deleted on ${best.node.metadata.name} still request ${fmt(r, deleting)} ${r}`);
    }

    let message =
      `not scheduled for lack of requested ${short.join(" and ")}, but it fits by real use: ` +
      `Node ${best.node.metadata.name} has ${parts.join("; ")}`;
    if (waste.length > 0) message += `; largest ${r0} requests above use there: ${waste.join(", ")}`;
    if (hidden.length > 0) message += `; note: ${hidden.join("; ")}`;
    message += ": lower the requests which are above the use (konmon suggest-requests)";

    const details: Record<string, string> = { node: best.node.metadata.name };
    if (fits.length > 1) details.nodes = String(fits.length);
    return [{ message, since: cond.lastTransitionTime, details }];
  },
});
