// Reports containers of Deployments, StatefulSets and DaemonSets which
// request far more CPU or memory than they used in the last 7 days (from
// the database of konmon run), but only while a Node they run on is tight: its Pods request at least
// tightPercent of its allocatable CPU or memory. The scheduler counts
// requests, not use, so such requests keep other Pods off the Node
// although it has room. In a cluster with room to spare, generous requests
// harm nobody and are not reported.
//
// The use comes from the hourly samples which konmon run records from the
// metrics API (metrics-server): CPU is the 95th percentile of the hourly
// averages over all Pods of the workload, memory the highest working set.
// A container is reported if its request is at least factor times that
// use, and the difference is at least minCPUMillis or minMemoryMiB; for
// CPU also the highest single sample (of any Pod: a busy primary among idle
// replicas) must stay below request / factor. The request is the largest
// one of the running Pods (after VPA, a LimitRange or an in-place resize),
// else the one of the template. Workloads with less than minHours
// of samples are not judged. Needs the database: konmon check reports
// nothing without --use-db. A container which needs its request rarely
// (a nightly peak older than 7 days, a JVM at start) may look idle: raise
// factor, or disable the check for it in the config file.
import { defineCheck, parseQuantity, podRequests, podSpec, KubeObject } from "konmon";

type Res = "cpu" | "memory";

const kinds: Record<string, string> = {
  deployments: "Deployment",
  statefulsets: "StatefulSet",
  daemonsets: "DaemonSet",
};

function fmt(r: Res, v: number): string {
  if (r === "cpu") return `${Math.round(v * 1000)}m`;
  if (Math.abs(v) >= 2 ** 30) return `${(v / 2 ** 30).toFixed(1)} GiB`;
  return `${(v / 2 ** 20).toFixed(1)} MiB`;
}

interface NodeShare {
  cpu: number;
  memory: number;
}

// The share of the allocatable CPU and memory which the Pods of each Node
// request, computed once per evaluation (ctx.resources() is the same array
// for all calls of one evaluation).
let cache: { key: unknown; shares: Map<string, NodeShare> } | undefined;

function nodeShares(ctx: any): Map<string, NodeShare> {
  const key = ctx.resources();
  if (cache && cache.key === key) return cache.shares;
  const requested = new Map<string, NodeShare>();
  for (const p of ctx.list("pods")) {
    const node = p.spec?.nodeName;
    const phase = p.status?.phase;
    if (!node || phase === "Succeeded" || phase === "Failed") continue;
    const req = podRequests(p.spec);
    const sum = requested.get(node) ?? { cpu: 0, memory: 0 };
    sum.cpu += req.cpu;
    sum.memory += req.memory;
    requested.set(node, sum);
  }
  const shares = new Map<string, NodeShare>();
  for (const n of ctx.list("nodes")) {
    const req = requested.get(n.metadata.name) ?? { cpu: 0, memory: 0 };
    const cpu = parseQuantity(n.status?.allocatable?.cpu) ?? 0;
    const memory = parseQuantity(n.status?.allocatable?.memory) ?? 0;
    shares.set(n.metadata.name, { cpu: cpu > 0 ? req.cpu / cpu : 0, memory: memory > 0 ? req.memory / memory : 0 });
  }
  cache = { key, shares };
  return shares;
}

// Whether the Pod belongs to the workload: a Deployment owns its Pods via
// a ReplicaSet named <deployment>-<pod-template-hash>.
function owned(pod: KubeObject, obj: KubeObject, kind: string): boolean {
  const ref = (pod.metadata.ownerReferences ?? []).find((r) => r.controller);
  if (!ref) return false;
  if (kind === "Deployment") {
    const hash = pod.metadata.labels?.["pod-template-hash"];
    return ref.kind === "ReplicaSet" && hash !== undefined && ref.name === `${obj.metadata.name}-${hash}`;
  }
  return ref.uid === obj.metadata.uid;
}

function request(c: any, r: Res): number {
  return parseQuantity(c.resources?.requests?.[r]) ?? parseQuantity(c.resources?.limits?.[r]) ?? 0;
}

function ended(pod: KubeObject): boolean {
  const phase = pod.status?.phase;
  return phase === "Succeeded" || phase === "Failed";
}

