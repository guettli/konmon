// Documented in pv-released.md.
//
// Ported from k8sgpt (github.com/k8sgpt-ai/k8sgpt, Apache-2.0),
// pkg/analyzer/storage.go, and Popeye (github.com/derailed/popeye,
// Apache-2.0), internal/lint/pv.go (code 1000).
import { defineCheck } from "konmon";

export default defineCheck({
  name: "pv-released",
  severity: "info",
  match: { resources: ["persistentvolumes"] },
  check(pv) {
    const phase = pv.status?.phase;
    if (phase !== "Released" && phase !== "Available") return [];
    return [{ message: `PersistentVolume is ${phase} and not used by a claim` }];
  },
});
