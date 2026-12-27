// Documented in container-resources-missing.md. Ported from Popeye
// (github.com/derailed/popeye, Apache-2.0), internal/lint/container.go (code
// 106). Missing limits alone (code 107) are not reported.
import { defineCheck, podSpec, type Context, type Finding, type KubeObject } from "konmon";

// Pods of a workload, ReplicaSets of a Deployment and Jobs of a CronJob
// are reported via the workload. Objects of other owners (an operator's
// custom resource, an Argo Rollout, a static Pod's Node) are reported
// themselves.
function reportedViaOwner(obj: KubeObject, resource: string): boolean {
  const kinds: Record<string, string[]> = {
    pods: ["ReplicaSet", "StatefulSet", "DaemonSet", "Job"],
    replicasets: ["Deployment"],
    jobs: ["CronJob"],
  };
  return (obj.metadata.ownerReferences ?? []).some((r) => r.controller && (kinds[resource] ?? []).includes(r.kind));
}

// Whether a LimitRange of the namespace gives a container without requests
// and limits some: any default, max or min of type Container (the API
// server makes a default limit of max and a default request of min).
function limitRangeDefaults(ctx: Context<unknown>, namespace: string | undefined): boolean {
  if (!ctx.has("limitranges")) return false;
  return ctx
    .list("limitranges", { namespace })
    .some((lr) =>
      (lr.spec?.limits ?? []).some(
        (l: any) =>
          l.type === "Container" &&
          [l.defaultRequest, l.default, l.max, l.min].some((m) => Object.keys(m ?? {}).length > 0),
      ),
    );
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
    if (reportedViaOwner(obj, ctx.resource.resource)) return [];
    const spec = podSpec(obj, ctx.resource.resource);
    const findings: Finding[] = [];
    // A Pod is checked as admitted: a LimitRange default is already in it.
    let defaulted: boolean | undefined;
    for (const c of spec?.containers ?? []) {
      const r = c.resources ?? {};
      if (Object.keys(r.requests ?? {}).length === 0 && Object.keys(r.limits ?? {}).length === 0) {
        if (ctx.resource.resource !== "pods") {
          defaulted ??= limitRangeDefaults(ctx, obj.metadata.namespace);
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
