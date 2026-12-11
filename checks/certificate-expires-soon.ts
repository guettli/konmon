// Reports cert-manager Certificates which expire soon (status.notAfter) but
// should have been renewed: warning within 14 days, critical within 3 days
// or when expired. cert-manager renews at status.renewalTime (by default at
// 2/3 of the lifetime: 30 days before for a 90 day Let's Encrypt
// certificate), so nothing is reported before that. For short-lived
// certificates the thresholds shrink with the lifetime (notBefore to
// notAfter): warning in the last third, critical in the last tenth, so a
// 24h certificate which is renewed on time never shows up. The message adds
// the Ready condition, which usually says why the renewal failed.
import { defineCheck, parseTime } from "konmon";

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
  name: "certificate-expires-soon",
  match: { resources: ["certificates.cert-manager.io"] },
  params: { warningDays: 14, criticalDays: 3 },
  check(cert, ctx) {
    const notAfter = parseTime(cert.status?.notAfter);
    if (!notAfter || cert.metadata.deletionTimestamp) return [];
    const renewal = parseTime(cert.status?.renewalTime);
    if (renewal && renewal.getTime() > ctx.now.getTime()) return [];
    const severity = due(
      parseTime(cert.status?.notBefore),
      notAfter,
      ctx.now,
      ctx.params.warningDays,
      ctx.params.criticalDays,
    );
    if (!severity) return [];
    const expired = notAfter.getTime() <= ctx.now.getTime();
    let message = `certificate ${expired ? "expired" : "expires"} ${utc(notAfter)}`;
    if (renewal) message += `, renewal was due ${utc(renewal)}`;
    const ready = (cert.status?.conditions ?? []).find((c: any) => c.type === "Ready");
    if (ready && ready.status !== "True") {
      message += `: Ready=${ready.status} ${ready.reason ?? ""} ${JSON.stringify(ready.message ?? "")}`.trimEnd();
    }
    return [
      {
        key: "expiry",
        message,
        severity,
        since: expired ? notAfter : undefined,
        details: { notAfter: notAfter.toISOString(), secretName: cert.spec?.secretName ?? "" },
      },
    ];
  },
});
