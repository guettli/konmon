package monitor

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/watch"
)

var (
	t0      = time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	jobsGVR = schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}
)

type fakeSource struct {
	synced  bool
	items   []watch.Item
	pending []watch.PendingType
	stale   []watch.StaleType
	extra   []schema.GroupVersionResource // available besides jobs
}

func (f *fakeSource) Pending() []watch.PendingType { return f.pending }
func (f *fakeSource) Stale() []watch.StaleType     { return f.stale }

func (f *fakeSource) Synced() bool           { return f.synced }
func (f *fakeSource) Snapshot() []watch.Item { return f.items }
func (f *fakeSource) Available() []schema.GroupVersionResource {
	return append([]schema.GroupVersionResource{jobsGVR}, f.extra...)
}

type recordingNotifier struct {
	firing, resolved []store.FindingRow
}

func (r *recordingNotifier) Notify(_ context.Context, _ time.Time, firing, resolved []store.FindingRow) error {
	r.firing, r.resolved = firing, resolved
	return nil
}

func job(name, uid string, failed bool, heartbeat string) *unstructured.Unstructured {
	status := "False"
	if failed {
		status = "True"
	}
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "batch/v1",
		"kind":       "Job",
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type": "Failed", "status": status, "reason": "BackoffLimitExceeded",
					"lastHeartbeatTime": heartbeat,
				},
			},
		},
	}}
	obj.SetNamespace("ns")
	obj.SetName(name)
	obj.SetUID(types.UID(uid))
	return obj
}

// flaky throws for jobs named "flaky" whose Failed condition is False, so
// tests can make a check fail for an object that had findings.
const flaky = `
import { defineCheck } from "konmon";
export default defineCheck({
  name: "flaky",
  match: { resources: ["jobs.batch"] },
  check(job) {
    if (job.metadata.name !== "flaky") return [];
    if (job.status.conditions[0].status === "False") throw new Error("boom");
    return [{ message: "job failed" }];
  },
});`

// needsServices reports every job, but only when services are known.
const needsServices = `
export default {
  name: "needs-services",
  match: { resources: ["jobs.batch"] },
  reads: ["services"],
  check(job, ctx) { return ctx.has("services") ? [{ message: "job without service" }] : []; },
};`

const tidy = `
export default {
  name: "tidy",
  severity: "info",
  match: { resources: ["jobs.batch"] },
  check(job) { return [{ message: "jobs should have labels" }]; },
};`

func newTestMonitor(t *testing.T, src Source, n Notifier) (*Monitor, *store.Store) {
	t.Helper()
	engine, err := checks.Load(checks.CoreFiles().Sources, []checks.Source{
		{Path: "flaky.ts", Code: flaky}, {Path: "tidy.js", Code: tidy}, {Path: "needs-services.js", Code: needsServices},
	}, checks.Options{Workers: 2})
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	m := New(Config{
		Checks:            engine,
		ExcludeNamespaces: []string{"ignored-*"},
		StoreRevisions:    func(schema.GroupResource) bool { return true },
		For:               time.Minute,
		EvalInterval:      30 * time.Second,
		ResendResolved:    15 * time.Minute,
		Log:               slog.New(slog.DiscardHandler),
	}, st, src, n)
	return m, st
}

func TestContentHashIgnoresHeartbeatAndResourceVersion(t *testing.T) {
	a := job("j", "u1", false, "t1")
	b := job("j", "u1", false, "t2")
	b.SetResourceVersion("42")
	c := job("j", "u1", true, "t1")
	ha, _ := contentHash(a)
	hb, _ := contentHash(b)
	hc, _ := contentHash(c)
	if ha != hb {
		t.Error("heartbeat or resourceVersion change should not change the hash")
	}
	if ha == hc {
		t.Error("status change should change the hash")
	}
	if _, found, _ := unstructured.NestedSlice(b.Object, "status", "conditions"); !found {
		t.Error("contentHash must not modify the object")
	}
}

