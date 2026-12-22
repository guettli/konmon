// Reports cert-manager Certificates which expire soon (status.notAfter) but
// should have been renewed. cert-manager renews at status.renewalTime (by
// default at 2/3 of the lifetime: 30 days before for a 90 day Let's
// Encrypt certificate), so nothing is reported before that. The message
// adds the Ready condition, which usually says why the renewal failed.
//
// The thresholds are the same in all *-expires-soon checks
// (expirySeverity): warning once 75% of the lifetime (notBefore to
// notAfter) has passed and at most 30 days are left, critical once 85% has
// passed and at most 7 days are left, or when expired. The percentage keeps
// short-lived credentials which are renewed on time quiet, the days keep a
// 10-year CA quiet for years. Set them for all these checks at once with
// --check-param '*-expires-soon.warningPercent=80'.
import { defineCheck, expirySeverity, parseTime } from "konmon";

// utc formats a time stably: the message must not change from one
// evaluation to the next.
function utc(t: Date): string {
  return t.toISOString().slice(0, 16).replace("T", " ") + " UTC";
}

export default defineCheck({
  name: "certificate-expires-soon",
  match: { resources: ["certificates.cert-manager.io"] },
  params: { warningPercent: 75, warningDays: 30, criticalPercent: 85, criticalDays: 7 },
  check(cert, ctx) {
    const notAfter = parseTime(cert.status?.notAfter);
    if (!notAfter || cert.metadata.deletionTimestamp) return [];
    const renewal = parseTime(cert.status?.renewalTime);
    if (renewal && renewal.getTime() > ctx.now.getTime()) return [];
    const severity = expirySeverity(parseTime(cert.status?.notBefore), notAfter, ctx.now, ctx.params);
    if (!severity) return [];
    const expired = notAfter.getTime() <= ctx.now.getTime();
    let message = `certificate ${expired ? "expired" : "expires"} ${utc(notAfter)}`;
    if (renewal) message += `, renewal was due ${utc(renewal)}`;
    const ready = (cert.status?.conditions ?? []).find((c: any) => c.type === "Ready");
    if (ready && ready.status !== "True") {
      // Like the conditions check: "Ready=False Reason: message", the
      // message quoted only if it has a control character (a line break).
      const reason = typeof ready.reason === "string" ? ready.reason : "";
      const text = typeof ready.message === "string" ? ready.message.trim() : "";
      const m = /[\x00-\x1f\x7f]/.test(text) ? JSON.stringify(text) : text;
      message += `; Ready=${ready.status}${reason ? " " + reason : ""}${m ? ": " + m : ""}`;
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
