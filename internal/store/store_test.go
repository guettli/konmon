package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/checks"
)

var t0 = time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func update(t *testing.T, s *Store, fn func(tx *Tx) error) {
	t.Helper()
	if err := s.Update(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
}

var podRef = ObjectRef{
	GVR:  schema.GroupVersionResource{Version: "v1", Resource: "pods"},
	Kind: "Pod", Namespace: "ns", Name: "p1", UID: "uid-1",
}

func TestReopenKeepsSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.db")
	for range 2 {
		s, err := Open(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		_ = s.Close()
	}
}

func TestUpsertObjectSkipsUnchangedHash(t *testing.T) {
	s := openTestStore(t)
	var changes []bool
	update(t, s, func(tx *Tx) error {
		for i, hash := range []string{"a", "a", "b"} {
			changed, err := tx.UpsertObject(podRef, "1", hash, []byte(`{"n":1}`), true, t0.Add(time.Duration(i)*time.Second))
			if err != nil {
				return err
			}
			changes = append(changes, changed)
		}
		return nil
	})
	if changes[0] != true || changes[1] != false || changes[2] != true {
		t.Errorf("changes = %v, want [true false true]", changes)
	}
	revs, err := s.Revisions(context.Background(), "uid-1", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) != 2 || string(revs[0].Object) != `{"n":1}` {
		t.Errorf("unexpected revisions: %+v", revs)
	}
}

func TestUpdateConditionsRecordsOnlyChanges(t *testing.T) {
	s := openTestStore(t)
	ready := Condition{Type: "Ready", Status: "True", LastTransitionTime: "t1"}
	notReady := Condition{Type: "Ready", Status: "False", Reason: "Crash", LastTransitionTime: "t2"}
	scheduled := Condition{Type: "PodScheduled", Status: "True"}

	steps := []struct {
		conditions []Condition
		wantRows   int
	}{
		{[]Condition{ready, scheduled}, 2},
		{[]Condition{ready, scheduled}, 0},
		{[]Condition{{Type: "Ready", Status: "True", LastTransitionTime: "t9"}, scheduled}, 0}, // only time changed
		{[]Condition{notReady, scheduled}, 1},
		{[]Condition{notReady}, 1}, // PodScheduled removed
	}
	for i, step := range steps {
		update(t, s, func(tx *Tx) error {
			n, err := tx.UpdateConditions("uid-1", step.conditions, t0.Add(time.Duration(i)*time.Minute))
			if n != step.wantRows {
				t.Errorf("step %d: %d history rows, want %d", i, n, step.wantRows)
			}
			return err
		})
	}
	history, err := s.ConditionHistory(context.Background(), "uid-1", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 4 {
		t.Fatalf("got %d history rows, want 4: %+v", len(history), history)
	}
	last := history[3]
	if last.Change != "removed" || last.Type != "PodScheduled" {
		t.Errorf("last row = %+v, want removed PodScheduled", last)
	}
}

func TestMarkMissingDeleted(t *testing.T) {
	s := openTestStore(t)
	other := podRef
	other.Name, other.UID = "p2", "uid-2"
	update(t, s, func(tx *Tx) error {
		for _, r := range []ObjectRef{podRef, other} {
			if _, err := tx.UpsertObject(r, "1", "h", []byte("{}"), false, t0); err != nil {
				return err
			}
		}
		n, err := tx.MarkMissingDeleted(podRef.GVR.GroupResource(), map[string]struct{}{"uid-1": {}}, t0.Add(time.Hour))
		if n != 1 {
			t.Errorf("marked %d deleted, want 1", n)
		}
		return err
	})
	objs, err := s.FindObjects(context.Background(), "pod", "", "ns", "p2")
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 1 || !objs[0].DeletedAt.Equal(t0.Add(time.Hour)) {
		t.Errorf("expected p2 deleted at t0+1h, got %+v", objs)
	}
}

func finding(name string) checks.Finding {
	return checks.Finding{
		Check: "conditions", GVR: podRef.GVR, Namespace: "ns", Name: name,
		UID: "uid-" + name, Key: "Ready", Condition: "Ready", Message: "Condition Ready=False",
	}
}

func TestSyncFindingsOpensAndResolves(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	sync := func(at time.Time, fs ...checks.Finding) (open, resolved []FindingRow) {
		update(t, s, func(tx *Tx) error {
			var err error
			open, resolved, err = tx.SyncFindings(fs, nil, at)
			return err
		})
		return open, resolved
	}

	open, _ := sync(t0, finding("a"), finding("b"))
	if len(open) != 2 {
		t.Fatalf("want 2 open, got %d", len(open))
	}
	open, resolved := sync(t0.Add(time.Minute), finding("a"))
	if len(open) != 1 || !open[0].FirstSeen.Equal(t0) {
		t.Errorf("finding a should stay open since t0: %+v", open)
	}
	if len(resolved) != 1 || resolved[0].Finding.Name != "b" {
		t.Errorf("finding b should be resolved: %+v", resolved)
	}
	// b comes back: a new period starts.
	open, _ = sync(t0.Add(2*time.Minute), finding("a"), finding("b"))
	if len(open) != 2 {
		t.Fatalf("want 2 open, got %d", len(open))
	}

	at, err := s.FindingsAt(ctx, t0.Add(90*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(at) != 1 || at[0].Finding.Name != "a" {
		t.Errorf("at t0+90s only a was open, got %+v", at)
	}
	hist, err := s.FindingsOfObject(ctx, "uid-b", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 2 {
		t.Errorf("b should have two periods, got %d", len(hist))
	}
}

func TestSyncFindingsKeepsFindingsOfFailedChecks(t *testing.T) {
	s := openTestStore(t)
	update(t, s, func(tx *Tx) error {
		_, _, err := tx.SyncFindings([]checks.Finding{finding("a"), finding("b")}, nil, t0)
		return err
	})
	var open, resolved []FindingRow
	update(t, s, func(tx *Tx) error {
		var err error
		open, resolved, err = tx.SyncFindings(nil, func(r *FindingRow) bool { return r.Finding.Name == "a" }, t0.Add(time.Minute))
		return err
	})
	if len(open) != 1 || open[0].Finding.Name != "a" || !open[0].FirstSeen.Equal(t0) {
		t.Errorf("a should stay open since t0: %+v", open)
	}
	if len(resolved) != 1 || resolved[0].Finding.Name != "b" {
		t.Errorf("b should be resolved: %+v", resolved)
	}
}

func TestConditionHistorySinceAndObjects(t *testing.T) {
	s := openTestStore(t)
	update(t, s, func(tx *Tx) error {
		if _, err := tx.UpsertObject(podRef, "1", "h", []byte(`{"kind":"Pod"}`), false, t0); err != nil {
			return err
		}
		if _, err := tx.UpdateConditions("uid-1", []Condition{{Type: "Ready", Status: "False"}}, t0); err != nil {
			return err
		}
		_, err := tx.UpdateConditions("uid-1", []Condition{{Type: "Ready", Status: "True"}}, t0.Add(time.Hour))
		return err
	})
	h, err := s.ConditionHistorySince(context.Background(), t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(h["uid-1"]) != 1 || h["uid-1"][0].Status != "True" {
		t.Errorf("history: %+v", h)
	}
	var seen []string
	err = s.Objects(context.Background(), func(ref ObjectRef, data []byte) error {
		seen = append(seen, ref.Name+" "+string(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0] != `p1 {"kind":"Pod"}` {
		t.Errorf("objects: %v", seen)
	}
}

func TestPrune(t *testing.T) {
	s := openTestStore(t)
	update(t, s, func(tx *Tx) error {
		if _, err := tx.UpsertObject(podRef, "1", "h", []byte("{}"), true, t0); err != nil {
			return err
		}
		if _, err := tx.UpdateConditions("uid-1", []Condition{{Type: "Ready", Status: "True"}}, t0); err != nil {
			return err
		}
		if err := tx.MarkDeleted("uid-1", t0); err != nil {
			return err
		}
		n, err := tx.Prune(t0.Add(time.Hour))
		if n != 3 { // revision, history row, deleted object
			t.Errorf("pruned %d rows, want 3", n)
		}
		return err
	})
}

func TestOpenRefusesDevelopmentSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(context.Background(), "PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err := Open(context.Background(), path); err == nil || !strings.Contains(err.Error(), "development version") {
		t.Errorf("want an error for schema version 1, got %v", err)
	}
}

func TestOpenExisting(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.db")
	if _, err := OpenExisting(context.Background(), missing); err == nil {
		t.Error("want an error for a missing file")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Errorf("OpenExisting created %s", missing)
	}
	empty := filepath.Join(dir, "empty.db")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenExisting(context.Background(), empty); err == nil || !strings.Contains(err.Error(), "not a konmon database") {
		t.Errorf("want an error for an empty file, got %v", err)
	}
	if info, _ := os.Stat(empty); info.Size() != 0 {
		t.Errorf("OpenExisting changed %s", empty)
	}
	path := filepath.Join(dir, "konmon.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s, err = OpenExisting(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	// A copy in a read-only directory, with the WAL not checkpointed.
	s, err = Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ro, "konmon.db"), data, 0o400); err != nil { //nolint:gosec // test temp dir
		t.Fatal(err)
	}
	_ = s.Close()
	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
	s, err = OpenExisting(context.Background(), filepath.Join(ro, "konmon.db"))
	if err != nil {
		t.Fatalf("read-only copy: %v", err)
	}
	if _, err := s.FindingsAt(context.Background(), time.Now()); err != nil {
		t.Errorf("query read-only copy: %v", err)
	}
	_ = s.Close()
}

// A finding stored before konmon 0.1 with category hygiene is info now:
// it must not alert from the store before the next evaluation.
func TestLegacyHygieneFindingIsInfo(t *testing.T) {
	var f checks.Finding
	if err := decodeFinding(`{"check":"pod-unmanaged","category":"hygiene","severity":"warning","name":"p"}`, &f); err != nil {
		t.Fatal(err)
	}
	if f.Severity != checks.SeverityInfo || f.Check != "pod-unmanaged" {
		t.Errorf("got %+v", f)
	}
	if err := decodeFinding(`{"check":"conditions","category":"health","severity":"warning","name":"p"}`, &f); err != nil {
		t.Fatal(err)
	}
	if f.Severity != checks.SeverityWarning {
		t.Errorf("health: got %+v", f)
	}
}

func TestNodeBoots(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	update(t, s, func(tx *Tx) error {
		return tx.AddNodeBoots(t0, []NodeBoot{{NodeUID: "u1", Node: "n1", BootID: "a"}, {NodeUID: "u2", Node: "n2", BootID: "x"}})
	})
	// The same boot again keeps the first time; a new boot is added.
	update(t, s, func(tx *Tx) error {
		return tx.AddNodeBoots(t0.Add(time.Hour), []NodeBoot{{NodeUID: "u1", Node: "n1", BootID: "a"}, {NodeUID: "u1", Node: "n1", BootID: "b", Reboot: true}})
	})
	boots, err := s.NodeBoots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u1 := boots["u1"]
	if len(u1) != 2 || u1[0].BootID != "a" || !u1[0].FirstSeen.Equal(t0) || u1[0].Reboot ||
		u1[1].BootID != "b" || !u1[1].FirstSeen.Equal(t0.Add(time.Hour)) || !u1[1].Reboot {
		t.Fatalf("u1: %+v", u1)
	}
	if len(boots["u2"]) != 1 {
		t.Fatalf("u2: %+v", boots["u2"])
	}
	update(t, s, func(tx *Tx) error {
		_, err := tx.Prune(t0.Add(time.Minute))
		return err
	})
	// The reboot stays a reboot without the row before it.
	if boots, err = s.NodeBoots(ctx); err != nil || len(boots["u1"]) != 1 || !boots["u1"][0].Reboot || len(boots["u2"]) != 0 {
		t.Fatalf("after prune: %+v %v", boots, err)
	}
}

func storeRancherTokens(t *testing.T, path, value string) {
	t.Helper()
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	for i := range 5 {
		ref := ObjectRef{
			GVR:  schema.GroupVersionResource{Group: "management.cattle.io", Version: "v3", Resource: "tokens"},
			Kind: "Token", Name: fmt.Sprintf("token-%d", i), UID: fmt.Sprintf("uid-token-%d", i),
		}
		// Rancher updates lastUsedAt often: every update leaves the old
		// row in a free page.
		for j := range 20 {
			update(t, s, func(tx *Tx) error {
				_, err := tx.UpsertObject(ref, strconv.Itoa(j), "h"+strconv.Itoa(j),
					[]byte(fmt.Sprintf(`{"token":"%s","lastUsedAt":%d}`, value, j)), j == 0, t0.Add(time.Duration(j)*time.Second))
				return err
			})
		}
	}
	update(t, s, func(tx *Tx) error {
		_, err := tx.UpsertObject(podRef, "1", "h", []byte(`{"kind":"Pod"}`), true, t0)
		return err
	})
}

func fileHolds(t *testing.T, path, value string) bool {
	t.Helper()
	for _, f := range []string{path, path + "-wal"} {
		b, err := os.ReadFile(f)
		if err == nil && strings.Contains(string(b), value) {
			return true
		}
	}
	return false
}

func countRows(t *testing.T, s *Store, query string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(context.Background(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestOpenPurgesRancherTokens(t *testing.T) {
	const value = "fixture-plain-rancher-token"
	path := filepath.Join(t.TempDir(), "konmon.db")
	storeRancherTokens(t, path, value)
	if !fileHolds(t, path, value) {
		t.Fatal("test setup: the file does not hold the token")
	}

	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	objects := countRows(t, s, `SELECT count(*) FROM objects WHERE resource = 'tokens'`)
	revisions := countRows(t, s, `SELECT count(*) FROM revisions WHERE uid LIKE 'uid-token-%'`)
	pods := countRows(t, s, `SELECT count(*) FROM objects WHERE resource = 'pods'`)
	done := countRows(t, s, `SELECT count(*) FROM purges`)
	_ = s.Close()
	if objects != 0 || revisions != 0 || pods != 1 || done != 1 {
		t.Fatalf("objects %d, revisions %d, pods %d, purges %d", objects, revisions, pods, done)
	}
	if fileHolds(t, path, value) {
		t.Error("the database still holds a copy of the token")
	}
}

func TestOpenPurgeBlockedByReaderRunsAgain(t *testing.T) {
	const value = "fixture-blocked-rancher-token"
	path := filepath.Join(t.TempDir(), "konmon.db")
	storeRancherTokens(t, path, value)

	// A reader with an open snapshot, like konmon query on the running
	// database, blocks the checkpoint.
	r, err := OpenExisting(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := r.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRowContext(context.Background(), `SELECT count(*) FROM objects`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(context.Background(), path); err == nil {
		_ = s.Close()
		t.Fatal("Open succeeded while a reader blocks the purge")
	}
	_ = tx.Rollback()
	_ = r.Close()

	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if fileHolds(t, path, value) {
		t.Error("the database still holds a copy of the token")
	}
}

func TestOpenPurgeAfterInterruptedPurge(t *testing.T) {
	const value = "fixture-interrupted-rancher-token"
	path := filepath.Join(t.TempDir(), "konmon.db")
	storeRancherTokens(t, path, value)

	// A purge which deleted the rows but was killed before VACUUM: the
	// copies stay in free pages, and nothing is recorded.
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	storeRancherTokens(t, path, value)
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`DELETE FROM revisions WHERE uid LIKE 'uid-token-%'`,
		`DELETE FROM objects WHERE resource = 'tokens'`,
		`INSERT OR REPLACE INTO purges (name, done_at) VALUES ('` + purgeName + `-pending', 0)`,
	} {
		if _, err := raw.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	_ = raw.Close()
	if !fileHolds(t, path, value) {
		t.Fatal("test setup: the file does not hold the token")
	}

	s, err = Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if fileHolds(t, path, value) {
		t.Error("the database still holds a copy of the token")
	}
}

func TestOpenWithoutTokensDoesNotVacuum(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	update(t, s, func(tx *Tx) error {
		_, err := tx.UpsertObject(podRef, "1", "h", []byte(`{"kind":"Pod"}`), true, t0)
		return err
	})
	if _, err := s.db.ExecContext(context.Background(), `DELETE FROM purges`); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	// A reader blocks a checkpoint: Open must not need one.
	r, err := OpenExisting(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	tx, err := r.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var n int
	if err := tx.QueryRowContext(context.Background(), `SELECT count(*) FROM objects`).Scan(&n); err != nil {
		t.Fatal(err)
	}

	s, err = Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open of a database without tokens: %v", err)
	}
	defer func() { _ = s.Close() }()
	if done := countRows(t, s, `SELECT count(*) FROM purges WHERE name = '`+purgeName+`'`); done != 1 {
		t.Fatalf("purge not recorded: %d", done)
	}
}

// TestChangesUsesTheTimeIndex: a page after the first (with a cursor) reads
// a range of revisions_by_time; an OR in the condition made SQLite scan
// from since on (1.7 s instead of 8 ms on 200k revisions).
func TestChangesUsesTheTimeIndex(t *testing.T) {
	s := openTestStore(t)
	query, args := changesQuery(ChangeQuery{Since: t0, Before: Cursor{At: t0.Add(time.Hour), RowID: 7}, Limit: 10})
	rows, err := s.db.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(plan) == 0 || !strings.Contains(plan[0], "revisions_by_time (observed_at>? AND observed_at<?)") ||
		slices.ContainsFunc(plan, func(p string) bool { return strings.Contains(p, "TEMP B-TREE") || strings.Contains(p, "MULTI-INDEX") }) {
		t.Errorf("plan: %q", plan)
	}
}

// TestListObjectsMatch: with Sort match the name itself comes first, then
// names starting with the word, the shorter first, whatever the resource.
func TestListObjectsMatch(t *testing.T) {
	s := openTestStore(t)
	deploy := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	update(t, s, func(tx *Tx) error {
		for i, o := range []struct {
			gvr  schema.GroupVersionResource
			kind string
			name string
		}{
			{podRef.GVR, "Pod", "a-nginx"},
			{podRef.GVR, "Pod", "nginx-abc-123"},
			{podRef.GVR, "Pod", "nginx-x"},
			{deploy, "Deployment", "nginx"},
		} {
			ref := ObjectRef{GVR: o.gvr, Kind: o.kind, Namespace: "web", Name: o.name, UID: fmt.Sprint("m", i)}
			if _, err := tx.UpsertObject(ref, "1", "h", []byte(`{}`), true, t0); err != nil {
				return err
			}
		}
		return nil
	})
	rows, _, err := s.ListObjects(context.Background(), ObjectQuery{Search: "NGINX", Sort: "match", Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(rows))
	for _, r := range rows {
		names = append(names, r.Name)
	}
	if !slices.Equal(names, []string{"nginx", "nginx-x", "nginx-abc-123"}) {
		t.Errorf("got %q", names)
	}
}

func TestOpeningHours(t *testing.T) {
	s := openTestStore(t)
	f := checks.Finding{Check: "c", Severity: checks.SeverityWarning, GVR: podRef.GVR, Kind: "Pod", Namespace: "ns", Name: "p1", UID: "uid-1", Message: "m"}
	// Opened, resolved, opened again.
	for i, open := range []bool{true, false, true} {
		var fs []checks.Finding
		if open {
			fs = []checks.Finding{f}
		}
		update(t, s, func(tx *Tx) error {
			_, _, err := tx.SyncFindings(fs, nil, t0.Add(time.Duration(i)*time.Minute))
			return err
		})
	}
	counts, hours, err := s.OpeningHours(context.Background(), t0, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 1 || len(hours) != 1 {
		t.Fatalf("got %v %v", counts, hours)
	}
	for key, n := range counts {
		// Two openings in one hour: one hour.
		if n != 2 || len(hours[key]) != 1 || !hours[key][0].Equal(t0.Truncate(time.Hour)) {
			t.Errorf("%d %v", n, hours[key])
		}
	}
}
