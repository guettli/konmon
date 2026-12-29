// Documented in container-cpu-limit.md.
import { defineCheck, checkedViaWorkload, limitRangeDefaults, podSpec, Finding, KubeObject } from "konmon";

const quantity = /^([+-]?(?:\d+\.?\d*|\.\d+))(?:(Ki|Mi|Gi|Ti|Pi|Ei|n|u|m|k|M|G|T|P|E)|([eE][+-]?\d+))?$/;

// A decimal power of ten per suffix (binary suffixes do not occur for CPU).
const decimal: Record<string, number> = { n: -9, u: -6, m: -3, k: 3, M: 6, G: 9, T: 12, P: 15, E: 18 };

// A CPU quantity ("500m", "1", 2, "1e3") in cores; undefined if unparsable.
// Same rules as container-resources-strange.
function cores(v: unknown): number | undefined {
  if (typeof v === "number") return isFinite(v) ? v : undefined;
  if (typeof v !== "string") return undefined;
  const m = quantity.exec(v);
  if (!m) return undefined;
  if (m[3]) return Number(v);
  const suffix = m[2];
  if (!suffix) return Number(m[1]);
  if (!(suffix in decimal)) return undefined;
  return Number(`${m[1]}e${decimal[suffix]}`);
}

// The CPU limit in cores a LimitRange gives containers without one, if any.
function cpuLimitOf(lr: KubeObject): number | undefined {
  const c = cores(limitRangeDefaults(lr).limits.cpu);
  return c !== undefined && c > 0 ? c : undefined;
}

// A LimitRange which gives containers without a CPU limit one. Reported
// once, at the LimitRange, not at every workload of the namespace.
// allowGuaranteed does not apply: a container with an own CPU request gets
// the default limit, not a limit equal to its request.
function limitRange(lr: KubeObject): Finding[] {
  const limit = limitRangeDefaults(lr).limits.cpu;
  if (cpuLimitOf(lr) === undefined) return [];
  return [
    {
      key: "cpu",
      message: `LimitRange gives containers without a CPU limit one (${limit}): they are throttled even while the node has idle CPU; drop default.cpu and max.cpu`,
      details: { limit: String(limit) },
    },
  ];
}

// The containers of a Pod which got their CPU limit from a LimitRange at
// admission. The LimitRanger plugin notes what it set in an annotation:
// "LimitRanger plugin set: cpu, memory request for container app; cpu limit
// for init container proxy".
function cpuLimitFromLimitRange(pod: KubeObject): Set<string> {
  const names = new Set<string>();
  const note: string = pod.metadata.annotations?.["kubernetes.io/limit-ranger"] ?? "";
  for (const part of note.replace(/^LimitRanger plugin set: /, "").split("; ")) {
    const m = /^(.+) limit for (?:init )?container (.+)$/.exec(part);
    if (m && m[1].split(", ").includes("cpu")) names.add(m[2]);
  }
  return names;
}

export default defineCheck({
  name: "container-cpu-limit",
  severity: "info",
  match: {
    resources: [
      "pods",
      "deployments.apps",
      "statefulsets.apps",
      "daemonsets.apps",
      "replicasets.apps",
      "jobs.batch",
      "cronjobs.batch",
      "limitranges",
    ],
  },
  reads: ["limitranges"],
  params: {
    allowGuaranteed: false,
  },
  check(obj, ctx) {
    if (ctx.resource.resource === "limitranges") return limitRange(obj);
    if (checkedViaWorkload(obj, ctx.resource.resource)) return [];
    const spec = podSpec(obj, ctx.resource.resource);
    const containers = [
      ...(spec?.containers ?? []),
      ...(spec?.initContainers ?? []).filter((c: { restartPolicy?: string }) => c.restartPolicy === "Always"),
    ];
    // A standalone Pod whose limit came from a LimitRange: reported at the
    // LimitRange, as long as one in the namespace still gives that limit
    // (not after the LimitRange changed, or the Pod was resized). Asked
    // only when the annotation names a container.
    const fromLimitRange = ctx.resource.resource === "pods" ? cpuLimitFromLimitRange(obj) : new Set<string>();
    let given: number[] | undefined;
    const viaLimitRange = (name: string, limitCores: number): boolean => {
      if (!fromLimitRange.has(name)) return false;
      given ??= ctx.has("limitranges")
        ? ctx
            .list("limitranges", { namespace: obj.metadata.namespace })
            .map(cpuLimitOf)
            .filter((c): c is number => c !== undefined)
        : [];
      return given.includes(limitCores);
    };
    const findings: Finding[] = [];
    for (const c of containers) {
      const limit = c.resources?.limits?.cpu;
      const limitCores = cores(limit);
      if (limitCores === undefined || limitCores <= 0) continue;
      if (viaLimitRange(c.name, limitCores)) continue;
      const request = c.resources?.requests?.cpu;
      const requestCores = request === undefined || request === null ? limitCores : cores(request);
      if (ctx.params.allowGuaranteed && requestCores === limitCores) continue;
      findings.push({
        key: c.name,
        container: c.name,
        message: `container ${c.name} has a CPU limit (${limit}): it is throttled even while the node has idle CPU; drop the limit and keep a CPU request`,
        details: { limit: String(limit) },
      });
    }
    return findings;
  },
});
