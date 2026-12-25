// Documented in pod-unmanaged.md. Ported from Popeye
// (github.com/derailed/popeye, Apache-2.0), internal/lint/pod.go (code 208).
import { defineCheck } from "konmon";

export default defineCheck({
  name: "pod-unmanaged",
  severity: "info",
  match: { resources: ["pods"] },
  check(pod) {
    if ((pod.metadata.ownerReferences ?? []).some((r) => r.controller)) return [];
    if (pod.metadata.annotations?.["kubernetes.io/config.mirror"]) return [];
    const phase = pod.status?.phase;
    if (phase === "Succeeded" || phase === "Failed") return [];
    return [{ message: "Pod is not managed by a controller" }];
  },
});
