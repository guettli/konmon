// Reports certificates in ConfigMaps which expire soon: CA bundles
// (kube-root-ca.crt, trust-manager Bundles, istio-ca-root-cert, the CAs of
// an application), certificate chains, in data (PEM) and binaryData (PEM
// or DER). In a chain (a leaf first) the leaf counts; a bundle (a
// self-signed CA first) counts as long as its longest-living CA which is
// valid already, so a trust store with hundreds of public CAs is quiet
// while one of them expires. The same certificate in several keys is
// reported once. A ConfigMap which is copied into many namespaces
// (kube-root-ca.crt, trust-manager targets) is reported once: in
// kube-system if it is there, else in the first namespace by name. Note: a
// trust store which mixes public CAs with a private one (trust-manager with
// useDefaultCAs) counts as long as its longest-living CA: the private CA
// expiring is not reported. ConfigMaps are checked from memory and not
// stored in konmon's database (store: false).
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
  return value.startsWith("LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS") || value.startsWith("MI");
}

export default defineCheck({
  name: "configmap-certificate-expires-soon",
  match: { resources: ["configmaps"] },
  reads: ["namespaces"],
  // ConfigMaps are checked from memory, not stored: many are large
  // (dashboards, Helm charts) or change every few seconds (status and
  // leader-election ConfigMaps), and some hold credentials.
  store: false,
  // Certificates expire in days: parsing them every evaluation would cost
  // CPU for nothing.
  intervalSeconds: 600,
  params: { warningPercent: 75, warningDays: 30, criticalPercent: 85, criticalDays: 7 },
  check(cm, ctx) {
    if (cm.metadata.deletionTimestamp) return [];
    const own = cm.metadata.namespace ?? "";
    const name = cm.metadata.name;
    let others: string[] | undefined;
    // isCopy reports whether the ConfigMap of the same name in namespace ns
    // has the same value: it reports the certificate.
    const isCopy = (ns: string, field: string, key: string, value: string): boolean => {
      if (!ctx.coversNamespace(ns)) return false;
      const other = ctx.get("configmaps", ns, name);
      return !!other && !other.metadata.deletionTimestamp && other[field]?.[key] === value;
    };
    // copied reports whether a copy in a namespace which comes first
    // (kube-system, then by name) reports the certificate.
    const copied = (field: string, key: string, value: string): boolean => {
      if (own === "kube-system") return false;
      if (isCopy("kube-system", field, key, value)) return true;
      // Without the namespaces, only kube-system is known to come first.
      if (!ctx.has("namespaces")) return false;
      others ??= ctx
        .list("namespaces")
        .map((ns: KubeObject) => ns.metadata.name as string)
        .filter((ns) => ns < own && ns !== "kube-system");
      return others.some((ns) => isCopy(ns, field, key, value));
    };
    const findings: Finding[] = [];
    const seen = new Set<string>();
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