export default defineCheck({
  name: "workload-requests-unused",
  match: { resources: ["deployments.apps", "statefulsets.apps", "daemonsets.apps"] },
  reads: ["pods", "nodes"],
  uses: ["usage-history"],
  // A Node is tight now and then, during a rollout.
  forSeconds: 3600,
  params: {
    // A Node is tight if its Pods request this share of its CPU or memory.
    tightPercent: 85,
    // Report a request of at least factor times the use.
    factor: 2,
    // ... which is at least this much above the use.
    minCPUMillis: 100,
    minMemoryMiB: 128,
    // Judge only containers with this many hours of samples.
    minHours: 72,
  },
  check(obj, ctx) {
    const kind = kinds[ctx.resource.resource];
    const ns = obj.metadata.namespace;
    if (!kind || !ns || !ctx.has("pods") || !ctx.has("nodes")) return [];
    const history = ctx.usageHistory(ns, kind, obj.metadata.name);
    if (!history) return [];
    const { tightPercent, factor, minCPUMillis, minMemoryMiB, minHours } = ctx.params;

    const shares = nodeShares(ctx);
    const tight: Record<Res, Map<string, number>> = { cpu: new Map(), memory: new Map() };
    // The largest request of each container in the running Pods.
    const podRequest = new Map<string, Record<Res, number>>();
    const labels = obj.spec?.selector?.matchLabels;
    for (const p of ctx.list("pods", labels ? { namespace: ns, labels } : { namespace: ns })) {
      const node = p.spec?.nodeName;
      if (!node || ended(p) || !owned(p, obj, kind)) continue;
      for (const c of [...(p.spec?.initContainers ?? []), ...(p.spec?.containers ?? [])]) {
        const prev = podRequest.get(c.name) ?? { cpu: 0, memory: 0 };
        podRequest.set(c.name, {
          cpu: Math.max(prev.cpu, request(c, "cpu")),
          memory: Math.max(prev.memory, request(c, "memory")),
        });
      }
      const share = shares.get(node);
      if (!share) continue;
      for (const r of ["cpu", "memory"] as Res[]) {
        if (share[r] * 100 >= tightPercent) tight[r].set(node, share[r]);
      }
    }
    if (tight.cpu.size === 0 && tight.memory.size === 0) return [];

    const spec = podSpec(obj, ctx.resource.resource);
    const containers = [
      ...(spec?.initContainers ?? []).filter((c: any) => c.restartPolicy === "Always"),
      ...(spec?.containers ?? []),
    ];
    const minGap: Record<Res, number> = { cpu: minCPUMillis / 1000, memory: minMemoryMiB * 2 ** 20 };
    const findings = [];
    for (const c of containers) {
      const h = history.containers[c.name];
      if (!h || h.hours < minHours) continue;
      for (const r of ["cpu", "memory"] as Res[]) {
        if (tight[r].size === 0) continue;
        const req = podRequest.get(c.name)?.[r] || request(c, r);
        const use = r === "cpu" ? h.cpuCores : h.memoryPeakBytes;
        if (req <= 0 || req < factor * use || req - use < minGap[r]) continue;
        if (r === "cpu" && h.cpuMaxCores * factor > req) continue;
        const nodes = [...tight[r].entries()].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
        const shown = nodes
          .slice(0, 3)
          .map(([n, s]) => `${n} ${Math.round(s * 100)}%`)
          .join(", ");
        const more = nodes.length > 3 ? ` and ${nodes.length - 3} more` : "";
        const used =
          r === "cpu"
            ? `used ${fmt(r, use)} (95th percentile of the hourly averages)`
            : `its working set peaked at ${fmt(r, use)}`;
        findings.push({
          key: `${c.name} ${r}`,
          container: c.name,
          message:
            `container ${c.name} requests ${fmt(r, req)} ${r} per Pod, but ${used} over ${h.hours} sampled hours, ` +
            `while Nodes it runs on have most of their ${r} requested (${shown}${more}): ` +
            `the unused requests keep other Pods off them; lower the request (konmon suggest-requests)`,
          details: {
            resource: r,
            request: fmt(r, req),
            used: fmt(r, use),
            hours: h.hours,
          },
        });
      }
    }
    return findings;
  },
});
