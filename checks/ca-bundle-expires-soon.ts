// Reports CA bundles which expire soon: the caBundle of admission webhooks,
// of aggregated APIs (APIService) and of CRD conversion webhooks. When it
// expires, the API server no longer trusts the webhook or API: admission
// fails (deploys break, or pass unchecked), or the API is gone. Warning
// within 14 days, critical within 3 days or when expired; for short-lived
// CAs the thresholds shrink with the lifetime (the last third, the last
// tenth). A bundle counts as long as its longest-living certificate which
// is valid already: while a CA is rotated it holds the old and the new one.
// An APIService with insecureSkipTLSVerify does not use its caBundle.
import { defineCheck, type Certificate, type Finding } from "konmon";

const day = 24 * 3600 * 1000;

// due is the severity of a credential valid from notBefore to notAfter at
// now, or null: past 2/3 of the lifetime and within warningDays is a
// warning; past 9/10 and within criticalDays, or expired, is critical.
function due(
  notBefore: Date | null | undefined,
  notAfter: Date,
  now: Date,
  warningDays: number,
  criticalDays: number,
): "critical" | "warning" | null {
  const left = notAfter.getTime() - now.getTime();
  if (left <= 0) return "critical";
  const life = notBefore ? notAfter.getTime() - notBefore.getTime() : Infinity;
  if (left <= Math.min(criticalDays * day, life / 10)) return "critical";
  if (left <= Math.min(warningDays * day, life / 3)) return "warning";
  return null;
}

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
  params: { warningDays: 14, criticalDays: 3 },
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
      const severity = due(last.notBefore, last.notAfter, ctx.now, ctx.params.warningDays, ctx.params.criticalDays);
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
