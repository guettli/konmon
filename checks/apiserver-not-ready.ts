// Reports API servers which say they are not ready (/readyz?verbose):
// critical if every read said so, warning if only some did (one of several
// API servers behind a load balancer). The failing items tell why: etcd
// (the database is unreachable or has no quorum), informer-sync, a
// poststarthook which did not finish, shutdown (the API server is
// stopping). A load balancer which asks /readyz sends no requests to such
// an API server; one which does not sends them anyway, and they fail.
//
// konmon run reads /readyz three times a minute; konmon check three times.
// The endpoint is readable by every user by default
// (system:public-info-viewer); if konmon cannot read it, nothing is
// reported. The finding is on the Service default/kubernetes, which
// stands for the API servers.
import { defineCheck } from "konmon";

export default defineCheck({
  name: "apiserver-not-ready",
  match: { resources: ["services"] },
  uses: ["apiserver-readyz"],
  check(svc, ctx) {
    if (svc.metadata.namespace !== "default" || svc.metadata.name !== "kubernetes") return [];
    const r = ctx.apiserverReadyz();
    if (r.failed.length === 0) return [];
    const names = r.failed.map((f) => f.name);
    const all = r.failedReads === r.reads;
    const of = all ? "" : ` (${r.failedReads} of ${r.reads} reads: one of several API servers?)`;
    const details: Record<string, string> = { failed: names.join(",") };
    for (const f of r.failed) if (f.message) details[f.name] = f.message;
    return [
      {
        message: `the API server is not ready, failing: ${names.join(", ")}${of}`,
        severity: all ? "critical" : "warning",
        details,
      },
    ];
  },
});
