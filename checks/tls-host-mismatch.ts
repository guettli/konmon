// Reports hosts of an Ingress, a Gateway listener or a Traefik IngressRoute
// which the certificate in their TLS Secret does not cover: the server
// falls back to another (its default) certificate, which clients usually
// reject. Typical: a host was added to the Ingress, but not to the
// certificate (a hand-made Secret, a cert-manager Certificate with its own
// dnsNames), or two Ingresses share a Secret.
//
// Only the subjectAltName DNS names count (clients ignore the common name);
// "*.example.com" covers "a.example.com", not "a.b.example.com" nor
// "example.com". The certificate is the first one in tls.crt, the one
// servers send. A TLS entry without hosts or Secret (the default
// certificate of the controller) is not checked.
//
// Gateway: a listener picks among its certificateRefs by SNI, so one of
// them must cover its hostname; a Secret in another namespace counts only
// with a ReferenceGrant. Passthrough listeners and listeners without a
// hostname are not checked.
//
// Traefik: the hosts are the Host(`...`) and HostHeader rules of the routes
// (not negated ones, not HostRegexp, not IP addresses). Traefik picks any
// certificate of its TLS store by SNI, so a host is fine when the Secret of
// any IngressRoute or the default certificate of the TLSStore "default"
// covers it. One which gets its certificate from a certResolver (ACME) is
// not checked.
//
// konmon reads the certificates of Secrets every --credentials-interval;
// with the default (10m) a finding fires after 30 minutes, so a
// certificate which cert-manager reissues for a new host is not reported.
import { defineCheck, Context, Credential, Finding, KubeObject } from "konmon";

type Ref = { namespace: string; name: string };
type Leaf = { subject: string; dnsNames: readonly string[] };

const traefikGroups = ["traefik.io", "traefik.containo.us"];
const referenceGrants = "referencegrants.gateway.networking.k8s.io";

