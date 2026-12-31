package checks

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestCoreChecks(t *testing.T) {
	core := CoreFiles()
	if len(core.Sources) < 3 {
		t.Fatalf("want at least 3 core checks, got %d", len(core.Sources))
	}
	e, err := Load(core.Sources, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	tested := map[string]bool{}
	for _, p := range core.TestPaths() {
		tf := core.Tests[p]
		tested[tf.Check] = true
		for _, r := range e.RunTests(tf) {
			if r.Err != nil {
				t.Errorf("%s: %s: %v", p, r.Case, r.Err)
			}
		}
	}
	for _, d := range e.AllChecks() {
		if !tested[d.Name] {
			t.Errorf("core check %s has no test file", d.Name)
		}
	}
}

// container-resources-missing is the first core check which is off by
// default: most containers have no requests, which is noise.
func TestCoreChecksWhichAreOffByDefault(t *testing.T) {
	core := CoreFiles()
	e, err := Load(core.Sources, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	const off = "container-resources-missing"
	for _, d := range e.Checks() {
		if d.Name == off {
			t.Errorf("%s runs without --enable-check", off)
		}
	}
	if e.State(off) != "off by default" {
		t.Errorf("State(%s) = %q", off, e.State(off))
	}
	if !slices.ContainsFunc(e.AllChecks(), func(d *Definition) bool { return d.Name == off }) {
		t.Errorf("%s is not in AllChecks", off)
	}
	e, err = Load(core.Sources, nil, Options{Enable: []string{off}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(e.Checks(), func(d *Definition) bool { return d.Name == off }) {
		t.Errorf("--enable-check %s does not run it", off)
	}
}

func TestChecksOffByDefault(t *testing.T) {
	sources := []Source{
		{Path: "x.ts", Code: `export default { name: "x", enabled: false, match: { resources: ["pods"] }, reads: ["services"], check() { return []; } };`},
		{Path: "y.ts", Code: `export default { name: "y", match: { resources: ["nodes"] }, check() { return []; } };`},
	}
	names := func(e *Engine) []string {
		out := make([]string, 0, len(e.Checks()))
		for _, d := range e.Checks() {
			out = append(out, d.Name)
		}
		return out
	}
	loadOpts := func(t *testing.T, opts Options) *Engine {
		t.Helper()
		e, err := Load(nil, sources, opts)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	for _, tc := range []struct {
		name string
		opts Options
		want []string
	}{
		{"off by default", Options{}, []string{"y"}},
		{"--enable-check", Options{Enable: []string{"x"}}, []string{"x", "y"}},
		{"--enable-check glob", Options{Enable: []string{"*"}}, []string{"x", "y"}},
		{"named as an argument", Options{Only: []string{"x"}}, []string{"x"}},
		{"a glob argument does not enable it", Options{Only: []string{"*"}}, []string{"y"}},
		{"--disable-check wins", Options{Enable: []string{"x"}, Disabled: []string{"x"}}, []string{"y"}},
	} {
		if got := names(loadOpts(t, tc.opts)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: checks %v, want %v", tc.name, got, tc.want)
		}
	}

	// A type which only a check that does not run needs is not watched.
	e := loadOpts(t, Options{})
	for _, r := range []string{"pods", "services"} {
		gr, err := ParseResource(r)
		if err != nil {
			t.Fatal(err)
		}
		if e.Watch(gr) || e.Store(gr) {
			t.Errorf("%s is watched or stored for a check which is off by default", r)
		}
	}
	if e.State("x") != "off by default" || e.State("y") != "enabled" ||
		loadOpts(t, Options{Disabled: []string{"x"}}).State("x") != "disabled" {
		t.Errorf("states: x %q, y %q", e.State("x"), e.State("y"))
	}

	// The tests of a check which is off by default run: they must pass
	// before someone enables it. A disabled check is not tested.
	if !e.Tested(&TestFile{Check: "x"}, false) {
		t.Error("the test of a check which is off by default is skipped")
	}
	cases := []TestCase{{Resource: "pods", Object: map[string]any{"metadata": map[string]any{"name": "p"}}}}
	if res := e.RunTests(&TestFile{Check: "x", Cases: cases}); len(res) != 1 || res[0].Err != nil {
		t.Errorf("RunTests of a check which is off by default: %+v", res)
	}
	if loadOpts(t, Options{Disabled: []string{"x"}}).Tested(&TestFile{Check: "x"}, false) {
		t.Error("the test of a disabled check runs")
	}

	if _, err := Load(nil, sources, Options{Enable: []string{"nope"}}); err == nil ||
		!strings.Contains(err.Error(), `no check matches "nope"`) {
		t.Errorf("want an error for an --enable-check pattern which matches no check, got %v", err)
	}
}

var (
	podsGVR     = schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	servicesGVR = schema.GroupVersionResource{Version: "v1", Resource: "services"}
	secretsGVR  = schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
)

func pod(name string) Item {
	obj := map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": name, "namespace": "default", "uid": "uid-" + name},
		"status": map[string]any{"conditions": []any{
			map[string]any{"type": "Zeta", "status": "False"},
			map[string]any{"type": "Alpha", "status": "False"},
		}},
	}
	return Item{GVR: podsGVR, Obj: &unstructured.Unstructured{Object: obj}}
}

func load(t *testing.T, code string) *Engine {
	t.Helper()
	e, err := Load(nil, []Source{{Path: "test.ts", Code: code}}, Options{Timeout: 200 * time.Millisecond, Workers: 2})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func evaluate(t *testing.T, e *Engine, items []Item, available ...schema.GroupVersionResource) *Result {
	t.Helper()
	if len(available) == 0 {
		available = []schema.GroupVersionResource{podsGVR}
	}
	res, err := e.Evaluate(context.Background(), NewSnapshot(items, available), nil, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestObjectsAreReadOnly(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "mutate",
  match: { resources: ["pods"] },
  check(obj) {
    const errors: string[] = [];
    const attempts: Array<() => void> = [
      () => { (obj.status.conditions as any[]).sort((a, b) => a.type < b.type ? -1 : 1); },
      () => { (obj.status as any).mutated = true; },
      () => { (obj.status.conditions as any[]).push({}); },
      () => { delete (obj.metadata as any).name; },
    ];
    for (const a of attempts) {
      try { a(); errors.push("no error"); } catch (e) { errors.push(String(e).split(":")[0]); }
    }
    return [{ message: errors.join(",") }];
  },
});`)
	items := []Item{pod("a")}
	res := evaluate(t, e, items)
	if len(res.Failures) != 0 {
		t.Fatalf("failures: %v", res.Failures)
	}
	if got := res.Findings[0].Message; strings.Contains(got, "no error") {
		t.Errorf("a write did not fail: %s", got)
	}
	conds := items[0].Obj.Object["status"].(map[string]any)["conditions"].([]any)
	if conds[0].(map[string]any)["type"] != "Zeta" || len(conds) != 2 {
		t.Errorf("object was changed: %v", conds)
	}
	if _, ok := items[0].Obj.Object["status"].(map[string]any)["mutated"]; ok {
		t.Error("object was changed")
	}
}

func TestFindingsMayHoldPartsOfObjects(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "parts",
  match: { resources: ["pods"] },
  check(obj) {
    return [
      { key: "a", message: "m", details: obj.metadata as any },
      { key: "b", message: "m", details: { first: obj.status.conditions[0] as any } },
    ];
  },
});`)
	res := evaluate(t, e, []Item{pod("a")})
	if len(res.Failures) != 0 {
		t.Fatalf("failures: %v", res.Failures)
	}
	if len(res.Findings) != 2 {
		t.Fatalf("findings: %+v", res.Findings)
	}
	if got := res.Findings[0].Details["name"]; got != "a" {
		t.Errorf("details from an object: %v", res.Findings[0].Details)
	}
	if got := res.Findings[1].Details["first"]; got != `{"status":"False","type":"Zeta"}` {
		t.Errorf("a nested object: %q", got)
	}
}

func TestCyclicFindingsDoNotCrash(t *testing.T) {
	e := load(t, `
export default {
  name: "cycle",
  match: { resources: ["pods"] },
  check() {
    const f: any = { message: "m", details: {} };
    f.self = f;
    f.details.self = f.details;
    return [f];
  },
};`)
	res := evaluate(t, e, []Item{pod("a")})
	if len(res.Failures) != 1 || !strings.Contains(res.Failures[0].Err.Error(), "details.self") {
		t.Errorf("want a failure for the cyclic details, got %+v", res.Failures)
	}
}

func TestGetListAndReads(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "svc",
  match: { resources: ["pods"] },
  reads: ["services"],
  check(pod, ctx) {
    const svc = ctx.get("services", pod.metadata.namespace ?? null, "web");
    const all = ctx.list("services", { namespace: "default", labels: { app: "web" } });
    const owned = ctx.list("pods", { owner: "owner-1" });
    let secret = "";
    try { ctx.list("secrets"); } catch (e) { secret = String(e); }
    return [{ message: [svc ? svc.metadata.name : "none", all.length, owned.length, ctx.resource.resource, secret.includes("may not read")].join(" ") }];
  },
});`)
	svc := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "web", "namespace": "default", "uid": "s1", "labels": map[string]any{"app": "web"}},
	}}
	owned := pod("b")
	owned.Obj.SetOwnerReferences(nil)
	owned.Obj.Object["metadata"].(map[string]any)["ownerReferences"] = []any{map[string]any{"uid": "owner-1", "name": "x", "kind": "ReplicaSet", "apiVersion": "apps/v1"}}
	res := evaluate(t, e, []Item{pod("a"), owned, {GVR: servicesGVR, Obj: svc}}, podsGVR, servicesGVR)
	if len(res.Failures) != 0 {
		t.Fatalf("failures: %v", res.Failures)
	}
	if len(res.Findings) != 2 {
		t.Fatalf("want 2 findings, got %d", len(res.Findings))
	}
	if got, want := res.Findings[0].Message, "web 1 1 pods true"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestReadingUnavailableTypeFails(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "svc",
  match: { resources: ["pods"] },
  reads: ["services"],
  check(pod, ctx) {
    if (!ctx.has("services")) return [{ message: "no services" }];
    return [];
  },
});`)
	res := evaluate(t, e, []Item{pod("a")})
	if len(res.Findings) != 1 || res.Findings[0].Message != "no services" {
		t.Fatalf("findings: %+v", res.Findings)
	}

	e = load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "svc",
  match: { resources: ["pods"] },
  reads: ["services"],
  check(pod, ctx) { ctx.list("services"); return []; },
});`)
	res = evaluate(t, e, []Item{pod("a")})
	if len(res.Failures) != 1 || !strings.Contains(res.Failures[0].Err.Error(), "not available") {
		t.Fatalf("want a failure for an unavailable type, got %+v", res.Failures)
	}
	if res.Findings[0].Check != ErrorCheck || res.Findings[0].Key != "svc" {
		t.Errorf("want an error finding, got %+v", res.Findings[0])
	}
}

func TestTimeoutAndErrors(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "bad",
  match: { resources: ["pods"] },
  check(pod) {
    if (pod.metadata.name === "loop") { for (;;) {} }
    if (pod.metadata.name === "throw") throw new Error("boom");
    if (pod.metadata.name === "dup") return [{ message: "a" }, { message: "b" }];
    if (pod.metadata.name === "nomsg") return [{ key: "x" }];
    return [{ message: "ok", since: "2025-12-31T23:00:00Z" }];
  },
});`)
	res := evaluate(t, e, []Item{pod("dup"), pod("fine"), pod("loop"), pod("nomsg"), pod("throw")})
	want := map[string]string{
		"uid-dup": "two findings", "uid-loop": "used more than 200ms of CPU time", "uid-nomsg": "message", "uid-throw": "boom",
	}
	if len(res.Failures) != len(want) {
		t.Fatalf("want %d failures, got %+v", len(want), res.Failures)
	}
	for _, f := range res.Failures {
		if !strings.Contains(f.Err.Error(), want[f.UID]) {
			t.Errorf("%s: %v does not contain %q", f.UID, f.Err, want[f.UID])
		}
	}
	var ok *Finding
	for i := range res.Findings {
		if res.Findings[i].Check == "bad" {
			ok = &res.Findings[i]
		}
	}
	if ok == nil || ok.UID != "uid-fine" || !ok.Since.Equal(time.Date(2025, 12, 31, 23, 0, 0, 0, time.UTC)) {
		t.Fatalf("finding of the good object: %+v", ok)
	}
}

