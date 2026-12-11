// Reports the API server konmon is connected to when it says it is not
// ready (/readyz?verbose): critical. The failing items tell why: etcd (the
// database is unreachable or has no quorum), informer-sync, a poststarthook
// which did not finish. shutdown alone is not reported: the API server is
// stopping (a restart or an upgrade) and still serves its requests. A load
// balancer which asks /readyz sends no requests to such an API server; one
// which does not sends them anyway, and they fail.
//
// konmon run reads /readyz every minute, konmon check once. With several
// API servers konmon asks the one its connection goes to: a load balancer
// pins a connection to one API server, so konmon sees another one only
// after it reconnects. The endpoint is readable by every user by default
// (system:public-info-viewer); if konmon cannot read it, or something else
// answers (a proxy), nothing is reported (konmon run: metric
// konmon_apiserver_readyz_failed). The finding is on the Namespace default.
import { defineCheck } from "konmon";

export default defineCheck({
  name: "apiserver-not-ready",
  match: { resources: ["namespaces"] },
  uses: ["apiserver-readyz"],
  // A starting API server finishes its poststarthooks within seconds.
  forSeconds: 180,
  check(ns, ctx) {
    if (ns.metadata.name !== "default") return [];
    const names = ctx
      .apiserverReadyz()
      .failed.map((f) => f.name)
      .filter((n) => n !== "shutdown");
    if (names.length === 0) return [];
    return [
      {
        message: `the API server is not ready, failing: ${names.join(", ")}`,
        severity: "critical",
        details: { failed: names.join(",") },
      },
    ];
  },
});
