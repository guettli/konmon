// Reports credentials in plain text in the containers of Pods and
// workloads: env values and command line flags with a credential name, and
// credentials with an unmistakable format in env, args and command.
//
// Credential names: CATTLE_TOKEN, DB_PASSWORD, dbPassword, API_KEY, and
// flags like --password=... or --password VALUE. A name ends in TOKEN,
// PASSWORD, PASSWD, PASS, SECRET, APIKEY, PASSPHRASE, or API_KEY,
// ACCESS_KEY, PRIVATE_KEY, SECRET_KEY, AUTH_KEY, MASTER_KEY,
// ENCRYPTION_KEY, SIGNING_KEY. Names which only refer to a credential
// (TOKEN_FILE, SECRET_NAME, PASSWORD_MIN_LENGTH) are not reported, and
// neither are values which are references ($VAR, $(VAR), ${VAR}),
// placeholders ({{ ... }}, <...>, ****), paths, numbers, booleans, or names
// (lowercase words with hyphens, dots or digits: a Secret's name, a mode
// like "experimental"; but known default passwords like "admin" are). A
// credential name whose value comes from a ConfigMap (configMapKeyRef) is
// reported too.
//
// Formats: private keys (PEM, PGP, base64-encoded PEM), JSON Web Tokens,
// GitHub, GitLab and Slack tokens, Slack webhooks, AWS access key IDs,
// Rancher tokens and passwords in URLs. credential-in-configmap checks
// ConfigMaps for them.
//
// Everyone who may read the object (a read-only role, a dump, a backup,
// konmon's database) gets the credential. Move it into a Secret
// (valueFrom.secretKeyRef, envFrom, a volume) and rotate it. Findings never
// contain the value. The rules of `kubenorm norm --redact-secrets`, a bit
// stricter. Pods of a workload, ReplicaSets of a Deployment and Jobs of a
// CronJob are reported via the workload. The detection is the same in
// credential-in-configmap.ts: change both.
import { defineCheck, podSpec, Finding, KubeObject } from "konmon";

const credentialWords = new Set(["TOKEN", "PASSWORD", "PASSWD", "PASS", "SECRET", "APIKEY", "PASSPHRASE"]);
const credentialWordPairs = new Set([
  "API_KEY",
  "ACCESS_KEY",
  "PRIVATE_KEY",
  "SECRET_KEY",
  "AUTH_KEY",
  "MASTER_KEY",
  "ENCRYPTION_KEY",
  "SIGNING_KEY",
]);

function isCredentialName(name: string): boolean {
  const words = name
    .replace(/^[-_.]+|[-_.]+$/g, "")
    .replace(/([a-z0-9])([A-Z])/g, "$1_$2")
    .replace(/([A-Z]+)([A-Z][a-z])/g, "$1_$2")
    .toUpperCase()
    .split(/[-_.]+/);
  const last = words[words.length - 1];
  if (credentialWords.has(last)) return true;
  return words.length >= 2 && credentialWordPairs.has(words[words.length - 2] + "_" + last);
}

// Default passwords of images and charts: reported although they look like
// names.
const defaultPasswords = new Set([
  "admin",
  "changeme",
  "guest",
  "minioadmin",
  "password",
  "postgres",
  "prom-operator",
  "root",
  "secret",
]);

// isCredentialValue reports whether a value of a credential name looks
// like a credential: not a reference ($VAR, $(VAR), ${VAR}), a placeholder
// ({{ ... }}, <...>, ****), a path, a number or a boolean, and not a name:
// lowercase words with hyphens, dots or digits name a Secret
// (--cache-secret my-secret-2) or a mode (SETUP_TOKEN=experimental), unless
// it is a known default password. Stricter than kubenorm, which redacts
// these too: a check must not cry wolf.
function isCredentialValue(v: string): boolean {
  if (v === "" || v === "REDACTED" || /^(\$|\/|\{\{|<|\*+$)/.test(v)) return false;
  if (/^(true|false|yes|no|on|off)$/i.test(v) || /^[0-9]+$/.test(v)) return false;
  if (defaultPasswords.has(v)) return true;
  // One word (None, experimental), or lowercase words joined by - or .
  // (digits allowed then):
  // a long run of letters and digits without separator (a token) stays.
  return !/^[A-Za-z][a-z]+$/.test(v) && !/^[a-z0-9]+([-.][a-z0-9]+)+$/.test(v);
}

const formats: [string, RegExp][] = [
  ["private key", /-----BEGIN ([A-Z0-9]+ )*PRIVATE KEY( BLOCK)?-----/],
  ["JSON Web Token", /\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}/],
  ["GitHub token", /\b(gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})/],
  ["GitLab token", /\bglpat-[A-Za-z0-9_-]{20,}/],
  ["Slack token", /\bxox[abeprs]-[A-Za-z0-9-]{10,}/],
  ["Slack webhook", /hooks\.slack\.com\/services\/[A-Za-z0-9/]{20,}/],
  ["AWS access key ID", /\b(AKIA|ASIA)[0-9A-Z]{16}\b/],
  ["Rancher token", /\b(token|kubeconfig-u|kubeconfig-user)-[a-z0-9]{4,}:[a-z0-9]{40,}/],
];

const urlPassword = /[a-zA-Z][a-zA-Z0-9+.-]*:\/\/[^/\s:@"',?#]*:([^/\s"',?#]+)@/g;
const flagValue = /(?:^|[\s"'[,;])--?([A-Za-z][A-Za-z0-9_.-]*)=(?:"([^"]*)"|'([^']*)'|([^\s"',\]};]+))/g;
const pemBase64 = /LS0tLS1CRUdJTi[A-Za-z0-9+/=]+/g;

