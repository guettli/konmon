// Documented in container-resources-missing.md. Ported from Popeye
// (github.com/derailed/popeye, Apache-2.0), internal/lint/container.go (code
// 106). Missing limits alone (code 107) are not reported.
import { defineCheck, checkedViaWorkload, limitRangeDefaults, podSpec, type Context, type Finding } from "konmon";

// Whether a LimitRange of the namespace gives a container without requests
// and limits some.
function limitRangeGivesSome(ctx: Context<unknown>, namespace: string | undefined): boolean {
  if (!ctx.has("limitranges")) return false;
  return ctx.list("limitranges", { namespace }).some((lr) => {
    const d = limitRangeDefaults(lr);
    return Object.keys(d.requests).length > 0 || Object.keys(d.limits).length > 0;
  });
}

export default defineCheck({
  name: "container-resources-missing",
  severity: "info",
  enabled: false,
  match: {
    resources: [
      "pods",
      "deployments.apps",
      "statefulsets.apps",
      "daemonsets.apps",
      "replicasets.apps",
      "jobs.batch",
      "cronjobs.batch",
    ],
  },
  reads: ["limitranges"],
  check(obj, ctx) {
    if (checkedViaWorkload(obj, ctx.resource.resource)) return [];
    const spec = podSpec(obj, ctx.resource.resource);
    const findings: Finding[] = [];
    // A Pod is checked as admitted: a LimitRange default is already in it.
    let defaulted: boolean | undefined;
    for (const c of spec?.containers ?? []) {
      const r = c.resources ?? {};
      if (Object.keys(r.requests ?? {}).length === 0 && Object.keys(r.limits ?? {}).length === 0) {
        if (ctx.resource.resource !== "pods") {
          defaulted ??= limitRangeGivesSome(ctx, obj.metadata.namespace);
          if (defaulted) continue;
        }
        findings.push({
          key: c.name,
          container: c.name,
          message: `container ${c.name} has no resource requests or limits`,
        });
      }
    }
    return findings;
  },
});
