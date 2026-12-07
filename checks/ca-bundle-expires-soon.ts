// Reports CA bundles which expire soon: the caBundle of admission webhooks,
// of aggregated APIs (APIService) and of CRD conversion webhooks. When it
// expires, the API server no longer trusts the webhook or API: admission
// fails (deploys break, or pass unchecked), or the API is gone. Warning
// within 14 days, critical within 3 days or when expired. A bundle counts
// as long as its longest-living certificate: while a CA is rotated it
// holds the old and the new one.
import { defineCheck, type Certificate, type Finding } from "konmon";

const day = 24 * 3600 * 1000;

function left(ms: number): string {
  const abs = Math.abs(ms);
  const n = abs >= 2 * day ? Math.floor(abs / day) : Math.floor(abs / 3600000);
  const unit = abs >= 2 * day ? "days" : n === 1 ? "hour" : "hours";
  return ms >= 0 ? `in ${n} ${unit}` : `${n} ${unit} ago`;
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
  params: { warningDays: 14, criticalDays: 3 },
  check(obj, ctx) {
    // [key, what, caBundle]
    const bundles: [string, string, string | undefined][] = [];
    switch (obj.kind) {
      case "ValidatingWebhookConfiguration":
      case "MutatingWebhookConfiguration":
        for (const w of obj.webhooks ?? [])
          bundles.push([w.name, `CA bundle of webhook ${w.name}`, w.clientConfig?.caBundle]);
        break;
      case "APIService":
        bundles.push(["", "CA bundle", obj.spec?.caBundle]);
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
      const certs = ctx.certificates(bundle);
      if (certs.length === 0) continue;
      const last: Certificate = certs.reduce((a, b) => (b.notAfter.getTime() > a.notAfter.getTime() ? b : a));
      const ms = last.notAfter.getTime() - ctx.now.getTime();
      if (ms > ctx.params.warningDays * day) continue;
      const date = last.notAfter.toISOString().slice(0, 10);
      findings.push({
        key,
        message: `${what} ${ms < 0 ? "expired" : "expires"} ${left(ms)} (${date}): ${last.subject}`,
        severity: ms <= ctx.params.criticalDays * day ? "critical" : "warning",
        details: { notAfter: last.notAfter.toISOString(), subject: last.subject, issuer: last.issuer },
      });
    }
    return findings;
  },
});
