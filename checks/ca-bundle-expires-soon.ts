// Documented in ca-bundle-expires-soon.md. Of the CAs (and self-signed
// certificates) of a bundle relevantCertificate picks the one: private CAs
// grouped by subject, so that a rotation (old and new CA in the bundle) is
// quiet. The thresholds are those of expirySeverity, the same in all
// *-expires-soon checks.
import { defineCheck, expirySeverity, relevantCertificate, type Finding } from "konmon";

// utc formats a time stably: the message must not change from one
// evaluation to the next.
function utc(t: Date): string {
  return t.toISOString().slice(0, 16).replace("T", " ") + " UTC";
}

export default defineCheck({
  name: "ca-bundle-expires-soon",
  match: {
    resources: [
      "validatingwebhookconfigurations.admissionregistration.k8s.io",
      "mutatingwebhookconfigurations.admissionregistration.k8s.io",
      "apiservices.apiregistration.k8s.io",
      "customresourcedefinitions.apiextensions.k8s.io",
    ],
  },
  params: { warningPercent: 75, warningDays: 30, criticalPercent: 85, criticalDays: 7 },
  check(obj, ctx) {
    if (obj.metadata.deletionTimestamp) return [];
    // [key, what, caBundle]
    const bundles: [string, string, string | undefined][] = [];
    switch (obj.kind) {
      case "ValidatingWebhookConfiguration":
      case "MutatingWebhookConfiguration":
        for (const w of obj.webhooks ?? [])
          bundles.push([w.name, `CA bundle of webhook ${w.name}`, w.clientConfig?.caBundle]);
        break;
      case "APIService":
        if (!obj.spec?.insecureSkipTLSVerify) bundles.push(["", "CA bundle", obj.spec?.caBundle]);
        break;
      case "CustomResourceDefinition":
        bundles.push([
          "",
          "CA bundle of the conversion webhook",
          obj.spec?.conversion?.webhook?.clientConfig?.caBundle,
        ]);
        break;
    }
    const findings: Finding[] = [];
    for (const [key, what, bundle] of bundles) {
      // The API server trusts the CAs (and self-signed certificates) of a
      // caBundle: a leaf pasted with its chain does not count.
      const all = ctx.certificates(bundle);
      const cas = all.filter((c) => c.isCA || c.subject === c.issuer);
      const last = relevantCertificate(cas.length > 0 ? cas : all, ctx.now);
      if (!last) continue;
      const severity = expirySeverity(last.notBefore, last.notAfter, ctx.now, ctx.params);
      if (!severity) continue;
      const expired = last.notAfter.getTime() <= ctx.now.getTime();
      findings.push({
        key,
        message: `${what} ${expired ? "expired" : "expires"} ${utc(last.notAfter)}: ${last.subject}`,
        severity,
        since: expired ? last.notAfter : undefined,
        details: { notAfter: last.notAfter.toISOString(), subject: last.subject, issuer: last.issuer },
      });
    }
    return findings;
  },
});
