package web

import (
	"path/filepath"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/triage"
)

func TestEvidence(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := t0.Add(72 * time.Hour)
	widgets := schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"}
	since := t0.Format(time.RFC3339)
	var findings []checks.Finding
	err = st.Update(ctx, func(tx *store.Tx) error {
		for _, name := range []string{"w1", "w2"} {
			obj := `{"status":{"conditions":[{"type":"Stalled","status":"True","lastTransitionTime":"` + since + `"},{"type":"Ready","status":"True"}]}}`
			ref := store.ObjectRef{GVR: widgets, Kind: "Widget", Namespace: "ns", Name: name, UID: "uid-" + name}
			if _, err := tx.UpsertObject(ref, "1", "h", []byte(obj), false, t0); err != nil {
				return err
			}
			findings = append(findings, checks.Finding{
				Check: "conditions", Severity: "warning", GVR: widgets, Kind: "Widget", Namespace: "ns", Name: name, UID: "uid-" + name,
				Key: "Stalled", Condition: "Stalled", Message: `Condition Stalled=True Waiting "x"`,
				Details: map[string]string{"status": "True", "reason": "Waiting"},
			})
		}
		_, _, err := tx.SyncFindings(findings, nil, now.Add(-time.Hour))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st, Now: func() time.Time { return now }}).Handler()
	var got map[string]triage.Evidence
	get(t, h, "/api/evidence", &got)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	for id, ev := range got {
		if ev.Verdict != triage.VerdictFalsePositive || ev.Reason == "" {
			t.Errorf("%s: %+v", id, ev)
		}
	}
}
