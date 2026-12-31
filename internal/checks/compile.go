package checks

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
	"github.com/evanw/esbuild/pkg/api"
)

// Source is the code of one check file (TypeScript or JavaScript).
type Source struct {
	// Path is used for error messages and decides the loader: .ts or .js.
	Path string
	Code string
	// Doc is NAME.md next to the check file, empty if there is none.
	Doc string
}

const globalName = "__konmonCheck"

// runtimeModule is the JavaScript side of `import ... from "konmon"`. The
// types are in konmon.d.ts.
const runtimeModule = `
export function defineCheck(check) { return check; }
const rfc3339 = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/;
export function parseTime(s) {
  if (typeof s !== "string" || !rfc3339.test(s)) return undefined;
  const d = new Date(s);
  return isNaN(d.getTime()) ? undefined : d;
}
export function matchesSelector(labels, selector) {
  if (selector == null) return false;
  labels = labels || {};
  const ml = selector.matchLabels || {};
  for (const k of Object.keys(ml)) if (labels[k] !== ml[k]) return false;
  for (const e of selector.matchExpressions || []) {
    const has = Object.prototype.hasOwnProperty.call(labels, e.key);
    const values = e.values || [];
    switch (e.operator) {
      case "In": if (!has || !values.includes(labels[e.key])) return false; break;
      case "NotIn": if (has && values.includes(labels[e.key])) return false; break;
      case "Exists": if (!has) return false; break;
      case "DoesNotExist": if (has) return false; break;
      default: return false;
    }
  }
  return true;
}
export function isEmptySelector(selector) {
  return selector != null && Object.keys(selector.matchLabels || {}).length === 0 && (selector.matchExpressions || []).length === 0;
}
const workloadPaths = {
  pods: ["spec"],
  deployments: ["spec", "template", "spec"],
  statefulsets: ["spec", "template", "spec"],
  daemonsets: ["spec", "template", "spec"],
  replicasets: ["spec", "template", "spec"],
  replicationcontrollers: ["spec", "template", "spec"],
  jobs: ["spec", "template", "spec"],
  cronjobs: ["spec", "jobTemplate", "spec", "template", "spec"],
  rollouts: ["spec", "template", "spec"],
};
export function podSpec(obj, resource) {
  const p = workloadPaths[resource];
  if (!p) return undefined;
  let v = obj;
  for (const k of p) { if (v == null) return undefined; v = v[k]; }
  return v == null ? undefined : v;
}
const quantityRe = /^([+-]?(?:\d+\.?\d*|\.\d+))(?:(Ki|Mi|Gi|Ti|Pi|Ei|n|u|m|k|M|G|T|P|E)|([eE][+-]?\d+))?$/;
const binarySuffix = { Ki: 2 ** 10, Mi: 2 ** 20, Gi: 2 ** 30, Ti: 2 ** 40, Pi: 2 ** 50, Ei: 2 ** 60 };
const decimalSuffix = { n: -9, u: -6, m: -3, k: 3, M: 6, G: 9, T: 12, P: 15, E: 18 };
export function parseQuantity(v) {
  if (typeof v === "number") return isFinite(v) ? v : undefined;
  if (typeof v !== "string") return undefined;
  const m = quantityRe.exec(v.trim());
  if (!m) return undefined;
  if (m[3]) return Number(v.trim());
  const n = Number(m[1]);
  if (!m[2]) return n;
  if (binarySuffix[m[2]]) return n * binarySuffix[m[2]];
  // The power of ten applied to the digits: Number("100e-6") is 0.0001,
  // while 100 * 1e-6 is 0.00009999999999999999 and reads badly in a message.
  return Number(m[1] + "e" + decimalSuffix[m[2]]);
}
const byteUnits = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];
export function formatBytes(n) {
  let i = 0;
  while (n >= 1024 && i < byteUnits.length - 1) { n /= 1024; i++; }
  return (i === 0 ? String(Math.round(n)) : n.toFixed(1)) + " " + byteUnits[i];
}
export function formatUTC(t) {
  return t.toISOString().slice(0, 16).replace("T", " ") + " UTC";
}
function containerRequest(c, r) {
  const res = (c && c.resources) || {};
  const v = parseQuantity((res.requests || {})[r]);
  if (v !== undefined) return v;
  return parseQuantity((res.limits || {})[r]) || 0;
}
export function podRequests(spec) {
  const result = { cpu: 0, memory: 0 };
  if (spec == null) return result;
  for (const r of ["cpu", "memory"]) {
    let app = 0, sidecars = 0, init = 0;
    for (const c of spec.initContainers || []) {
      const v = containerRequest(c, r);
      if (c.restartPolicy === "Always") sidecars += v;
      else init = Math.max(init, v + sidecars);
    }
    for (const c of spec.containers || []) app += containerRequest(c, r);
    const podLevel = parseQuantity(((spec.resources || {}).requests || {})[r]);
    result[r] = (podLevel !== undefined ? podLevel : Math.max(app + sidecars, init)) + (parseQuantity((spec.overhead || {})[r]) || 0);
  }
  return result;
}
export function toleratesTaint(spec, taint) {
  return ((spec && spec.tolerations) || []).some((t) => {
    if (t.effect && t.effect !== taint.effect) return false;
    if (!t.key) return t.operator === "Exists";
    if (t.key !== taint.key) return false;
    return t.operator === "Exists" || (t.value || "") === (taint.value || "");
  });
}
function matchesNodeSelectorTerm(node, term) {
  const labels = (node.metadata && node.metadata.labels) || {};
  const exprs = [];
  for (const e of term.matchExpressions || []) exprs.push({ e, value: labels[e.key] });
  for (const e of term.matchFields || []) exprs.push({ e, value: e.key === "metadata.name" ? node.metadata.name : undefined });
  if (exprs.length === 0) return false;
  return exprs.every(({ e, value }) => {
    const values = e.values || [];
    switch (e.operator) {
      case "In": return value !== undefined && values.includes(value);
      case "NotIn": return value === undefined || !values.includes(value);
      case "Exists": return value !== undefined;
      case "DoesNotExist": return value === undefined;
      case "Gt": return value !== undefined && Number(value) > Number(values[0]);
      case "Lt": return value !== undefined && Number(value) < Number(values[0]);
      default: return false;
    }
  });
}
export function matchesNodeSelectorTerms(node, terms) {
  return Array.isArray(terms) && terms.some((t) => t != null && matchesNodeSelectorTerm(node, t));
}
export function matchesNodeAffinity(spec, node) {
  const labels = (node.metadata && node.metadata.labels) || {};
  const sel = (spec && spec.nodeSelector) || {};
  for (const k of Object.keys(sel)) if (labels[k] !== sel[k]) return false;
  const terms = spec && spec.affinity && spec.affinity.nodeAffinity &&
    spec.affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution &&
    spec.affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution.nodeSelectorTerms;
  if (Array.isArray(terms) && terms.length > 0 && !matchesNodeSelectorTerms(node, terms)) return false;
  return true;
}
export function schedulableOn(spec, node) {
  const ns = node.spec || {};
  if (ns.unschedulable || node.metadata.deletionTimestamp) return false;
  const ready = ((node.status && node.status.conditions) || []).some((c) => c.type === "Ready" && c.status === "True");
  if (!ready) return false;
  for (const t of ns.taints || []) {
    if ((t.effect === "NoSchedule" || t.effect === "NoExecute") && !toleratesTaint(spec, t)) return false;
  }
  return matchesNodeAffinity(spec, node);
}
const expiryDay = 24 * 3600 * 1000;
export function expirySeverity(notBefore, notAfter, now, t) {
  const left = notAfter.getTime() - now.getTime();
  if (left <= 0) return "critical";
  // Not valid yet (clock skew, a renewal issued ahead): the share of the
  // lifetime means nothing, only the days count.
  const life = notBefore && notBefore.getTime() <= now.getTime() ? notAfter.getTime() - notBefore.getTime() : 0;
  const elapsed = life > 0 ? (100 * (now.getTime() - notBefore.getTime())) / life : 100;
  if (elapsed >= t.criticalPercent && left <= t.criticalDays * expiryDay) return "critical";
  if (elapsed >= t.warningPercent && left <= t.warningDays * expiryDay) return "warning";
  return null;
}
function longestLiving(certs, now) {
  const valid = certs.filter((c) => c.notBefore.getTime() <= now.getTime());
  const pool = valid.length > 0 ? valid : certs;
  return pool.reduce((a, b) => (b.notAfter.getTime() > a.notAfter.getTime() ? b : a));
}
export function relevantCertificate(certs, now) {
  if (certs.length <= 1) return certs[0];
  const first = certs[0];
  if (!first.isCA && first.subject !== first.issuer) return first;
  const priv = certs.filter((c) => !c.publiclyTrusted);
  if (priv.length === 0) return longestLiving(certs, now);
  const bySubject = new Map();
  for (const c of priv) {
    if (!bySubject.has(c.subject)) bySubject.set(c.subject, []);
    bySubject.get(c.subject).push(c);
  }
  const heads = [...bySubject.values()].map((group) => longestLiving(group, now));
  // Expired CAs are left over from a rotation as long as another is valid.
  const alive = heads.filter((c) => c.notAfter.getTime() > now.getTime());
  if (alive.length === 0) return longestLiving(heads, now);
  return alive.reduce((a, b) => (b.notAfter.getTime() < a.notAfter.getTime() ? b : a));
}
const workloadOwners = { pods: ["ReplicaSet", "StatefulSet", "DaemonSet", "Job"], replicasets: ["Deployment"], jobs: ["CronJob"] };
export function checkedViaWorkload(obj, resource) {
  const kinds = workloadOwners[resource] || [];
  return ((obj.metadata || {}).ownerReferences || []).some((r) => r.controller && kinds.includes(r.kind));
}
export function limitRangeDefaults(limitRange) {
  const requests = {}, limits = {};
  // A later item of type Container overwrites an earlier one, like in
  // LimitRanger. The API server fills in default from max and
  // defaultRequest from default, then min, when it stores the LimitRange.
  for (const l of ((limitRange || {}).spec || {}).limits || []) {
    if (l.type !== "Container") continue;
    const def = Object.assign({}, l.max || {}, l.default || {});
    Object.assign(limits, def);
    Object.assign(requests, l.min || {}, def, l.defaultRequest || {});
  }
  return { requests, limits };
}
export function podLabels(obj, resource) {
  if (resource === "pods") return (obj.metadata && obj.metadata.labels) || {};
  if (resource === "cronjobs") return (((obj.spec || {}).jobTemplate || {}).spec || {}).template?.metadata?.labels || {};
  return ((obj.spec || {}).template || {}).metadata?.labels || {};
}
`