// A timeout names the frames of the check file, mapped to its lines.
func TestTimeoutStack(t *testing.T) {
	e := load(t, `import { defineCheck } from "konmon";
function spin(): number {
  let n = 0;
  for (;;) n++;
}
function outer(): number {
  return spin();
}
export default defineCheck({
  name: "slow",
  match: { resources: ["pods"] },
  check() {
    outer();
    return [];
  },
});`)
	res := evaluate(t, e, []Item{pod("a")})
	if len(res.Failures) != 1 {
		t.Fatalf("want one failure, got %+v", res.Failures)
	}
	got := res.Failures[0].Err.Error()
	want := "check used more than 200ms of CPU time: it does too much work for one object, at spin (test.ts:4) <- outer (test.ts:7) <- check (test.ts:13)"
	if !strings.Contains(got, want) {
		t.Errorf("got %q, want it to contain %q", got, want)
	}
}

// A call which waits for a CPU is not a slow check: only the wall-clock limit
// ends it, and the error says that konmon got too little CPU.
func TestTimeoutStarved(t *testing.T) {
	e := load(t, `import { defineCheck } from "konmon";
export default defineCheck({
  name: "starved",
  match: { resources: ["pods"] },
  check() {
    for (;;) {}
  },
});`)
	evaluate(t, e, nil) // makes the runtimes
	for _, rt := range e.runtimes {
		rt.threadClock = func() (func() (time.Duration, bool), bool) {
			return func() (time.Duration, bool) { return 5 * time.Millisecond, true }, true
		}
	}
	start := time.Now()
	res := evaluate(t, e, []Item{pod("a")})
	if len(res.Failures) != 1 {
		t.Fatalf("want one failure, got %+v", res.Failures)
	}
	if d := time.Since(start); d < 2*time.Second {
		t.Errorf("ended after %s, before the wall-clock limit of 2s", d)
	}
	got := res.Failures[0].Err.Error()
	want := "check did not finish within 2s although it got less than 200ms of CPU time: konmon gets too little CPU"
	if !strings.Contains(got, want) {
		t.Errorf("got %q, want it to contain %q", got, want)
	}
}

