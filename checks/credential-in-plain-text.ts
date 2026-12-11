// Reports credentials in plain text outside of Secrets: literal values of
// environment variables with a credential name (CATTLE_TOKEN, DB_PASSWORD,
// API_KEY) and command line flags like --password=..., in containers of
// Pods and workloads, and credentials with an unmistakable format in the
// env, args and command of containers: private keys
// (PEM, PGP, base64-encoded PEM), JSON Web Tokens, GitHub, GitLab and Slack
// tokens, Slack webhooks, AWS access key IDs, Rancher tokens and passwords
// in URLs (credential-in-configmap checks ConfigMaps). Everyone who may
// read the object (a read-only role, a dump, a
// backup, konmon's database) gets the credential. Move it into a Secret
// (valueFrom.secretKeyRef, envFrom, a volume) and rotate it. Findings never
// contain the value.
//
// A credential name ends in TOKEN, PASSWORD, PASSWD, PASS, SECRET, APIKEY,
// PASSPHRASE, or API_KEY, ACCESS_KEY, PRIVATE_KEY, SECRET_KEY, AUTH_KEY,
// MASTER_KEY, ENCRYPTION_KEY, SIGNING_KEY (camelCase too: dbPassword).
// Names which only refer to a credential (TOKEN_FILE, SECRET_NAME,
// PASSWORD_MIN_LENGTH) and values which are references ($(VAR), ${VAR}),
// paths, numbers or only lowercase words with hyphens (a Secret's name, a
// mode like "experimental") are not reported. The rules of
// `kubenorm norm --redact-secrets`, a bit stricter.
//
// Pods of a workload, ReplicaSets of a Deployment and Jobs of a CronJob
// are reported via the workload. The detection is the same in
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

// isCredentialValue reports whether a value of a credential name looks
// like a credential: not a reference, a path, a boolean or a number, and not
// only lowercase words with hyphens, which names a Secret
// (--cache-secret my-secret) or a mode (SETUP_TOKEN=experimental). Stricter
// than kubenorm, which redacts these too: a check must not cry wolf.
function isCredentialValue(v: string): boolean {
  if (v === "" || v === "REDACTED" || v.startsWith("$(") || v.startsWith("${") || v.startsWith("/")) return false;
  return !/^[0-9]+$/.test(v) && !/^[a-z]+(-[a-z]+)*$/.test(v);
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
const flagValue = /(?:^|[\s"'[,])--?([A-Za-z][A-Za-z0-9_.-]*)=([^\s"',\]}]+)/g;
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
    const pw = m[1];
    if (pw !== "REDACTED" && !pw.startsWith("${") && !pw.startsWith("$(") && !/^[0-9]+$/.test(pw)) {
      return "password in a URL";
    }
  }
  for (const m of matches(flagValue, s)) {
    if (isCredentialName(m[1]) && isCredentialValue(m[2])) return `flag --${m[1]}`;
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
      let what: string | undefined;
      if (isCredentialName(name) && isCredentialValue(value)) what = "a credential name";
      else if (value) what = credentialFormat(value);
      if (!what) continue;
      findings.push({
        key: `${c.name}/env/${name}`,
        container: c.name,
        message: `container ${c.name}: env ${name} holds a credential in plain text (${what})`,
        details: { field: `env ${name}` },
      });
    }
    const args = [...(c.command ?? []), ...(c.args ?? [])].map((a: unknown) => String(a));
    for (let i = 0; i < args.length; i++) {
      let what = credentialFormat(args[i]);
      const flag = /^--?([A-Za-z][A-Za-z0-9_.-]*)$/.exec(args[i]);
      if (!what && flag && i + 1 < args.length && isCredentialName(flag[1])) {
        const next = args[i + 1];
        if (!next.startsWith("-") && isCredentialValue(next)) what = `flag ${args[i]}`;
      }
      if (!what) continue;
      findings.push({
        key: `${c.name}/args/${i}`,
        container: c.name,
        message: `container ${c.name}: an argument holds a credential in plain text (${what})`,
        details: { field: `command/args[${i}]` },
      });
    }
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