// compile bundles a check file with esbuild (TypeScript is stripped, the
// "konmon" import is resolved) and compiles the result for goja.
func compile(src Source) (*goja.Program, error) {
	loader := api.LoaderJS
	switch strings.ToLower(filepath.Ext(src.Path)) {
	case ".ts":
		loader = api.LoaderTS
	case ".js":
	default:
		return nil, fmt.Errorf("%s: check files must end in .ts or .js", src.Path)
	}
	// With source maps on, esbuild reads the source map a sourceMappingURL
	// comment names, any file: a check must not make konmon read one.
	if sourceMapComment.MatchString(src.Code) {
		return nil, fmt.Errorf("%s: a sourceMappingURL comment is not allowed in a check", src.Path)
	}
	res := api.Build(api.BuildOptions{
		Stdin: &api.StdinOptions{
			Contents: src.Code,
			Loader:   loader,
			// goja resolves the source of the map relative to src.Path.
			Sourcefile: filepath.Base(src.Path),
		},
		Bundle:     true,
		Format:     api.FormatIIFE,
		GlobalName: globalName,
		Target:     api.ES2017,
		Platform:   api.PlatformNeutral,
		Write:      false,
		LogLevel:   api.LogLevelSilent,
		Plugins:    []api.Plugin{konmonModule},
		// Stack traces (errors, timeouts) point to the lines of the check
		// file, not to the bundle.
		Sourcemap:      api.SourceMapInline,
		SourcesContent: api.SourcesContentExclude,
	})
	if len(res.Errors) > 0 {
		return nil, buildError(src.Path, res.Errors)
	}
	if len(res.OutputFiles) != 1 {
		return nil, fmt.Errorf("%s: esbuild produced %d files", src.Path, len(res.OutputFiles))
	}
	// Strict mode: writes to the read-only objects throw instead of being
	// ignored silently.
	ast, err := parser.ParseFile(nil, src.Path, string(res.OutputFiles[0].Contents), 0, parser.WithSourceMapLoader(noSourceMapFiles))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", src.Path, err)
	}
	prg, err := goja.CompileAST(ast, true)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", src.Path, err)
	}
	return prg, nil
}

