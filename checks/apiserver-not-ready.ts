// Documented in apiserver-not-ready.md. The finding is on the Namespace
// default.
import { defineCheck } from "konmon";

export default defineCheck({
  name: "apiserver-not-ready",
  match: { resources: ["namespaces"] },
  uses: ["apiserver-readyz"],
  severity: "critical",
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
        details: { failed: names.join(",") },
      },
    ];
  },
});