// A CPU clock which cannot be read: the limit is wall-clock time.
func TestTimeoutClockFails(t *testing.T) {
	e := load(t, `import { defineCheck } from "konmon";
export default defineCheck({
  name: "noclock",
  match: { resources: ["pods"] },
  check() {
    for (;;) {}
  },
});`)
	evaluate(t, e, nil) // makes the runtimes
	for _, rt := range e.runtimes {
		rt.threadClock = func() (func() (time.Duration, bool), bool) {
			n := 0
			return func() (time.Duration, bool) { n++; return 0, n == 1 }, true
		}
	}
	start := time.Now()
	res := evaluate(t, e, []Item{pod("a")})
	if d := time.Since(start); d > time.Second {
		t.Errorf("ended after %s, want the wall-clock limit of 200ms", d)
	}
	if len(res.Failures) != 1 || !strings.Contains(res.Failures[0].Err.Error(), "check took longer than 200ms") {
		t.Fatalf("want a timeout of wall-clock time, got %+v", res.Failures)
	}
}

// esbuild would read the file a sourceMappingURL comment names.
func TestSourceMapCommentRejected(t *testing.T) {
	for _, c := range []string{"//# sourceMappingURL=file:///etc/hostname", "/*@ sourceMappingURL=/etc/hostname */"} {
		_, err := Load(nil, []Source{{Path: "test.js", Code: c + "\nexport default 1;"}}, Options{})
		if err == nil || !strings.Contains(err.Error(), "sourceMappingURL comment is not allowed") {
			t.Errorf("%s: got %v", c, err)
		}
	}
}

