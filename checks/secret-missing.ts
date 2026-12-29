// Documented in secret-missing.md. Checks see only the metadata of
// Secrets, so only names are checked.
//
// Ported from Popeye (github.com/derailed/popeye, Apache-2.0),
// internal/lint/pod.go and sa.go (codes 304/305), checked from the Pod's
// side.
import { defineCheck, Finding } from "konmon";

export default defineCheck({
  name: "secret-missing",
  match: { resources: ["pods"] },
  reads: ["secrets"],
  check(pod, ctx) {
    // A finished Pod (e.g. of a Job) may reference a Secret which was
    // pruned since; it will not start again. A terminating Pod neither
    // (helm uninstall deletes the Secret and the Deployment at once).
    const phase = pod.status?.phase;
    if (phase === "Succeeded" || phase === "Failed" || pod.metadata.deletionTimestamp || !ctx.has("secrets")) return [];
    const ns = pod.metadata.namespace ?? "";
    const findings: Finding[] = [];
    const seen = new Set<string>();
    const check = (name: string | undefined, optional: boolean | undefined, pull = false) => {
      if (!name || optional || seen.has(name)) return;
      seen.add(name);
      if (ctx.get("secrets", ns, name)) return;
      findings.push(
        pull
          ? { key: name, message: `image pull Secret ${name} does not exist`, severity: "info" }
          : { key: name, message: `Secret ${name} does not exist` },
      );
    };
    const spec = pod.spec ?? {};
    for (const c of [...(spec.initContainers ?? []), ...(spec.containers ?? []), ...(spec.ephemeralContainers ?? [])]) {
      for (const e of c.env ?? []) {
        const ref = e.valueFrom?.secretKeyRef;
        if (ref) check(ref.name, ref.optional);
      }
      for (const ef of c.envFrom ?? []) {
        if (ef.secretRef) check(ef.secretRef.name, ef.secretRef.optional);
      }
    }
    for (const v of spec.volumes ?? []) {
      if (v.secret) check(v.secret.secretName, v.secret.optional);
      if (v.csi?.nodePublishSecretRef) check(v.csi.nodePublishSecretRef.name, false);
      for (const src of v.projected?.sources ?? []) {
        if (src.secret) check(src.secret.name, src.secret.optional);
      }
    }
    // Last, so a Secret which is also mounted is reported as such.
    for (const s of spec.imagePullSecrets ?? []) check(s.name, false, true);
    return findings;
  },
});
