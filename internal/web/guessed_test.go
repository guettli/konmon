package web

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
)

func TestGuessedLevel(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	err = st.Update(ctx, func(tx *store.Tx) error {
		_, _, err := tx.SyncFindings([]checks.Finding{
			{
				Check: "conditions", Severity: "info", GVR: deployGVR, Kind: "Widget", Namespace: "a", Name: "w", UID: "u1",
				Key: "Frobnicated", Condition: "Frobnicated", Message: "Condition Frobnicated=False",
				Details: map[string]string{"status": "False", "polarity": checks.PolarityGuessed},
			},
			{
				Check: "conditions", Severity: "info", GVR: deployGVR, Kind: "Widget", Namespace: "a", Name: "w", UID: "u1",
				Key: "x", Message: "info",
			},
			{
				Check: "conditions", Severity: "warning", GVR: deployGVR, Kind: "Widget", Namespace: "a", Name: "w", UID: "u1",
				Key: "Ready", Condition: "Ready", Message: "Condition Ready=False", Details: map[string]string{"status": "False"},
			},
		}, nil, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st}).Handler()
	var sum summary
	get(t, h, "/api/summary", &sum)
	if sum.Levels["GUESS"] != 1 || sum.Levels["WARN"] != 1 || sum.Levels["INFO"] != 1 {
		t.Errorf("levels: %v", sum.Levels)
	}
	var fs struct {
		Findings []Finding `json:"findings"`
	}
	get(t, h, "/api/findings", &fs)
	levels := make([]string, 0, len(fs.Findings))
	for _, f := range fs.Findings {
		levels = append(levels, f.Level)
	}
	if len(levels) != 3 || levels[0] != "WARN" || levels[1] != "GUESS" || levels[2] != "INFO" {
		t.Errorf("order: %v", levels)
	}
}
