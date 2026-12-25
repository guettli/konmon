// Documented in secret-credential-expires-soon.md. konmon reads the data of
// Secrets in Go (every --credentials-interval); the check sees only the
// expiry times, subjects and issuers. Thresholds: expirySeverity, shared by
// all *-expires-soon checks; private CAs of a bundle: relevantCertificate.
import { defineCheck, expirySeverity, relevantCertificate, type Credential, type Finding } from "konmon";

// utc formats a time stably: the message must not change from one
// evaluation to the next.
function utc(t: Date): string {
  return t.toISOString().slice(0, 16).replace("T", " ") + " UTC";
}

export default defineCheck({
  name: "secret-credential-expires-soon",
  match: { resources: ["secrets"] },
  uses: ["credentials"],
  params: { warningPercent: 75, warningDays: 30, criticalPercent: 85, criticalDays: 7 },
  check(secret, ctx) {
    if (secret.metadata.deletionTimestamp) return [];
    if (secret.metadata.annotations?.["cert-manager.io/certificate-name"]) return [];
    const findings: Finding[] = [];
    const seen = new Set<string>();
    for (const cred of ctx.credentials(secret) as Credential[]) {
      let notBefore: Date | null, notAfter: Date, who: string;
      if (cred.token) {
        notBefore = cred.token.issuedAt;
        notAfter = cred.token.notAfter;
        who = cred.token.subject;
        // Without an issue time the lifetime is unknown: a short-lived
        // token would always look as if it expires soon.
        if (!notBefore && notAfter.getTime() > ctx.now.getTime()) continue;
      } else {
        const c = relevantCertificate(cred.certificates, ctx.now);
        if (!c) continue;
        notBefore = c.notBefore;
        notAfter = c.notAfter;
        who = c.subject;
      }
      const severity = expirySeverity(notBefore, notAfter, ctx.now, ctx.params);
      if (!severity) continue;
      // The same certificate in several keys (tls.crt, fullchain.pem):
      // once.
      const id = `${cred.token ? "token" : "cert"}|${who}|${notAfter.getTime()}`;
      if (seen.has(id)) continue;
      seen.add(id);
      const expired = notAfter.getTime() <= ctx.now.getTime();
      findings.push({
        key: `${cred.key}: ${cred.what}`,
        message: `${cred.what} (key ${cred.key}) ${expired ? "expired" : "expires"} ${utc(notAfter)}${who ? `: ${who}` : ""}`,
        severity,
        since: expired ? notAfter : undefined,
        details: { notAfter: notAfter.toISOString(), subject: who },
      });
    }
    return findings;
  },
});