// The hosts of the Host and HostHeader rules of a Traefik match:
// Host(`a`), Host(`a`, `b`) (Traefik v2), Host("a"); not !Host(...).
function traefikHosts(match: unknown): string[] {
  if (typeof match !== "string") return [];
  const hosts: string[] = [];
  for (const m of match.matchAll(/(!\s*)?(?<![A-Za-z])Host(?:Header)?\(([^)]*)\)/g)) {
    if (m[1]) continue;
    for (const q of m[2].matchAll(/`([^`]*)`|"([^"]*)"/g)) {
      const host = (q[1] ?? q[2]).replace(/:\d+$/, "");
      // IP addresses are not DNS names; the certificate has them as IP SANs.
      if (host && !/^[\d.]+$/.test(host) && !host.includes(":")) hosts.push(host);
    }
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

// The certificate a Secret serves (the first in tls.crt); null if the
// Secret does not exist or has none.
function leaf(ctx: Context<unknown>, ref: Ref): Leaf | null {
  const secret: KubeObject | null = ctx.get("secrets", ref.namespace, ref.name);
  if (!secret) return null;
  const cred = (ctx.credentials(secret) as Credential[]).find((c) => c.key === "tls.crt");
  return cred?.certificates[0] ?? null;
}

// Whether a ReferenceGrant allows a Gateway in ns to use the Secret.
function granted(ctx: Context<unknown>, ns: string, ref: Ref): boolean {
  if (!ctx.has(referenceGrants)) return false;
  return ctx
    .list(referenceGrants, { namespace: ref.namespace })
    .some(
      (g) =>
        (g.spec?.from ?? []).some(
          (f: any) => f?.group === "gateway.networking.k8s.io" && f?.kind === "Gateway" && f?.namespace === ns,
        ) &&
        (g.spec?.to ?? []).some(
          (t: any) => (t?.group ?? "") === "" && t?.kind === "Secret" && (!t?.name || t.name === ref.name),
        ),
    );
}

// The certificates of Traefik's TLS store: the Secrets of all
// IngressRoutes and the default certificate of the TLSStore "default".
function traefikStore(ctx: Context<unknown>): Ref[] {
  const refs: Ref[] = [];
  for (const g of traefikGroups) {
    const routes = `ingressroutes.${g}`;
    if (ctx.has(routes)) {
      for (const r of ctx.list(routes)) {
        const name = r.spec?.tls?.secretName;
        if (name) refs.push({ namespace: r.metadata.namespace ?? "", name });
      }
    }
    const stores = `tlsstores.${g}`;
    if (ctx.has(stores)) {
      for (const s of ctx.list(stores)) {
        const name = s.spec?.defaultCertificate?.secretName;
        if (s.metadata.name === "default" && name) refs.push({ namespace: s.metadata.namespace ?? "", name });
      }
    }
  }
  return refs;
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
  reads: ["secrets", referenceGrants, "tlsstores.traefik.io", "tlsstores.traefik.containo.us"],
  uses: ["credentials"],
  forSeconds: 1800,
  check(obj, ctx) {
    if (obj.metadata.deletionTimestamp || !ctx.has("secrets")) return [];
    const ns = obj.metadata.namespace ?? "";
    // Hosts and the Secrets of which one must cover each.
    const needs: { hosts: string[]; refs: Ref[] }[] = [];
    const kind = ctx.resource.resource;
    if (kind === "ingresses") {
      for (const tls of obj.spec?.tls ?? []) {
        if (tls?.secretName) needs.push({ hosts: tls.hosts ?? [], refs: [{ namespace: ns, name: tls.secretName }] });
      }
    } else if (kind === "ingressroutes") {
      const name = obj.spec?.tls?.secretName;
      const hosts = (obj.spec?.routes ?? []).flatMap((r: any) => traefikHosts(r?.match));
      if (name) needs.push({ hosts, refs: [{ namespace: ns, name }] });
    } else {
      for (const l of obj.spec?.listeners ?? []) {
        if (!l?.tls || l.tls.mode === "Passthrough" || !l.hostname) continue;
        const refs: Ref[] = [];
        for (const ref of l.tls.certificateRefs ?? []) {
          if ((ref.group ?? "") !== "" || (ref.kind ?? "Secret") !== "Secret" || !ref.name) continue;
          const r = { namespace: ref.namespace ?? ns, name: ref.name };
          if (r.namespace !== ns && !granted(ctx, ns, r)) continue;
          refs.push(r);
        }
        needs.push({ hosts: [l.hostname], refs });
      }
    }
    const findings: Finding[] = [];
    const shown = (r: Ref) => (r.namespace === ns ? r.name : `${r.namespace}/${r.name}`);
    const leaves = new Map<string, Leaf | null>();
    const leafOf = (r: Ref) => {
      const k = `${r.namespace}/${r.name}`;
      if (!leaves.has(k)) leaves.set(k, leaf(ctx, r));
      return leaves.get(k) ?? null;
    };
    const reported = new Set<string>();
    let store: Ref[] | undefined;
    for (const need of needs) {
      const certs: { ref: Ref; leaf: Leaf }[] = [];
      for (const ref of need.refs) {
        const l = leafOf(ref);
        if (l) certs.push({ ref, leaf: l });
      }
      if (certs.length === 0) continue;
      for (const { ref, leaf: l } of certs) {
        const key = shown(ref);
        if (l.dnsNames.length > 0 || reported.has(key)) continue;
        reported.add(key);
        findings.push({
          key,
          message: `the certificate in Secret ${key} has no DNS names (subjectAltName): clients ignore the common name`,
          details: { subject: l.subject },
        });
      }
      // Without DNS names (reported above) no host is covered.
      if (certs.every((c) => c.leaf.dnsNames.length === 0)) continue;
      for (const host of [...new Set(need.hosts)].sort()) {
        if (certs.some((c) => covers(c.leaf.dnsNames, host))) continue;
        if (kind === "ingressroutes") {
          store ??= traefikStore(ctx);
          if (store.some((r) => covers(leafOf(r)?.dnsNames ?? [], host))) continue;
        }
        const names = certs.map((c) => shown(c.ref));
        const key = `${names.join(",")} ${host}`;
        if (reported.has(key)) continue;
        reported.add(key);
        findings.push({
          key,
          message:
            names.length === 1
              ? `host ${host} is not covered by the certificate in Secret ${names[0]}`
              : `host ${host} is not covered by the certificates in Secrets ${names.join(", ")}`,
          details: { dnsNames: [...new Set(certs.flatMap((c) => c.leaf.dnsNames))].join(",") },
        });
      }
    }
    return findings;
  },
});
