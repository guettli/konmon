// Reports hosts of an Ingress, a Gateway listener or a Traefik IngressRoute
// which the certificate in their TLS Secret does not cover: browsers and clients reject the
// connection although the certificate is valid. Typical: a host was added
// to the Ingress, but not to the certificate (a hand-made Secret, a
// cert-manager Certificate with its own dnsNames), or two Ingresses share
// a Secret.
//
// Only the subjectAltName DNS names count (clients ignore the common name
// since 2017); "*.example.com" covers "a.example.com", not
// "a.b.example.com" nor "example.com". A TLS entry without hosts or Secret
// (the default certificate of the controller) and a Passthrough listener
// are not checked. The hosts of an IngressRoute are the Host(`...`) rules
// of its routes (HostRegexp is not checked); one which gets its certificate
// from a certResolver (ACME) is not checked. konmon reads the certificates of Secrets every
// --credentials-interval (10m); a finding fires after 30 minutes, so a
// certificate which cert-manager reissues for a new host is not reported.
import { defineCheck, Credential, Finding, KubeObject } from "konmon";

// The hosts of the Host(`a`) and Host(`a`, `b`) rules of a Traefik match.
function traefikHosts(match: unknown): string[] {
  if (typeof match !== "string") return [];
  const hosts: string[] = [];
  for (const m of match.matchAll(/(?:^|[^A-Za-z])Host\(([^)]*)\)/g)) {
    for (const q of m[1].matchAll(/`([^`]*)`/g)) hosts.push(q[1]);
  }
  return hosts;
}

function covers(names: readonly string[], host: string): boolean {
  const h = host.toLowerCase().replace(/\.$/, "");
  for (const raw of names) {
    const n = raw.toLowerCase().replace(/\.$/, "");
    if (n === h) return true;
    if (n.startsWith("*.") && !h.startsWith("*.")) {
      const dot = h.indexOf(".");
      if (dot > 0 && h.slice(dot + 1) === n.slice(2)) return true;
    }
  }
  return false;
}

export default defineCheck({
  name: "tls-host-mismatch",
  match: {
    resources: [
      "ingresses.networking.k8s.io",
      "gateways.gateway.networking.k8s.io",
      "ingressroutes.traefik.io",
      "ingressroutes.traefik.containo.us",
    ],
  },
  reads: ["secrets"],
  uses: ["credentials"],
  forSeconds: 1800,
  check(obj, ctx) {
    if (obj.metadata.deletionTimestamp || !ctx.has("secrets")) return [];
    const ns = obj.metadata.namespace ?? "";
    // Secret (namespace/name) -> hosts which use it.
    const uses = new Map<string, { namespace: string; name: string; hosts: Set<string> }>();
    const use = (namespace: string, name: string | undefined, hosts: readonly (string | undefined)[]) => {
      if (!name) return;
      const k = `${namespace}/${name}`;
      const u = uses.get(k) ?? { namespace, name, hosts: new Set<string>() };
      for (const h of hosts) if (h) u.hosts.add(h);
      uses.set(k, u);
    };
    if (ctx.resource.resource === "ingresses") {
      for (const tls of obj.spec?.tls ?? []) use(ns, tls.secretName, tls.hosts ?? []);
    } else if (ctx.resource.resource === "ingressroutes") {
      const hosts = (obj.spec?.routes ?? []).flatMap((r: any) => traefikHosts(r?.match));
      use(ns, obj.spec?.tls?.secretName, hosts);
    } else {
      for (const l of obj.spec?.listeners ?? []) {
        if (!l.tls || l.tls.mode === "Passthrough" || !l.hostname) continue;
        for (const ref of l.tls.certificateRefs ?? []) {
          if ((ref.group ?? "") !== "" || (ref.kind ?? "Secret") !== "Secret") continue;
          use(ref.namespace ?? ns, ref.name, [l.hostname]);
        }
      }
    }
    const findings: Finding[] = [];
    for (const u of uses.values()) {
      if (u.hosts.size === 0) continue;
      const secret: KubeObject | null = ctx.get("secrets", u.namespace, u.name);
      if (!secret) continue;
      const shown = u.namespace === ns ? u.name : `${u.namespace}/${u.name}`;
      const cred = (ctx.credentials(secret) as Credential[]).find((c) => c.key === "tls.crt");
      const leaf = cred?.certificates.find((c) => !c.isCA) ?? cred?.certificates[0];
      if (!leaf) continue;
      if (leaf.dnsNames.length === 0) {
        findings.push({
          key: shown,
          message: `the certificate in Secret ${shown} has no DNS names (subjectAltName): clients ignore the common name`,
          details: { subject: leaf.subject },
        });
        continue;
      }
      for (const host of [...u.hosts].sort()) {
        if (covers(leaf.dnsNames, host)) continue;
        findings.push({
          key: `${shown} ${host}`,
          message: `host ${host} is not covered by the certificate in Secret ${shown}`,
          details: { dnsNames: leaf.dnsNames.join(",") },
        });
      }
    }
    return findings;
  },
});