func TestDeterministicTimeAndRandom(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "det",
  match: { resources: ["pods"] },
  check(pod, ctx) {
    return [{ message: [new Date().toISOString(), Date.now() === ctx.now.getTime(), Math.random()].join(" ") }];
  },
});`)
	res := evaluate(t, e, []Item{pod("a"), pod("b")})
	if res.Findings[0].Message != res.Findings[1].Message {
		t.Errorf("not deterministic: %q vs %q", res.Findings[0].Message, res.Findings[1].Message)
	}
	if !strings.HasPrefix(res.Findings[0].Message, "2026-01-01T00:00:00.000Z true ") {
		t.Errorf("got %q", res.Findings[0].Message)
	}
}

func TestLoadErrorsAndOverrides(t *testing.T) {
	core := CoreFiles()
	cases := map[string]string{
		"syntax":  `export default {`,
		"import":  `import fs from "fs"; export default {};`,
		"no fn":   `export default { name: "x", match: { resources: ["pods"] } };`,
		"name":    `export default { name: "Bad Name", match: { resources: ["pods"] }, check() {} };`,
		"match":   `export default { name: "x", match: { resources: [] }, check() {} };`,
		"reads *": `export default { name: "x", match: { resources: ["pods"] }, reads: ["*"], check() {} };`,
	}
	for name, code := range cases {
		if _, err := Load(nil, []Source{{Path: "x.ts", Code: code}}, Options{}); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}

	override := `export default { name: "conditions", match: { resources: ["pods"] }, check() { return [{ message: "mine" }]; } };`
	e, err := Load(core.Sources, []Source{{Path: "mine.js", Code: override}}, Options{Disabled: []string{"pod-*"}})
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(e.Checks()))
	for _, d := range e.Checks() {
		names = append(names, d.Name)
		if d.Name == "conditions" && d.Core {
			t.Error("conditions was not overridden")
		}
	}
	joined := "," + strings.Join(names, ",") + ","
	if !strings.Contains(joined, ",conditions,") || !strings.Contains(joined, ",deletion-timestamp,") || strings.Contains(joined, ",pod-") {
		t.Errorf("checks: %v", names)
	}

	if _, err := Load(core.Sources, nil, Options{Params: map[string]map[string]string{"conditions": {"nope": "1"}}}); err == nil {
		t.Error("want an error for an unknown param")
	}
	if _, err := Load(core.Sources, nil, Options{Params: map[string]map[string]string{"conditions": {"podStartGraceSeconds": "abc"}}}); err == nil {
		t.Error("want an error for a param of the wrong type")
	}
	e, err = Load(core.Sources, nil, Options{Params: map[string]map[string]string{"conditions": {"podStartGraceSeconds": "60"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range e.Checks() {
		if d.Name == "conditions" && d.Params["podStartGraceSeconds"] != float64(60) {
			t.Errorf("param not set: %v", d.Params)
		}
	}
}

func TestLoadParamsGlob(t *testing.T) {
	core := CoreFiles()
	type P = map[string]map[string]string
	e, err := Load(core.Sources, nil, Options{Params: P{
		"*-expires-soon":           {"warningDays": "21"},
		"certificate-expires-soon": {"warningDays": "10"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{
		"ca-bundle-expires-soon":             21,
		"certificate-expires-soon":           10, // named literally: wins
		"configmap-certificate-expires-soon": 21,
		"secret-credential-expires-soon":     21,
	}
	for _, d := range e.Checks() {
		if w, ok := want[d.Name]; ok {
			if d.Params["warningDays"] != w {
				t.Errorf("%s.warningDays = %v, want %v", d.Name, d.Params["warningDays"], w)
			}
			delete(want, d.Name)
		}
	}
	if len(want) > 0 {
		t.Errorf("checks not loaded: %v", want)
	}
	// "*" matches checks without the param: they are left alone.
	if _, err := Load(core.Sources, nil, Options{Params: P{"*": {"criticalDays": "5"}}}); err != nil {
		t.Errorf("a pattern which matches checks without the param: %v", err)
	}
	for _, tc := range []struct {
		params P
		err    string
	}{
		{P{"*-expires-soon": {"nope": "1"}}, `no check matches "*-expires-soon" and has param "nope"`},
		{P{"nothing-*": {"warningDays": "1"}}, `no check matches "nothing-*"`},
		{P{"[": {"warningDays": "1"}}, "syntax error in pattern"},
		{P{"*-expires-soon": {"warningDays": "abc"}}, "want a value like"},
		{P{"*-expires-soon": {"warningDays": "1"}, "*certificate*": {"warningDays": "2"}}, "both set"},
	} {
		if _, err := Load(core.Sources, nil, Options{Params: tc.params}); err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%v: got error %v, want %q", tc.params, err, tc.err)
		}
	}
	// A pattern and a literal name which set different params of one check.
	e, err = Load(core.Sources, nil, Options{Params: P{"*-expires-soon": {"warningDays": "21"}, "ca-bundle-expires-soon": {"criticalDays": "2"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range e.Checks() {
		if d.Name == "ca-bundle-expires-soon" && (d.Params["warningDays"] != float64(21) || d.Params["criticalDays"] != float64(2)) {
			t.Errorf("ca-bundle-expires-soon params: %v", d.Params)
		}
	}
	// A pattern which matches only disabled checks is no error.
	if _, err := Load(core.Sources, nil, Options{Disabled: []string{"ca-bundle-*"}, Params: P{"ca-bundle-*": {"warningDays": "21"}}}); err != nil {
		t.Errorf("pattern of a disabled check: %v", err)
	}
	// A user check which replaces a core check without the param: the
	// pattern skips it.
	mine := `export default { name: "ca-bundle-expires-soon", match: { resources: ["pods"] }, check() {} };`
	e, err = Load(core.Sources, []Source{{Path: "mine.js", Code: mine}}, Options{Params: P{"*-expires-soon": {"warningDays": "21"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range e.Checks() {
		if d.Name == "ca-bundle-expires-soon" && len(d.Params) != 0 {
			t.Errorf("user check got params: %v", d.Params)
		}
	}
	// Two patterns with the same value do not conflict.
	if _, err := Load(core.Sources, nil, Options{Params: P{"*-expires-soon": {"warningDays": "1"}, "*certificate*": {"warningDays": "1"}}}); err != nil {
		t.Error(err)
	}
}

func TestLoadOnly(t *testing.T) {
	core := CoreFiles()
	e, err := Load(core.Sources, nil, Options{Only: []string{"pv-*", "conditions"}, Disabled: []string{"pv-released"}})
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(e.Checks()))
	for _, d := range e.Checks() {
		names = append(names, d.Name)
	}
	if got := strings.Join(names, ","); got != "conditions,pv-failed" {
		t.Errorf("checks: %s", got)
	}
	if _, err := Load(core.Sources, nil, Options{Only: []string{"pv-released"}, Disabled: []string{"pv-*"}}); err == nil {
		t.Error("want an error when no check is left")
	}
	if _, err := Load(core.Sources, nil, Options{Only: []string{"conditoins"}}); err == nil || !strings.Contains(err.Error(), "conditoins") {
		t.Errorf("want an error for a pattern which matches no check, got %v", err)
	}
}

func TestWatchAndStore(t *testing.T) {
	core := CoreFiles()
	e, err := Load(core.Sources, []Source{{Path: "x.ts", Code: `export default { name: "x", match: { resources: ["ingresses.networking.k8s.io"] }, reads: ["endpointslices.discovery.k8s.io"], check() {} };`}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	gr := func(s string) schema.GroupResource {
		g, err := ParseResource(s)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	for _, tc := range []struct {
		resource      string
		watch, stored bool
	}{
		{"pods", true, true},
		{"secrets", true, true},                         // metadata, matched by secret-credential-expires-soon
		{"configmaps", true, false},                     // matched by configmap-certificate-expires-soon with store: false
		{"endpointslices.discovery.k8s.io", true, true}, // conditions matches "*"
		{"cronjobs.batch", true, true},
		{"events", false, false},
	} {
		if got := e.Watch(gr(tc.resource)); got != tc.watch {
			t.Errorf("Watch(%s) = %v", tc.resource, got)
		}
		if got := e.Store(gr(tc.resource)); got != tc.stored {
			t.Errorf("Store(%s) = %v", tc.resource, got)
		}
	}
	e, err = Load(nil, []Source{{Path: "x.ts", Code: `export default { name: "x", match: { resources: ["pods"] }, reads: ["services"], check() {} };`}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !e.Watch(gr("services")) || e.Store(gr("services")) {
		t.Error("read-only types are watched but not stored")
	}
	if e.Watch(secretsGVR.GroupResource()) {
		t.Error(`"*" must not include secrets`)
	}
}

func TestSecretsOnlyForChecksWhichNameThem(t *testing.T) {
	secrets := secretsGVR.GroupResource()
	for _, tc := range []struct {
		name, def                string
		watch, stored, dependsOn bool
	}{
		{"match *", `match: { resources: ["*"] }`, false, false, false},
		{"match secrets", `match: { resources: ["secrets"] }`, true, true, true},
		{"match * and secrets", `match: { resources: ["*", "secrets"] }`, true, true, true},
		{"reads secrets", `match: { resources: ["pods"] }, reads: ["secrets"]`, true, false, true},
	} {
		e, err := Load(nil, []Source{{Path: "x.ts", Code: `export default { name: "x", ` + tc.def + `, check() { return []; } };`}}, Options{})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := e.Watch(secrets); got != tc.watch {
			t.Errorf("%s: Watch = %v", tc.name, got)
		}
		if got := e.Store(secrets); got != tc.stored {
			t.Errorf("%s: Store = %v", tc.name, got)
		}
		if got := e.defs[0].DependsOn(secrets); got != tc.dependsOn {
			t.Errorf("%s: DependsOn = %v", tc.name, got)
		}
	}
}

func TestDeprecatedTypesOnlyForChecksWhichNameThem(t *testing.T) {
	endpoints := schema.GroupResource{Resource: "endpoints"}
	slices := schema.GroupResource{Group: "discovery.k8s.io", Resource: "endpointslices"}
	for _, tc := range []struct {
		name, def string
		watch     bool
	}{
		{"match *", `match: { resources: ["*"] }`, false},
		{"match endpoints", `match: { resources: ["endpoints"] }`, true},
		{"reads endpoints", `match: { resources: ["pods"] }, reads: ["endpoints"]`, true},
	} {
		e, err := Load(nil, []Source{{Path: "x.ts", Code: `export default { name: "x", ` + tc.def + `, check() { return []; } };`}}, Options{})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := e.Watch(endpoints); got != tc.watch {
			t.Errorf("%s: Watch(endpoints) = %v", tc.name, got)
		}
		if tc.name == "match *" && e.Watch(schema.GroupResource{Resource: "componentstatuses"}) {
			t.Errorf(`"*" must not include componentstatuses`)
		}
		if tc.name == "match *" && !e.Watch(slices) {
			t.Errorf(`"*" must include endpointslices`)
		}
	}
}

func TestCheckOnAllTypesMayNotReadSecrets(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "all",
  match: { resources: ["*"] },
  check(obj, ctx) {
    let err = "";
    try { ctx.list("secrets"); } catch (e) { err = String(e); }
    return [{ message: String(err.includes("may not read")) }];
  },
});`)
	res := evaluate(t, e, []Item{pod("a")})
	if len(res.Findings) != 1 || res.Findings[0].Message != "true" {
		t.Errorf("findings %+v, failures %v", res.Findings, res.Failures)
	}
}