// sourceMapComment matches a sourceMappingURL comment as esbuild and goja
// read it (//# or //@, also in /* */).
var sourceMapComment = regexp.MustCompile(`[#@]\s*sourceMappingURL`)

// noSourceMapFiles: only the inline source map of esbuild is used, a check
// cannot make konmon read a file.
func noSourceMapFiles(path string) ([]byte, error) {
	return nil, fmt.Errorf("source map %s: only inline source maps are read", path)
}

// konmonModule makes "konmon" the only module a check can import. Checks
// have no access to the filesystem or network.
var konmonModule = api.Plugin{
	Name: "konmon",
	Setup: func(b api.PluginBuild) {
		b.OnResolve(api.OnResolveOptions{Filter: ".*"}, func(a api.OnResolveArgs) (api.OnResolveResult, error) {
			if a.Path == "konmon" {
				return api.OnResolveResult{Path: "konmon", Namespace: "konmon"}, nil
			}
			return api.OnResolveResult{}, fmt.Errorf("cannot import %q: checks may only import \"konmon\"", a.Path)
		})
		b.OnLoad(api.OnLoadOptions{Filter: ".*", Namespace: "konmon"}, func(api.OnLoadArgs) (api.OnLoadResult, error) {
			code := runtimeModule
			return api.OnLoadResult{Contents: &code, Loader: api.LoaderJS}, nil
		})
	},
}

func buildError(path string, msgs []api.Message) error {
	errs := make([]error, 0, len(msgs))
	for _, m := range msgs {
		if m.Location != nil {
			errs = append(errs, fmt.Errorf("%s:%d:%d: %s", path, m.Location.Line, m.Location.Column, m.Text))
		} else {
			errs = append(errs, fmt.Errorf("%s: %s", path, m.Text))
		}
	}
	return errors.Join(errs...)
}
