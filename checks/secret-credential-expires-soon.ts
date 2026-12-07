// Reports certificates and tokens in Secrets which expire soon: TLS
// Secrets, CA bundles, kubeconfigs (client certificates, tokens and CAs:
// Cluster API, tools which deploy to another cluster), the credentials of
// Argo CD clusters, and JWTs with an expiry time. Warning within 14 days,
// critical within 3 days or when expired; for short-lived credentials the
// thresholds shrink with the lifetime (the last third, the last tenth), so
// a token or certificate which is renewed on time never shows up. A token
// without an issue time (iat, nbf) is reported only when it has expired:
// its lifetime is not known. In a chain (a leaf first) the leaf counts; a
// bundle (a self-signed CA first) counts as long as its longest-living CA
// which is valid already. The same certificate in several keys is reported
// once. Secrets which cert-manager manages are left to
// certificate-expires-soon.
//
// konmon reads the data of Secrets only to find these (in Go, every
// --credentials-interval); the check sees the expiry times, subjects and
// issuers, never the data. Helm release Secrets and service account token
// Secrets are not read.
import { defineCheck, type Certificate, type Credential, type Finding } from "konmon";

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

// relevant picks the certificate which counts: of a chain (the first is
// a leaf) the leaf; of a bundle (the first is a self-signed CA) the
// longest-living CA which is valid already.
function relevant(certs: readonly Certificate[], now: Date): Certificate | undefined {
  if (certs.length <= 1) return certs[0];
  const first = certs[0];
  if (!first.isCA && first.subject !== first.issuer) return first;
  const valid = certs.filter((c) => c.notBefore.getTime() <= now.getTime());
  const pool = valid.length > 0 ? valid : certs;
  return pool.reduce((a, b) => (b.notAfter.getTime() > a.notAfter.getTime() ? b : a));
}

export default defineCheck({
  name: "secret-credential-expires-soon",
  match: { resources: ["secrets"] },
  uses: ["credentials"],
  params: { warningDays: 14, criticalDays: 3 },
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
        const c = relevant(cred.certificates, ctx.now);
        if (!c) continue;
        notBefore = c.notBefore;
        notAfter = c.notAfter;
        who = c.subject;
      }
      const severity = due(notBefore, notAfter, ctx.now, ctx.params.warningDays, ctx.params.criticalDays);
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