func TestContextIsFrozenAndFreshPerCall(t *testing.T) {
	e, err := Load(nil, []Source{{Path: "test.ts", Code: `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "state",
  match: { resources: ["pods"] },
  check(pod, ctx) {
    const before = ctx.now.toISOString();
    let frozen = false;
    try { (ctx as any).leak = 1; } catch (e) { frozen = true; }
    ctx.now.setFullYear(2000);
    return [{ message: before + " " + frozen }];
  },
});`}}, Options{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	res := evaluate(t, e, []Item{pod("a"), pod("b"), pod("c")})
	for _, f := range res.Findings {
		if f.Message != "2026-01-01T00:00:00.000Z true" {
			t.Errorf("%s: %q", f.Name, f.Message)
		}
	}
}

func TestSameErrorForManyObjectsIsOneFinding(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "svc",
  match: { resources: ["pods"] },
  reads: ["services"],
  check(pod, ctx) { ctx.list("services"); return []; },
});`)
	res := evaluate(t, e, []Item{pod("a"), pod("b"), pod("c")})
	if len(res.Failures) != 3 {
		t.Errorf("want 3 failures (findings of all objects stay open), got %d", len(res.Failures))
	}
	if len(res.Findings) != 1 || res.Findings[0].UID != "" ||
		!strings.Contains(res.Findings[0].Message, "failed for 3 objects, e.g. default/a") {
		t.Errorf("want one check-error finding independent of the objects, got %+v", res.Findings)
	}
}

func TestCoreTestsOfReplacedChecksAreSkipped(t *testing.T) {
	core := CoreFiles()
	override := `export default { name: "conditions", match: { resources: ["pods"] }, check() { return []; } };`
	e, err := Load(core.Sources, []Source{{Path: "mine.js", Code: override}}, Options{Disabled: []string{"deletion-timestamp"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range core.TestPaths() {
		tf := core.Tests[p]
		want := tf.Check != "conditions" && tf.Check != "deletion-timestamp"
		if got := e.Tested(tf, true); got != want {
			t.Errorf("Tested(%s) = %v, want %v", tf.Check, got, want)
		}
	}
}

func TestUserTestsOfDisabledChecksAreSkipped(t *testing.T) {
	mine := `export default { name: "mine", match: { resources: ["pods"] }, check() { return []; } };`
	e, err := Load(nil, []Source{{Path: "mine.js", Code: mine}}, Options{Disabled: []string{"mine"}})
	if err != nil {
		t.Fatal(err)
	}
	if e.Tested(&TestFile{Check: "mine"}, false) {
		t.Error("the test of a disabled user check runs")
	}
	if !e.Tested(&TestFile{Check: "typo"}, false) {
		t.Error("the test of a check which does not exist must run and fail")
	}
}

func TestCheckReplacingGlobalsCannotCrash(t *testing.T) {
	e, err := Load(nil, []Source{
		{Path: "evil.js", Code: `
Object.freeze = () => { throw new Error("no freeze"); };
globalThis.Date = 1;
Object.defineProperty(Object.prototype, "now", { set() { throw new Error("setter"); } });
export default { name: "evil", match: { resources: ["pods"] }, check() { return [{ message: "still here" }]; } };`},
		{Path: "good.js", Code: `export default { name: "good", match: { resources: ["pods"] }, check(o, ctx) { return [{ message: String(ctx.now.getTime()) }]; } };`},
	}, Options{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	res := evaluate(t, e, []Item{pod("a"), pod("b")})
	if len(res.Failures) != 0 {
		t.Fatalf("failures: %+v", res.Failures)
	}
	for _, f := range res.Findings {
		if f.Check == "good" && f.Message != "1767225600000" {
			t.Errorf("good check: %q", f.Message)
		}
	}
	if len(res.Findings) != 4 {
		t.Errorf("want 4 findings, got %+v", res.Findings)
	}
}

func TestParseResourceIgnoresCase(t *testing.T) {
	gr, err := ParseResource(" Deployments.Apps ")
	if err != nil {
		t.Fatal(err)
	}
	if want := (schema.GroupResource{Group: "apps", Resource: "deployments"}); gr != want {
		t.Errorf("got %v, want %v", gr, want)
	}
	if gr, _ := ParseResource("Secrets"); !MetadataOnly(gr) {
		t.Error("Secrets must be metadata only")
	}
}

func TestPartiallyListedTypes(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "partial",
  match: { resources: ["pods"] },
  reads: ["services"],
  check(obj, ctx) {
    switch (obj.metadata.name) {
      case "same": ctx.get("services", "default", "s"); break;
      case "listed": ctx.list("services", { namespace: "default" }); break;
      case "owned": ctx.list("services", { owner: obj }); break;
      case "other": ctx.get("services", "elsewhere", "s"); break;
      case "no-namespace": ctx.get("services", null, "s"); break;
      case "all": ctx.list("services"); break;
      case "node-owner": ctx.list("services", { owner: { metadata: { uid: "n" } } }); break;
      case "uid-owner": ctx.list("services", { owner: "some-uid" }); break;
      case "caught":
        try { ctx.list("services"); } catch (e) { return [{ message: "could not look" }]; }
        break;
    }
    return [];
  },
});`)
	snap := NewSnapshot([]Item{pod("same"), pod("listed"), pod("owned"), pod("other"), pod("all"), pod("node-owner"), pod("uid-owner"), pod("caught"), pod("no-namespace")},
		[]schema.GroupVersionResource{podsGVR, servicesGVR})
	snap.SetPartial(servicesGVR.GroupResource(), []string{"default"})
	res, err := e.Evaluate(context.Background(), snap, nil, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	failed := map[string]string{}
	for _, f := range res.Failures {
		if !f.Uncovered {
			t.Errorf("%s: not marked uncovered", f.Object)
		}
		failed[f.Object] = f.Err.Error()
	}
	// A cluster-scoped owner or a bare UID says nothing about the namespace.
	// No namespace: no object of a namespaced type matches, wherever it may
	// be listed.
	if len(failed) != 4 || failed["default/other"] == "" || failed["default/all"] == "" ||
		failed["default/node-owner"] == "" || failed["default/uid-owner"] == "" {
		t.Fatalf("failures: %v", failed)
	}
	// Not a problem of the cluster: no check-error finding.
	if len(res.Findings) != 1 || res.Findings[0].Message != "could not look" {
		t.Errorf("findings: %+v", res.Findings)
	}
	if want := `only listed in namespace default (not allowed to list it in namespace "elsewhere")`; !strings.Contains(failed["default/other"], want) {
		t.Errorf("message %q", failed["default/other"])
	}
}

