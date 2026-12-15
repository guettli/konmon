// Reports ConfigMaps with credentials in plain text, found by their format.
//
// Formats: private keys (PEM, PGP, base64-encoded PEM such as the
// client-key-data of a kubeconfig; not certificates), JSON Web Tokens, GitHub, GitLab and Slack tokens, Slack
// webhooks, AWS access key IDs, Rancher tokens, passwords in URLs and
// command line flags like --password=... in a config file. Everyone who may
// read ConfigMaps (a read-only role, a dump, a backup) gets the credential.
// Move it into a Secret and rotate it. Findings never contain the value.
//
// Off by default: it makes konmon store all ConfigMaps in its database,
// which grows with many or large ConfigMaps (Helm charts, dashboards).
// Enable it with --enable-check credential-in-configmap. The detection is
// the same in credential-in-plain-text.ts: change both.
import { defineCheck, Finding, KubeObject } from "konmon";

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

function configMapFindings(cm: KubeObject): Finding[] {
  const findings: Finding[] = [];
  for (const [key, value] of Object.entries(cm.data ?? {})) {
    const what = typeof value === "string" ? credentialFormat(value) : undefined;
    if (!what) continue;
    findings.push({
      key: `data/${key}`,
      message: `key ${key} holds a credential in plain text (${what})`,
      details: { field: `data.${key}` },
    });
  }
  return findings;
}

export default defineCheck({
  name: "credential-in-configmap",
  enabled: false,
  match: { resources: ["configmaps"] },
  check(cm) {
    return configMapFindings(cm);
  },
});