func TestApplyRecordsConditionHistory(t *testing.T) {
	m, st := newTestMonitor(t, &fakeSource{}, nil)
	ctx := context.Background()
	steps := []any{
		watch.Upsert{GVR: jobsGVR, Obj: job("j", "u1", false, "t1")},
		watch.Upsert{GVR: jobsGVR, Obj: job("j", "u1", false, "t2")}, // heartbeat only
		watch.Upsert{GVR: jobsGVR, Obj: job("j", "u1", true, "t3")},
		watch.Upsert{GVR: jobsGVR, Obj: job("x", "u2", true, "t1").DeepCopy()},
	}
	for i, ev := range steps {
		if err := m.apply(ctx, []any{ev}, t0.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	history, err := st.ConditionHistory(ctx, "u1", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history[1].Status != "True" {
		t.Errorf("want 2 history rows ending with Failed=True, got %+v", history)
	}
	revs, err := st.Revisions(ctx, "u1", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) != 2 {
		t.Errorf("want 2 revisions (heartbeat skipped), got %d", len(revs))
	}

	// Synced without u2: it was deleted while konmon was not watching.
	if err := m.apply(ctx, []any{watch.Synced{GVR: jobsGVR, UIDs: map[string]struct{}{"u1": {}}}}, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	objs, err := st.FindObjects(ctx, "jobs", "batch", "ns", "x")
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 1 || objs[0].DeletedAt.IsZero() {
		t.Errorf("x should be marked deleted: %+v", objs)
	}
}

func TestApplySkipsExcludedNamespaces(t *testing.T) {
	m, st := newTestMonitor(t, &fakeSource{}, nil)
	obj := job("j", "u1", true, "")
	obj.SetNamespace("ignored-team")
	if err := m.apply(context.Background(), []any{watch.Upsert{GVR: jobsGVR, Obj: obj}}, t0); err != nil {
		t.Fatal(err)
	}
	objs, err := st.FindObjects(context.Background(), "jobs", "", "", "j")
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 0 {
		t.Errorf("object in excluded namespace was stored: %+v", objs)
	}
}

func TestExcludedNamespace(t *testing.T) {
	m := &Monitor{cfg: Config{Namespaces: []string{"app-*", "db"}, ExcludeNamespaces: []string{"app-test"}}}
	for _, tc := range []struct {
		namespace string
		want      bool
	}{
		{"", false}, // cluster-scoped
		{"app-a", false},
		{"db", false},
		{"app-test", true}, // ExcludeNamespaces wins
		{"kube-system", true},
	} {
		if got := m.excluded(tc.namespace); got != tc.want {
			t.Errorf("excluded(%q) = %v, want %v", tc.namespace, got, tc.want)
		}
	}
	all := &Monitor{}
	if all.excluded("kube-system") {
		t.Error("without Namespaces every namespace is looked into")
	}
}

// Objects outside of --namespace are neither stored nor checked.
func TestSkipsNamespacesWhichAreNotLookedInto(t *testing.T) {
	src := &fakeSource{synced: true}
	m, st := newTestMonitor(t, src, nil)
	m.cfg.Namespaces = []string{"watched-*"}
	ctx := context.Background()
	other := job("j", "u1", true, "") // namespace "ns"
	watched := job("w", "u2", true, "")
	watched.SetNamespace("watched-a")
	src.items = []watch.Item{{GVR: jobsGVR, Obj: other}, {GVR: jobsGVR, Obj: watched}}
	batch := []any{watch.Upsert{GVR: jobsGVR, Obj: other}, watch.Upsert{GVR: jobsGVR, Obj: watched}}
	if err := m.apply(ctx, batch, t0); err != nil {
		t.Fatal(err)
	}
	if err := m.Evaluate(ctx, t0); err != nil {
		t.Fatal(err)
	}
	objs, err := st.FindObjects(ctx, "jobs", "", "", "j")
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 0 {
		t.Errorf("object outside of --namespace was stored: %+v", objs)
	}
	if objs, err = st.FindObjects(ctx, "jobs", "", "", "w"); err != nil {
		t.Fatal(err)
	}
	if len(objs) != 1 {
		t.Errorf("object of --namespace was not stored: %+v", objs)
	}
	open, err := st.FindingsAt(ctx, t0)
	if err != nil {
		t.Fatal(err)
	}
	namespaces := map[string]bool{}
	for _, r := range open {
		namespaces[r.Finding.Namespace] = true
	}
	if namespaces["ns"] {
		t.Error("finding of an object outside of --namespace")
	}
	if !namespaces["watched-a"] {
		t.Errorf("no finding of the object of --namespace: %+v", open)
	}
}

func TestEvaluateFiresAfterForAndResolves(t *testing.T) {
	src := &fakeSource{}
	n := &recordingNotifier{}
	m, _ := newTestMonitor(t, src, n)
	ctx := context.Background()

	src.items = []watch.Item{{GVR: jobsGVR, Obj: job("j", "u1", true, "")}}
	if err := m.Evaluate(ctx, t0); err != nil {
		t.Fatal(err)
	}
	if !m.LastEvaluation().IsZero() {
		t.Fatal("must not evaluate before the source is synced")
	}

	src.synced = true
	if err := m.Evaluate(ctx, t0); err != nil {
		t.Fatal(err)
	}
	if len(n.firing) != 0 {
		t.Errorf("finding is pending, should not fire yet: %+v", n.firing)
	}
	if err := m.Evaluate(ctx, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(n.firing) != 1 {
		t.Fatalf("finding should fire after For, got %+v", n.firing)
	}

	src.items = []watch.Item{{GVR: jobsGVR, Obj: job("j", "u1", false, "")}}
	if err := m.Evaluate(ctx, t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(n.firing) != 0 || len(n.resolved) != 1 {
		t.Errorf("want 0 firing, 1 resolved; got %d, %d", len(n.firing), len(n.resolved))
	}
	if err := m.Evaluate(ctx, t0.Add(20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(n.resolved) != 0 {
		t.Errorf("resolved alert should not be re-sent after ResendResolved: %+v", n.resolved)
	}
}

func TestFiringAlertsStayWhileTheSourceIsNotSyncedOrPending(t *testing.T) {
	src := &fakeSource{synced: true}
	n := &recordingNotifier{}
	m, _ := newTestMonitor(t, src, n)
	ctx := context.Background()
	src.items = []watch.Item{{GVR: jobsGVR, Obj: job("j", "u1", true, "")}}
	for _, at := range []time.Duration{0, time.Minute} {
		if err := m.Evaluate(ctx, t0.Add(at)); err != nil {
			t.Fatal(err)
		}
	}
	if len(n.firing) != 1 {
		t.Fatalf("want 1 firing, got %+v", n.firing)
	}

	// The informer of jobs is replaced (a new preferred version): its
	// objects are missing, the finding stays open.
	src.items, src.pending = nil, []watch.PendingType{{GroupResource: jobsGVR.GroupResource(), Stuck: true}}
	if err := m.Evaluate(ctx, t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(n.firing) != 1 || len(n.resolved) != 0 {
		t.Errorf("pending type: want 1 firing, 0 resolved; got %d, %d", len(n.firing), len(n.resolved))
	}

	// Not synced (e.g. after a restart): no evaluation, but the open
	// alerts are sent again; not after a long downtime.
	src.items, src.pending = []watch.Item{{GVR: jobsGVR, Obj: job("j", "u1", true, "")}}, nil
	if err := m.Evaluate(ctx, t0.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	src.synced = false
	n.firing = nil
	if err := m.Evaluate(ctx, t0.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(n.firing) != 1 {
		t.Errorf("not synced: want the firing alert again, got %+v", n.firing)
	}
	n.firing = nil
	if err := m.Evaluate(ctx, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(n.firing) != 0 {
		t.Errorf("not synced after a long downtime: want no alert from the stale store, got %+v", n.firing)
	}
}

func TestFindingsOfChecksWhichReadAPendingTypeStay(t *testing.T) {
	services := schema.GroupVersionResource{Version: "v1", Resource: "services"}
	src := &fakeSource{synced: true, extra: []schema.GroupVersionResource{services}}
	n := &recordingNotifier{}
	m, st := newTestMonitor(t, src, n)
	ctx := context.Background()
	src.items = []watch.Item{{GVR: jobsGVR, Obj: job("j", "u1", false, "")}}
	if err := m.Evaluate(ctx, t0); err != nil {
		t.Fatal(err)
	}
	// The services informer is replaced: not available, pending.
	src.extra, src.pending = nil, []watch.PendingType{{GroupResource: services.GroupResource()}}
	if err := m.Evaluate(ctx, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	open, err := st.FindingsAt(ctx, t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range open {
		if r.Finding.Check == "needs-services" && r.ResolvedAt.IsZero() {
			found = true
		}
	}
	if !found {
		t.Error("the finding of a check which reads a pending type resolved")
	}
	// Stuck: the check cannot run for the job (not even ctx.has), so its
	// finding stays, without a check-error finding.
	src.pending[0].Stuck = true
	if err := m.Evaluate(ctx, t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	open, err = st.FindingsAt(ctx, t0.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	found = false
	for _, r := range open {
		if r.Finding.Check == checks.ErrorCheck {
			t.Errorf("check-error finding for a stuck type: %+v", r.Finding)
		}
		if r.Finding.Check == "needs-services" && r.ResolvedAt.IsZero() {
			found = true
		}
	}
	if !found {
		t.Error("the finding of a check which reads a stuck type resolved")
	}
}

func TestEvaluateDoesNotReportPendingResolved(t *testing.T) {
	src := &fakeSource{synced: true}
	n := &recordingNotifier{}
	m, _ := newTestMonitor(t, src, n)
	ctx := context.Background()
	src.items = []watch.Item{{GVR: jobsGVR, Obj: job("j", "u1", true, "")}}
	if err := m.Evaluate(ctx, t0); err != nil {
		t.Fatal(err)
	}
	src.items = nil
	if err := m.Evaluate(ctx, t0.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	if len(n.resolved) != 0 {
		t.Errorf("a finding which never fired must not be sent as resolved: %+v", n.resolved)
	}
}

func firingChecks(rows []store.FindingRow) []string {
	result := make([]string, 0, len(rows))
	for _, r := range rows {
		result = append(result, r.Finding.Check+" "+r.Finding.Name)
	}
	return result
}

func TestEvaluateKeepsFindingsOfFailedChecksAndSkipsInfo(t *testing.T) {
	src := &fakeSource{synced: true}
	n := &recordingNotifier{}
	m, st := newTestMonitor(t, src, n)
	ctx := context.Background()
	src.items = []watch.Item{{GVR: jobsGVR, Obj: job("flaky", "u1", true, "")}}
	if err := m.Evaluate(ctx, t0); err != nil {
		t.Fatal(err)
	}
	if err := m.Evaluate(ctx, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := firingChecks(n.firing); len(got) != 2 || got[0] != "conditions flaky" || got[1] != "flaky flaky" {
		t.Fatalf("want conditions and flaky firing (not the info check), got %v", got)
	}

	// The check throws now: its finding must stay open with its start
	// time, and a check-error finding opens.
	src.items = []watch.Item{{GVR: jobsGVR, Obj: job("flaky", "u1", false, "")}}
	if err := m.Evaluate(ctx, t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	open, err := st.FindingsAt(ctx, t0.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(open))
	for _, r := range open {
		names = append(names, r.Finding.Check)
		if r.Finding.Check == "flaky" && !r.FirstSeen.Equal(t0) {
			t.Errorf("flaky finding was reopened: %+v", r)
		}
	}
	want := map[string]bool{"flaky": true, checks.ErrorCheck: true, "tidy": true}
	if len(names) != len(want) {
		t.Fatalf("open findings: %v", names)
	}
	for _, name := range names {
		if !want[name] {
			t.Errorf("unexpected open finding %s", name)
		}
	}
	if len(n.resolved) != 1 || n.resolved[0].Finding.Check != "conditions" {
		t.Errorf("only the conditions finding is resolved: %+v", n.resolved)
	}
}

func TestAbortedEvaluationResendsFiringAlerts(t *testing.T) {
	src := &fakeSource{synced: true}
	n := &recordingNotifier{}
	m, _ := newTestMonitor(t, src, n)
	ctx := context.Background()
	src.items = []watch.Item{{GVR: jobsGVR, Obj: job("j", "u1", true, "")}}
	if err := m.Evaluate(ctx, t0); err != nil {
		t.Fatal(err)
	}
	if err := m.Evaluate(ctx, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(n.firing) != 1 {
		t.Fatalf("want 1 firing, got %d", len(n.firing))
	}
	n.firing = nil
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := m.Evaluate(cancelled, t0.Add(2*time.Minute)); err == nil {
		t.Fatal("want an error for an aborted evaluation")
	}
	if len(n.firing) != 1 {
		t.Errorf("firing alerts must be re-sent after an aborted evaluation, got %d", len(n.firing))
	}
}

func TestCheckForSecondsOverridesFor(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	engine, err := checks.Load(nil, []checks.Source{{Path: "slow.js", Code: `
export default { name: "slow", forSeconds: 300, match: { resources: ["jobs.batch"] }, check() { return [{ message: "x" }]; } };`}},
		checks.Options{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	src := &fakeSource{synced: true, items: []watch.Item{{GVR: jobsGVR, Obj: job("j", "u1", false, "")}}}
	n := &recordingNotifier{}
	m := New(Config{
		Checks: engine, For: time.Minute, EvalInterval: 30 * time.Second, ResendResolved: 15 * time.Minute,
		Log: slog.New(slog.DiscardHandler),
	}, st, src, n)
	ctx := context.Background()
	for _, at := range []time.Duration{0, 2 * time.Minute} {
		if err := m.Evaluate(ctx, t0.Add(at)); err != nil {
			t.Fatal(err)
		}
	}
	if len(n.firing) != 0 {
		t.Fatalf("must not fire before forSeconds (5m): %d", len(n.firing))
	}
	if err := m.Evaluate(ctx, t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(n.firing) != 1 {
		t.Fatalf("must fire after forSeconds: %d", len(n.firing))
	}
}

func TestCheckIntervalKeepsFindings(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	// It finds something at its first run only, and counts its runs.
	engine, err := checks.Load(nil, []checks.Source{{Path: "rare.js", Code: `
let runs = 0;
export default { name: "rare", intervalSeconds: 600, forSeconds: 1, match: { resources: ["jobs.batch"] },
  check() { runs++; return runs === 1 ? [{ message: "x" }] : []; } };`}},
		checks.Options{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	src := &fakeSource{synced: true, items: []watch.Item{{GVR: jobsGVR, Obj: job("j", "u1", false, "")}}}
	n := &recordingNotifier{}
	m := New(Config{
		Checks: engine, For: time.Minute, EvalInterval: 30 * time.Second, ResendResolved: 15 * time.Minute,
		Log: slog.New(slog.DiscardHandler),
	}, st, src, n)
	ctx := context.Background()
	for _, at := range []time.Duration{0, 30 * time.Second, 9*time.Minute + 30*time.Second} {
		if err := m.Evaluate(ctx, t0.Add(at)); err != nil {
			t.Fatal(err)
		}
		if at > 0 && len(n.firing) != 1 {
			t.Fatalf("at %s: the finding must stay open until the check runs again: %d firing", at, len(n.firing))
		}
	}
	if err := m.Evaluate(ctx, t0.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(n.firing) != 0 || len(n.resolved) != 1 {
		t.Fatalf("the second run must resolve it: %d firing, %d resolved", len(n.firing), len(n.resolved))
	}
}

func TestIgnoreRuleStartsAndStopsMatching(t *testing.T) {
	src := &fakeSource{synced: true}
	n := &recordingNotifier{}
	m, _ := newTestMonitor(t, src, n)
	ctx := context.Background()
	src.items = []watch.Item{{GVR: jobsGVR, Obj: job("j", "u1", true, "")}}
	ignoreUntil := time.Time{}
	m.cfg.Ignore = func(_ *checks.Finding, now time.Time) string {
		if now.Before(ignoreUntil) {
			return "rule"
		}
		return ""
	}
	eval := func(at time.Duration) {
		t.Helper()
		n.firing, n.resolved = nil, nil
		if err := m.Evaluate(ctx, t0.Add(at)); err != nil {
			t.Fatal(err)
		}
	}
	eval(0)
	eval(time.Minute)
	if len(n.firing) != 1 {
		t.Fatalf("want 1 firing, got %d", len(n.firing))
	}
	// A rule starts to match: the alert is resolved.
	ignoreUntil = t0.Add(5 * time.Minute)
	eval(2 * time.Minute)
	if len(n.firing) != 0 || len(n.resolved) != 1 {
		t.Fatalf("ignored finding: firing %d, resolved %d", len(n.firing), len(n.resolved))
	}
	// The rule expires: the finding opens again and fires only after For.
	eval(5 * time.Minute)
	if len(n.firing) != 0 {
		t.Errorf("must not fire before For after the rule expired, got %d", len(n.firing))
	}
	eval(6 * time.Minute)
	if len(n.firing) != 1 {
		t.Errorf("want firing again after For, got %d", len(n.firing))
	}
}

func TestRunEvaluatesAsSoonAsSynced(t *testing.T) {
	src := &fakeSource{synced: true}
	m, _ := newTestMonitor(t, src, nil) // EvalInterval 30s
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx, make(chan any)) }()
	for deadline := time.Now().Add(5 * time.Second); m.LastEvaluation().IsZero() && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if m.LastEvaluation().IsZero() {
		t.Error("the first evaluation should run right after the sync, not one EvalInterval later")
	}
	if m.Evaluations() != 1 {
		t.Errorf("Evaluations() = %d, want 1", m.Evaluations())
	}
}

func TestEscalateRaisesSeverityOfLongFindings(t *testing.T) {
	src := &fakeSource{synced: true}
	n := &recordingNotifier{}
	m, _ := newTestMonitor(t, src, n)
	ctx := context.Background()
	m.cfg.Escalate = func(f *checks.Finding, openFor time.Duration, _ time.Time) (string, time.Duration, string) {
		if openFor >= 10*time.Minute && f.Check == "conditions" {
			return "critical", 10 * time.Minute, "rule"
		}
		return f.Severity, 0, ""
	}
	src.items = []watch.Item{{GVR: jobsGVR, Obj: job("j", "u1", true, "")}}
	eval := func(at time.Duration) {
		t.Helper()
		n.firing, n.resolved = nil, nil
		if err := m.Evaluate(ctx, t0.Add(at)); err != nil {
			t.Fatal(err)
		}
	}
	eval(0)
	eval(time.Minute)
	if len(n.firing) != 1 || n.firing[0].Finding.Severity != "warning" {
		t.Fatalf("want 1 warning firing, got %+v", n.firing)
	}
	eval(10 * time.Minute)
	if len(n.firing) != 1 || n.firing[0].Finding.Severity != "critical" {
		t.Fatalf("want it escalated to critical, got %+v", n.firing)
	}
	if err := m.notifyOpen(ctx, t0.Add(10*time.Minute), 0); err != nil {
		t.Fatal(err)
	}
	if len(n.firing) != 1 || n.firing[0].Finding.Severity != "critical" {
		t.Fatalf("notifyOpen: want critical, got %+v", n.firing)
	}
	src.items = []watch.Item{{GVR: jobsGVR, Obj: job("j", "u1", false, "")}}
	eval(11 * time.Minute)
	if len(n.resolved) != 1 || n.resolved[0].Finding.Severity != "critical" {
		t.Fatalf("resolved alert must keep the escalated severity, got %+v", n.resolved)
	}
}

// An escalate rule can raise info, which never alerts, so that it alerts.
func TestEscalateInfoAlerts(t *testing.T) {
	src := &fakeSource{synced: true}
	n := &recordingNotifier{}
	m, _ := newTestMonitor(t, src, n)
	ctx := context.Background()
	m.cfg.Escalate = func(f *checks.Finding, openFor time.Duration, _ time.Time) (string, time.Duration, string) {
		if openFor >= 5*time.Minute && f.Check == "tidy" {
			return "warning", 5 * time.Minute, "rule"
		}
		return f.Severity, 0, ""
	}
	src.items = []watch.Item{{GVR: jobsGVR, Obj: job("j", "u1", false, "")}}
	for _, at := range []time.Duration{0, time.Minute, 5 * time.Minute} {
		n.firing = nil
		if err := m.Evaluate(ctx, t0.Add(at)); err != nil {
			t.Fatal(err)
		}
		got := firingChecks(n.firing)
		if want := at >= 5*time.Minute; slices.Contains(got, "tidy j") != want {
			t.Fatalf("at %v: tidy firing = %v, want %v (%v)", at, !want, want, got)
		}
	}
}

// A finding which goes away before it fired is not sent as resolved.
func TestResolvedOnlyIfFired(t *testing.T) {
	src := &fakeSource{synced: true}
	n := &recordingNotifier{}
	m, _ := newTestMonitor(t, src, n) // --for 1m, evaluations every 30s
	ctx := context.Background()
	for _, ev := range []struct {
		at     time.Duration
		failed bool
	}{{0, true}, {30 * time.Second, true}, {time.Minute, false}} {
		src.items = []watch.Item{{GVR: jobsGVR, Obj: job("j", "u1", ev.failed, "")}}
		n.firing, n.resolved = nil, nil
		if err := m.Evaluate(ctx, t0.Add(ev.at)); err != nil {
			t.Fatal(err)
		}
		if got := firingChecks(n.firing); slices.Contains(got, "conditions j") {
			t.Fatalf("at %v: fired before --for: %v", ev.at, got)
		}
	}
	if got := firingChecks(n.resolved); slices.Contains(got, "conditions j") {
		t.Errorf("resolved without having fired: %v", got)
	}
}

type failingNotifier struct{ err error }

func (f *failingNotifier) Notify(context.Context, time.Time, []store.FindingRow, []store.FindingRow) error {
	return f.err
}

func TestNotifyFailureIsLoggedOnce(t *testing.T) {
	src := &fakeSource{}
	n := &failingNotifier{err: errors.New("connection refused")}
	m, st := newTestMonitor(t, src, n)
	var logs bytes.Buffer
	m.cfg.Log = slog.New(slog.NewTextHandler(&logs, nil))
	ctx := context.Background()

	// Not synced yet: the alerts of the store are sent, and that fails.
	var ne *notifyError
	if err := m.Evaluate(ctx, t0); !errors.As(err, &ne) {
		t.Fatalf("not synced: want a notify error, got %v", err)
	}
	src.synced = true
	if err := m.Evaluate(ctx, t0); !errors.As(err, &ne) {
		t.Fatalf("want a notify error, got %v", err)
	}
	if m.LastEvaluation().IsZero() {
		t.Error("the evaluation worked, only notifying failed")
	}
	for i := range 3 {
		m.evaluated(ctx, m.Evaluate(ctx, t0.Add(time.Duration(i+1)*30*time.Second)))
	}
	// Another error while notifying fails: no "again".
	m.evaluated(ctx, errors.New("boom"))
	n.err = nil
	m.evaluated(ctx, m.Evaluate(ctx, t0.Add(2*time.Minute)))
	m.evaluated(ctx, m.Evaluate(ctx, t0.Add(3*time.Minute)))
	// Shutting down: a cancelled request is not logged as Alertmanager down.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	m.evaluated(cancelled, &notifyError{context.Canceled})

	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if _, rest, ok := strings.Cut(l, " level="); ok && !strings.Contains(l, "first evaluation finished") {
			lines = append(lines, "level="+rest)
		}
	}
	want := []string{
		`level=WARN msg="cannot send alerts to Alertmanager; every evaluation tries again" err="connection refused"`,
		`level=ERROR msg="evaluation failed" err=boom`,
		`level=INFO msg="sending alerts to Alertmanager again"`,
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("got log lines\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}

	// A store error while collecting the open alerts is no notify error.
	src.synced = false
	_ = st.Close()
	if err := m.Evaluate(ctx, t0.Add(4*time.Minute)); err == nil || errors.As(err, &ne) {
		t.Errorf("store error: want a plain error, got %v", err)
	}
}

func TestObservePodAlsoWhenNotStored(t *testing.T) {
	m, _ := newTestMonitor(t, &fakeSource{}, nil)
	// Pods are not stored (no check matches them here).
	m.cfg.StoreType = func(schema.GroupResource) bool { return false }
	var mu sync.Mutex
	var seen []string
	m.cfg.ObservePod = func(obj *unstructured.Unstructured) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, obj.GetNamespace()+"/"+obj.GetName())
	}
	pod := func(ns, name string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"namespace": ns, "name": name, "uid": name},
		}}
	}
	var secrets []string
	m.cfg.ObserveSecret = func(obj *unstructured.Unstructured) {
		mu.Lock()
		defer mu.Unlock()
		secrets = append(secrets, obj.GetNamespace()+"/"+obj.GetName())
	}
	var forgotten []string
	m.cfg.ForgetSecret = func(uid string) {
		mu.Lock()
		defer mu.Unlock()
		forgotten = append(forgotten, uid)
	}
	podsGVR := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	secretsGVR := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
	events := make(chan any, 6)
	events <- watch.Upsert{GVR: secretsGVR, Obj: pod("shop", "db")}
	events <- watch.Delete{GVR: secretsGVR, UID: "db"}
	events <- watch.Upsert{GVR: secretsGVR, Obj: pod("ignored-x", "db")}
	events <- watch.Upsert{GVR: podsGVR, Obj: pod("shop", "web")}
	events <- watch.Upsert{GVR: podsGVR, Obj: pod("ignored-x", "other")}
	events <- watch.Upsert{GVR: jobsGVR, Obj: pod("shop", "notapod")}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx, events) }()
	for deadline := time.Now().Add(5 * time.Second); len(events) > 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0] != "shop/web" {
		t.Errorf("observed %v, want [shop/web]", seen)
	}
	if len(secrets) != 1 || secrets[0] != "shop/db" {
		t.Errorf("observed Secrets %v, want [shop/db]", secrets)
	}
	if len(forgotten) != 1 || forgotten[0] != "db" {
		t.Errorf("forgotten Secrets %v, want [db]", forgotten)
	}
}

func TestWithoutManagedFields(t *testing.T) {
	obj := map[string]any{"kind": "ConfigMap", "metadata": map[string]any{
		"name": "x", "managedFields": []any{map[string]any{"manager": "kubectl"}},
	}}
	got := withoutManagedFields(obj)
	if _, ok := got["metadata"].(map[string]any)["managedFields"]; ok || got["metadata"].(map[string]any)["name"] != "x" || got["kind"] != "ConfigMap" {
		t.Errorf("got %v", got)
	}
	if _, ok := obj["metadata"].(map[string]any)["managedFields"]; !ok {
		t.Error("the object itself was changed")
	}
}