func TestPendingTypes(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "pending",
  match: { resources: ["pods"] },
  reads: ["services", "configmaps"],
  check(obj, ctx) {
    switch (obj.metadata.name) {
      case "has": return ctx.has("services") ? [] : [{ message: "no services" }];
      case "get": ctx.get("services", "default", "s"); break;
      case "other": return ctx.has("configmaps") ? [] : [{ message: "no configmaps" }];
      case "caught":
        try { ctx.get("services", "default", "s"); } catch (e) {}
        throw new Error("a bug");
      case "caught-ok":
        try { ctx.get("services", "default", "s"); } catch (e) {}
        return [];
    }
    return [];
  },
});`)
	snap := NewSnapshot([]Item{pod("has"), pod("get"), pod("other"), pod("caught"), pod("caught-ok")}, []schema.GroupVersionResource{podsGVR})
	snap.SetPending(servicesGVR.GroupResource())
	res, err := e.Evaluate(context.Background(), snap, nil, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	failed := map[string]Failure{}
	for _, f := range res.Failures {
		failed[f.Object] = f
	}
	// ctx.has: false, the findings are reported, and the failure keeps the
	// previous ones. Strict reads throw.
	if f := failed["default/has"]; !f.Uncovered || !strings.Contains(f.Err.Error(), "resource services is not synced yet") {
		t.Errorf("has: %+v", f)
	}
	if f := failed["default/get"]; !f.Uncovered || f.Err == nil {
		t.Errorf("get: %+v", f)
	}
	// A pending read which the check caught does not hide its own error.
	if f := failed["default/caught"]; f.Uncovered || !strings.Contains(f.Err.Error(), "a bug") {
		t.Errorf("caught: %+v", f)
	}
	// Caught and returned normally: the previous findings are kept.
	if f := failed["default/caught-ok"]; !f.Uncovered || f.Err == nil {
		t.Errorf("caught-ok: %+v", f)
	}
	if len(failed) != 4 {
		t.Errorf("failures: %v", failed)
	}
	got := map[string]bool{}
	for _, f := range res.Findings {
		got[f.Check+" "+f.Message] = true
	}
	// A type which is not served (configmaps here) is just absent. The
	// caught case is a real check-error.
	if len(res.Findings) != 3 || !got["pending no services"] || !got["pending no configmaps"] {
		t.Errorf("findings: %v", got)
	}
}

func TestStaleTypes(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "stale",
  match: { resources: ["pods"] },
  reads: ["services"],
  check(obj, ctx) {
    if (obj.metadata.name === "has") return ctx.has("services") ? [] : [{ message: "no services" }];
    return ctx.get("services", "default", "s") ? [{ message: "old service" }] : [];
  },
});`)
	since := time.Date(2025, 12, 31, 23, 50, 0, 0, time.UTC)
	svc := Item{GVR: servicesGVR, Obj: &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Service", "metadata": map[string]any{"namespace": "default", "name": "s", "uid": "s1"},
	}}}
	evaluate := func(stale bool) map[string]Failure {
		t.Helper()
		snap := NewSnapshot([]Item{pod("has"), pod("get"), svc}, []schema.GroupVersionResource{podsGVR, servicesGVR})
		if stale {
			snap.SetStale(servicesGVR.GroupResource(), since)
		}
		res, err := e.Evaluate(context.Background(), snap, nil, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		failed := map[string]Failure{}
		for _, f := range res.Failures {
			failed[f.Object] = f
		}
		for _, f := range res.Findings {
			// ctx.has: false, like for a pending type; the uncovered failure
			// keeps the previous findings of the object.
			if stale && f.Name != "has" || !stale && f.Message != "old service" {
				t.Errorf("stale %v: finding %+v", stale, f)
			}
		}
		return failed
	}
	if failed := evaluate(false); len(failed) != 0 {
		t.Errorf("not stale: failures %v", failed)
	}
	// Reads of a stale type throw (or ctx.has is false) and keep the
	// previous findings, like for a pending type.
	failed := evaluate(true)
	want := "resource services may be out of date: listing and watching it fails since 2025-12-31T23:50:00Z"
	for _, name := range []string{"default/has", "default/get"} {
		if f := failed[name]; !f.Uncovered || f.Err == nil || !strings.Contains(f.Err.Error(), want) {
			t.Errorf("%s: %+v", name, f)
		}
	}
}

