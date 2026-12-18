// Reports certificates in ConfigMaps which expire soon: CA bundles
// (kube-root-ca.crt, trust-manager Bundles, istio-ca-root-cert, the CAs of
// an application), certificate chains, in data (PEM) and binaryData (PEM
// or DER). In a chain (a leaf first) the leaf counts; a bundle (a
// self-signed CA first) counts as long as its longest-living CA which is
// valid already, so a trust store with hundreds of public CAs is quiet
// while one of them expires. The same certificate in several keys is
// reported once. A ConfigMap which is copied into many namespaces
// (kube-root-ca.crt, trust-manager targets) is reported once: in
// kube-system if it is there, else in the first namespace by name.
//
// The thresholds are the same in all *-expires-soon checks
// (expirySeverity): warning once 75% of the lifetime (notBefore to
// notAfter) has passed and at most 30 days are left, critical once 85% has
// passed and at most 7 days are left, or when expired. The percentage keeps
// short-lived credentials which are renewed on time quiet, the days keep a
// 10-year CA quiet for years. Set them for all these checks at once with
// --check-param '*-expires-soon.warningPercent=80'.
import { defineCheck, expirySeverity, type Certificate, type Finding, type KubeObject } from "konmon";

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

// mayHoldCertificate is a cheap test before parsing: ConfigMaps hold
// dashboards and configs of megabytes.
function mayHoldCertificate(field: "data" | "binaryData", value: string): boolean {
  if (field === "data") return value.includes("-----BEGIN CERTIFICATE-----");
  // base64 of PEM ("-----BEGIN CERTIFICATE") or of DER (a SEQUENCE).
  return value.startsWith("LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS") || value.startsWith("MII");
}

// namespaceOrder sorts kube-system first, then by name.
function namespaceOrder(a: string, b: string): number {
  if (a === b) return 0;
  if (a === "kube-system") return -1;
  if (b === "kube-system") return 1;
  return a < b ? -1 : 1;
}

export default defineCheck({
  name: "configmap-certificate-expires-soon",
  match: { resources: ["configmaps"] },
  reads: ["namespaces"],
  params: { warningPercent: 75, warningDays: 30, criticalPercent: 85, criticalDays: 7 },
  check(cm, ctx) {
    if (cm.metadata.deletionTimestamp) return [];
    const findings: Finding[] = [];
    const seen = new Set<string>();
    let earlier: string[] | undefined;
    // copied reports whether the same value is in a ConfigMap of the same
    // name in a namespace which comes first: that one reports it.
    const copied = (field: string, key: string, value: string): boolean => {
      if (!earlier) {
        earlier = ctx
          .list("namespaces")
          .map((ns: KubeObject) => ns.metadata.name as string)
          .filter((ns) => namespaceOrder(ns, cm.metadata.namespace ?? "") < 0 && ctx.coversNamespace(ns))
          .sort(namespaceOrder);
      }
      return earlier.some((ns) => ctx.get("configmaps", ns, cm.metadata.name)?.[field]?.[key] === value);
    };
    for (const field of ["data", "binaryData"] as const) {
      const entries = Object.entries((cm[field] ?? {}) as Record<string, unknown>).sort(([a], [b]) =>
        a < b ? -1 : a > b ? 1 : 0,
      );
      for (const [key, value] of entries) {
        if (typeof value !== "string" || !mayHoldCertificate(field, value)) continue;
        const c = relevant(ctx.certificates(value), ctx.now);
        if (!c) continue;
        const severity = expirySeverity(c.notBefore, c.notAfter, ctx.now, ctx.params);
        if (!severity) continue;
        // The same certificate in several keys (ca.crt, ca-bundle.pem):
        // once.
        const id = `${c.subject}|${c.issuer}|${c.notAfter.getTime()}`;
        if (seen.has(id)) continue;
        seen.add(id);
        if (copied(field, key, value)) continue;
        const expired = c.notAfter.getTime() <= ctx.now.getTime();
        findings.push({
          key: `${field}/${key}`,
          message: `certificate (key ${key}) ${expired ? "expired" : "expires"} ${utc(c.notAfter)}: ${c.subject}`,
          severity,
          since: expired ? c.notAfter : undefined,
          details: { notAfter: c.notAfter.toISOString(), subject: c.subject, issuer: c.issuer },
        });
      }
    }
    return findings;
  },
});
