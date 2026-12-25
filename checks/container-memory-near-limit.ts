// Documented in container-memory-near-limit.md. Ported from Popeye
// (github.com/derailed/popeye, Apache-2.0), internal/lint/container.go
// (code 112).
import { defineCheck, parseQuantity, formatBytes, Finding } from "konmon";

export default defineCheck({
  name: "container-memory-near-limit",
  match: { resources: ["pods"] },
  uses: ["container-usage"],
  // A short peak is normal; a level which stays is not.
  forSeconds: 900,
  params: { percent: 90 },
  check(pod, ctx) {
    const phase = pod.status?.phase;
    if (phase !== "Running" || pod.metadata.deletionTimestamp) return [];
    const spec = pod.spec ?? {};
    // Sidecars (init containers with restartPolicy Always) run alongside.
    const applied = new Map<string, unknown>();
    for (const s of [...(pod.status?.containerStatuses ?? []), ...(pod.status?.initContainerStatuses ?? [])]) {
      if (s.name && s.resources) applied.set(s.name, s.resources.limits?.memory);
    }
    const limits = new Map<string, number>();
    for (const c of [
      ...(spec.containers ?? []),
      ...(spec.initContainers ?? []).filter((c: any) => c.restartPolicy === "Always"),
    ]) {
      const limit = parseQuantity(applied.has(c.name) ? applied.get(c.name) : c.resources?.limits?.memory);
      if (c.name && limit !== undefined && limit > 0) limits.set(c.name, limit);
    }
    if (limits.size === 0) return [];
    const usage = ctx.containerUsage(pod);
    if (!usage) return [];
    const findings: Finding[] = [];
    for (const [name, limit] of limits) {
      const used = usage.containers[name]?.memoryBytes;
      if (used === undefined) continue;
      const pct = (100 * used) / limit;
      if (pct < ctx.params.percent) continue;
      findings.push({
        key: name,
        container: name,
        message: `container uses ${Math.floor(pct)}% of its memory limit (${formatBytes(used)} working set of ${formatBytes(limit)}): at the limit it is OOM-killed unless the kernel can reclaim page cache`,
        details: { memoryBytes: used, limitBytes: limit },
      });
    }
    return findings;
  },
});