func TestTestItemStripsSecretsToMetadata(t *testing.T) {
	it, err := testItem("secrets", "", map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"namespace": "ns", "name": "s"},
		"data":     map[string]any{"key": "dmFsdWU="},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := it.Obj.Object["data"]; ok || it.Obj.GetName() != "s" || it.Obj.GetUID() == "" {
		t.Errorf("got %v", it.Obj.Object)
	}
}

func TestResourcesListsReadableAvailableTypes(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "types",
  match: { resources: ["pods"] },
  reads: ["services"],
  check(pod, ctx) { return [{ message: ctx.resources().join(",") }]; },
});`)
	jobs := schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}
	res := evaluate(t, e, []Item{pod("a")}, podsGVR, servicesGVR, secretsGVR, jobs)
	if len(res.Findings) != 1 || res.Findings[0].Message != "pods,services" {
		t.Errorf("findings %+v, failures %v", res.Findings, res.Failures)
	}
	e = load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "types",
  match: { resources: ["*"] },
  check(obj, ctx) { return [{ message: ctx.resources().join(",") }]; },
});`)
	res = evaluate(t, e, []Item{pod("a")}, podsGVR, servicesGVR, secretsGVR, jobs)
	if len(res.Findings) != 1 || res.Findings[0].Message != "jobs.batch,pods,services" {
		t.Errorf("findings %+v, failures %v", res.Findings, res.Failures)
	}
}

func TestResourcesIncludesPendingTypesAndIsCached(t *testing.T) {
	// One worker: each worker has its own runtime and cache.
	e, err := Load(nil, []Source{{Path: "test.ts", Code: `
import { defineCheck } from "konmon";
let previous = null;
export default defineCheck({
  name: "types",
  match: { resources: ["*"] },
  check(obj, ctx) {
    const r = ctx.resources();
    const same = previous === r;
    previous = r;
    let frozen = false;
    try { r.push("x"); } catch (e) { frozen = true; }
    return [{ message: [r.join(","), same, frozen].join(" ") }];
  },
});`}}, Options{Timeout: time.Second, Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	jobs := schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}
	snap := NewSnapshot([]Item{pod("a"), pod("b")}, []schema.GroupVersionResource{podsGVR})
	snap.SetPending(jobs.GroupResource())
	res, err := e.Evaluate(context.Background(), snap, nil, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(res.Findings))
	for _, f := range res.Findings {
		got = append(got, f.Message)
	}
	slices.Sort(got)
	if want := []string{"jobs.batch,pods false true", "jobs.batch,pods true true"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q (failures %v)", got, want, res.Failures)
	}
}

func TestVolumeStats(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "volumes",
  match: { resources: ["pods"] },
  uses: ["volume-stats"],
  check(obj, ctx) {
    const st = ctx.volumeStats(obj);
    if (!st) return [{ message: "none" }];
    try { (st as any).usedBytes = 0; } catch (e) {}
    return [{ message: st.node + " " + st.usedBytes + " " + st.inodes + " " + st.time.toISOString() }];
  },
});`)
	if !e.UsesVolumeStats() {
		t.Fatal("UsesVolumeStats: false")
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	// Not collected yet: uncovered, the previous findings stay.
	res, err := e.Evaluate(context.Background(), NewSnapshot([]Item{pod("a")}, []schema.GroupVersionResource{podsGVR}), nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Failures) != 1 || !res.Failures[0].Uncovered || !strings.Contains(res.Failures[0].Err.Error(), "not collected yet") {
		t.Fatalf("failures: %+v", res.Failures)
	}
	if len(res.Findings) != 0 {
		t.Errorf("findings: %+v", res.Findings)
	}

	used := uint64(42)
	snap := NewSnapshot([]Item{pod("a"), pod("b")}, []schema.GroupVersionResource{podsGVR})
	snap.SetVolumeStats(map[VolumeKey]VolumeStats{{Namespace: "default", PVC: "a"}: {Node: "n1", Time: now, UsedBytes: &used}}, true)
	res, err = e.Evaluate(context.Background(), snap, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range res.Findings {
		got[f.Name] = f.Message
	}
	if len(res.Failures) != 0 || got["a"] != "n1 42 undefined 2026-01-01T00:00:00.000Z" || got["b"] != "none" {
		t.Errorf("findings %v, failures %+v", got, res.Failures)
	}

	// Some kubelet failed: a PVC without stats may be mounted there, and
	// stale stats are not used. Both keep the previous findings.
	snap = NewSnapshot([]Item{pod("a"), pod("b"), pod("c")}, []schema.GroupVersionResource{podsGVR})
	snap.SetVolumeStats(map[VolumeKey]VolumeStats{
		{Namespace: "default", PVC: "a"}: {Node: "n1", Time: now, UsedBytes: &used},
		{Namespace: "default", PVC: "c"}: {Node: "n2", Time: now, UsedBytes: &used, Stale: true},
	}, false)
	res, err = e.Evaluate(context.Background(), snap, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	failed := map[string]Failure{}
	for _, f := range res.Failures {
		failed[f.Object] = f
	}
	if len(res.Findings) != 1 || res.Findings[0].Name != "a" || len(failed) != 2 {
		t.Fatalf("findings %+v, failures %+v", res.Findings, res.Failures)
	}
	if f := failed["default/b"]; !f.Uncovered || !errors.Is(f.Err, errStatsMissing) {
		t.Errorf("b: %+v", f)
	}
	if f := failed["default/c"]; !f.Uncovered || !strings.HasPrefix(f.Err.Error(), "volume stats of default/") {
		t.Errorf("c: %+v", f)
	}
}

func TestVolumeStatsNeedsUses(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "volumes",
  match: { resources: ["pods"] },
  check(obj, ctx) { ctx.volumeStats(obj); return []; },
});`)
	if e.UsesVolumeStats() {
		t.Error("UsesVolumeStats: true")
	}
	res := evaluate(t, e, []Item{pod("a")})
	if len(res.Failures) != 1 || res.Failures[0].Uncovered || !strings.Contains(res.Failures[0].Err.Error(), `uses: ["volume-stats"]`) {
		t.Fatalf("failures: %+v", res.Failures)
	}
}