const b64 = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";

// decodeBase64 decodes the first characters of s (as many as make whole
// groups of four), as Latin-1 text: enough to read a PEM BEGIN line.
function decodeBase64(s: string, max: number): string {
  let out = "";
  const n = Math.min(s.length, max) - (Math.min(s.length, max) % 4);
  for (let i = 0; i < n; i += 4) {
    const v = [0, 1, 2, 3].map((j) => b64.indexOf(s[i + j]));
    if (v[0] < 0 || v[1] < 0) break;
    out += String.fromCharCode((v[0] << 2) | (v[1] >> 4));
    if (v[2] >= 0) out += String.fromCharCode(((v[1] & 15) << 4) | (v[2] >> 2));
    if (v[3] >= 0) out += String.fromCharCode(((v[2] & 3) << 6) | v[3]);
  }
  return out;
}

function matches(rx: RegExp, s: string): RegExpExecArray[] {
  const out: RegExpExecArray[] = [];
  rx.lastIndex = 0;
  for (let m = rx.exec(s); m; m = rx.exec(s)) out.push(m);
  return out;
}

// What kind of credential s holds, by format; undefined if none.
function credentialFormat(s: string): string | undefined {
  if (s.length < 8) return undefined;
  for (const [name, rx] of formats) {
    if (rx.test(s)) return name;
  }
  for (const m of matches(pemBase64, s)) {
    if (decodeBase64(m[0], 76).includes("PRIVATE KEY")) return "private key (base64)";
  }
  for (const m of matches(urlPassword, s)) {
    // user:password@ in a URL is a placeholder of documentation.
    if (m[1] !== "password" && isCredentialValue(m[1])) return "password in a URL";
  }
  for (const m of matches(flagValue, s)) {
    if (isCredentialName(m[1]) && isCredentialValue(m[2] ?? m[3] ?? m[4] ?? "")) return `flag --${m[1]}`;
  }
  return undefined;
}

function reportedViaOwner(obj: KubeObject, resource: string): boolean {
  const kinds: Record<string, string[]> = {
    pods: ["ReplicaSet", "StatefulSet", "DaemonSet", "Job"],
    replicasets: ["Deployment"],
    jobs: ["CronJob"],
  };
  return (obj.metadata.ownerReferences ?? []).some((r) => r.controller && (kinds[resource] ?? []).includes(r.kind));
}

function containerFindings(obj: KubeObject, resource: string): Finding[] {
  const spec = podSpec(obj, resource);
  const findings: Finding[] = [];
  const containers = [
    ...(spec?.initContainers ?? []),
    ...(spec?.containers ?? []),
    ...(spec?.ephemeralContainers ?? []),
  ];
  for (const c of containers) {
    for (const e of c.env ?? []) {
      const value = typeof e?.value === "string" ? e.value : "";
      const name = String(e?.name ?? "");
      const cmRef = e?.valueFrom?.configMapKeyRef;
      let what: string | undefined;
      if (isCredentialName(name) && isCredentialValue(value)) what = "a credential name";
      else if (isCredentialName(name) && cmRef) what = `a credential name, from ConfigMap ${cmRef.name}`;
      else if (value) what = credentialFormat(value);
      if (!what) continue;
      findings.push({
        key: `${c.name}/env/${name}`,
        container: c.name,
        message: `container ${c.name}: env ${name} holds a credential in plain text (${what})`,
        details: { field: `env.${name}` },
      });
    }
    // Keyed by the kind of credential, not the position: inserting an
    // argument does not resolve the finding and open a new one.
    for (const [field, list] of [
      ["command", c.command ?? []],
      ["args", c.args ?? []],
    ] as [string, unknown[]][]) {
      const args = list.map((a) => String(a));
      for (let i = 0; i < args.length; i++) {
        let what = credentialFormat(args[i]);
        const flag = /^--?([A-Za-z][A-Za-z0-9_.-]*)$/.exec(args[i]);
        if (!what && flag && i + 1 < args.length && isCredentialName(flag[1])) {
          const next = args[i + 1];
          if (!next.startsWith("-") && isCredentialValue(next)) what = `flag ${args[i]}`;
        }
        if (!what) continue;
        findings.push({
          key: `${c.name}/${field}/${what}`,
          container: c.name,
          message: `container ${c.name}: ${field} holds a credential in plain text (${what})`,
          details: { field: `${field}[${i}]` },
        });
      }
    }
  }
  // Two credentials of one kind in one list (two URLs in a script, a
  // duplicate env name) need distinct keys.
  const seen = new Map<string, number>();
  for (const f of findings) {
    const n = (seen.get(f.key!) ?? 0) + 1;
    seen.set(f.key!, n);
    if (n > 1) f.key = `${f.key}#${n}`;
  }
  return findings;
}

export default defineCheck({
  name: "credential-in-plain-text",
  match: {
    resources: [
      "pods",
      "deployments.apps",
      "statefulsets.apps",
      "daemonsets.apps",
      "replicasets.apps",
      "jobs.batch",
      "cronjobs.batch",
    ],
  },
  check(obj, ctx) {
    if (reportedViaOwner(obj, ctx.resource.resource)) return [];
    return containerFindings(obj, ctx.resource.resource);
  },
});
