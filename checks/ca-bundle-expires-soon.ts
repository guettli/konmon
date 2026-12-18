// Reports CA bundles which expire soon: the caBundle of admission webhooks,
// of aggregated APIs (APIService) and of CRD conversion webhooks. When it
// expires, the API server no longer trusts the webhook or API: admission
// fails (deploys break, or pass unchecked), or the API is gone. A bundle
// counts as long as its longest-living certificate which
// is valid already: while a CA is rotated it holds the old and the new one.
// An APIService with insecureSkipTLSVerify does not use its caBundle.
//
// The thresholds are the same in all *-expires-soon checks
// (expirySeverity): warning once 75% of the lifetime (notBefore to
// notAfter) has passed and at most 30 days are left, critical once 85% has
// passed and at most 7 days are left, or when expired. The percentage keeps
// short-lived credentials which are renewed on time quiet, the days keep a
// 10-year CA quiet for years. Set them for all these checks at once with
// --check-param '*-expires-soon.warningPercent=80'.
import { defineCheck, expirySeverity, type Certificate, type Finding } from "konmon";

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
      const all = ctx.certificates(bundle);
      const valid = all.filter((c) => c.notBefore.getTime() <= ctx.now.getTime());
      const certs = valid.length > 0 ? valid : all;
      if (certs.length === 0) continue;
      const last: Certificate = certs.reduce((a, b) => (b.notAfter.getTime() > a.notAfter.getTime() ? b : a));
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