func TestContainerUsageNeedsUses(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "usage",
  match: { resources: ["pods"] },
  check(obj, ctx) { ctx.containerUsage(obj); return []; },
});`)
	if e.UsesContainerUsage() {
		t.Error("UsesContainerUsage: true")
	}
	res := evaluate(t, e, []Item{pod("a")})
	if len(res.Failures) != 1 || res.Failures[0].Uncovered || !strings.Contains(res.Failures[0].Err.Error(), `uses: ["container-usage"]`) {
		t.Fatalf("failures: %+v", res.Failures)
	}
}

// A check written for konmon before 0.1 may have a category: hygiene
// reports info only (it never alerted), health is ignored.
func TestLegacyCategory(t *testing.T) {
	e := load(t, `
export default {
  name: "tidy",
  category: "hygiene",
  severity: "warning",
  match: { resources: ["pods"] },
  check() { return [{ key: "a", message: "m" }, { key: "b", message: "m", severity: "critical" }]; },
};`)
	if d := e.Checks()[0]; d.Severity != SeverityInfo || d.LegacyCategory != "hygiene" {
		t.Errorf("definition: %+v", d)
	}
	res := evaluate(t, e, []Item{pod("a")})
	for _, f := range res.Findings {
		if f.Severity != SeverityInfo {
			t.Errorf("a finding of a hygiene check is %s, want info", f.Severity)
		}
	}
	e = load(t, `export default { name: "h", category: "health", match: { resources: ["pods"] }, check() { return []; } };`)
	if d := e.Checks()[0]; d.Severity != SeverityWarning {
		t.Errorf("health: %+v", d)
	}
	if _, err := Load(nil, []Source{{Path: "x.js", Code: `export default { name: "x", category: "nope", match: { resources: ["pods"] }, check() {} };`}}, Options{}); err == nil {
		t.Error("want an error for an unknown category")
	}
}

func TestCertificates(t *testing.T) {
	// A CA valid until 2027-01-01, base64 of PEM as in a caBundle.
	const bundle = "LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS0tLS0tCk1JSUJUekNCOTZBREFnRUNBZ0VCTUFvR0NDcUdTTTQ5QkFNQ01CZ3hGakFVQmdOVkJBTVREV05oTFRJd01qY3QKTURFdE1ERXdIaGNOTWpZd01UQXhNREF3TURBd1doY05NamN3TVRBeE1EQXdNREF3V2pBWU1SWXdGQVlEVlFRRApFdzFqWVMweU1ESTNMVEF4TFRBeE1Ga3dFd1lIS29aSXpqMENBUVlJS29aSXpqMERBUWNEUWdBRXBJTHVZWmZjCjVXdXA1MTdGVzVmWjNORWhmWG5UeFk2VDJUb25IeUtldDJ5em1EcFJnaDlLbERucGlWbFBGRnFZd2tsOEo4ckwKcHhpelhZeU15d0xUcUtNeU1EQXdEd1lEVlIwVEFRSC9CQVV3QXdFQi96QWRCZ05WSFE0RUZnUVVISmF2Mk44dwo0L3FCWmNSbWgyam5LaWVYZkRvd0NnWUlLb1pJemowRUF3SURSd0F3UkFJZ0pwcDFSNDBua2hhckhkMUp2REFoCkVHdHdPYWNsOVhwUXFjclN3S3B6bndnQ0lEM2ZiZ0dJcHM0alE1SGtxZ29XSStXNm5WczRNdzRIaTYrYnBmQ0EKUk9YRAotLS0tLUVORCBDRVJUSUZJQ0FURS0tLS0tCg=="
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "certs",
  match: { resources: ["pods"] },
  check(obj, ctx) {
    const none = ctx.certificates(null);
    const [c] = ctx.certificates(obj.metadata.annotations.bundle);
    return [{ message: [
      none.length, Object.isFrozen(none), Object.isFrozen(c), Object.isFrozen(c.dnsNames),
      c.subject, c.issuer, c.isCA, c.notAfter instanceof Date, c.notAfter.toISOString(),
      ctx.certificates("garbage").length,
    ].join(" ") }];
  },
});`)
	it := pod("a")
	it.Obj.SetAnnotations(map[string]string{"bundle": bundle})
	res := evaluate(t, e, []Item{it})
	if len(res.Failures) > 0 {
		t.Fatal(res.Failures[0].Err)
	}
	want := "0 true true true CN=ca-2027-01-01 CN=ca-2027-01-01 true true 2027-01-01T00:00:00.000Z 0"
	if len(res.Findings) != 1 || res.Findings[0].Message != want {
		t.Errorf("findings: %+v, want message %q", res.Findings, want)
	}
}

func TestAPIServerReadyzNeedsUses(t *testing.T) {
	e := load(t, `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "readyz",
  match: { resources: ["pods"] },
  check(obj, ctx) { return ctx.apiserverReadyz().failed.map((f) => ({ message: f.name })); },
});`)
	snap := NewSnapshot([]Item{pod("p")}, []schema.GroupVersionResource{podsGVR})
	snap.SetAPIServerReadyz(&APIServerReadyz{Failed: []ReadyzFailure{{Name: "etcd"}}})
	res, err := e.Evaluate(context.Background(), snap, nil, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Failures) != 1 || !strings.Contains(res.Failures[0].Err.Error(), `does not declare uses: ["apiserver-readyz"]`) {
		t.Errorf("failures: %+v", res.Failures)
	}
}

func TestOneLine(t *testing.T) {
	if got := oneLine("a\nb", 200); got != `"a\nb"` {
		t.Errorf("got %q", got)
	}
	if got := oneLine("äbcdef", 4); got != "äbc…" {
		t.Errorf("got %q", got)
	}
	if got := oneLine("plain", 200); got != "plain" {
		t.Errorf("got %q", got)
	}
}
