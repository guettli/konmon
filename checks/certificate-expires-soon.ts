// Reports cert-manager Certificates which expire soon (status.notAfter):
// warning within 14 days, critical within 3 days or when expired.
// cert-manager renews at 2/3 of the lifetime (30 days before for a 90 day
// Let's Encrypt certificate), so a certificate this close to its end was
// not renewed: the message adds the Ready condition, which usually says
// why, and when the renewal was due.
import { defineCheck, parseTime } from "konmon";

const day = 24 * 3600 * 1000;

// left formats the time until notAfter: "in 5 days", "in 7 hours",
// "3 days ago".
function left(ms: number): string {
  const abs = Math.abs(ms);
  const n = abs >= 2 * day ? Math.floor(abs / day) : Math.floor(abs / 3600000);
  const unit = abs >= 2 * day ? "days" : n === 1 ? "hour" : "hours";
  return ms >= 0 ? `in ${n} ${unit}` : `${n} ${unit} ago`;
}

export default defineCheck({
  name: "certificate-expires-soon",
  match: { resources: ["certificates.cert-manager.io"] },
  params: { warningDays: 14, criticalDays: 3 },
  check(cert, ctx) {
    const notAfter = parseTime(cert.status?.notAfter);
    if (!notAfter) return [];
    const ms = notAfter.getTime() - ctx.now.getTime();
    if (ms > ctx.params.warningDays * day) return [];
    const date = notAfter.toISOString().slice(0, 10);
    let message = ms < 0 ? `certificate expired ${left(ms)} (${date})` : `certificate expires ${left(ms)} (${date})`;
    const renewal = parseTime(cert.status?.renewalTime);
    if (renewal && renewal.getTime() < ctx.now.getTime()) {
      message += `, renewal was due ${renewal.toISOString().slice(0, 10)}`;
    }
    const ready = (cert.status?.conditions ?? []).find((c: any) => c.type === "Ready");
    if (ready && ready.status !== "True") {
      message += `: Ready=${ready.status} ${ready.reason ?? ""} ${JSON.stringify(ready.message ?? "")}`.trimEnd();
    }
    return [
      {
        key: "expiry",
        message,
        severity: ms <= ctx.params.criticalDays * day ? "critical" : "warning",
        details: { notAfter: notAfter.toISOString(), secretName: cert.spec?.secretName ?? "" },
      },
    ];
  },
});
