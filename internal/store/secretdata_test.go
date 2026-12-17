package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestSecretDataPrune(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	secrets := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
	err = s.Update(ctx, func(tx *Tx) error {
		for _, uid := range []string{"live", "gone"} {
			ref := ObjectRef{GVR: secrets, Kind: "Secret", Namespace: "ns", Name: uid, UID: uid}
			if _, err := tx.UpsertObject(ref, "1", "h", []byte(`{}`), false, t0); err != nil {
				return err
			}
			for i, rv := range []string{"1", "2"} {
				if _, err := tx.AddSecretData(&SecretData{
					UID: uid, Namespace: "ns", Name: uid, ResourceVersion: rv,
					ObservedAt: t0.Add(time.Duration(i) * time.Hour), Ciphertext: []byte("x"),
				}); err != nil {
					return err
				}
			}
		}
		return tx.MarkDeleted("gone", t0.Add(2*time.Hour))
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, func(tx *Tx) error { _, err := tx.Prune(t0.Add(48 * time.Hour)); return err }); err != nil {
		t.Fatal(err)
	}
	// The newest version of a live Secret stays (the data now), older
	// ones and those of a deleted Secret go.
	live, err := s.SecretDataHistory(ctx, "live", 0, true)
	if err != nil || len(live) != 1 || live[0].ResourceVersion != "2" {
		t.Errorf("live: %+v %v", live, err)
	}
	if gone, _ := s.SecretDataHistory(ctx, "gone", 0, true); len(gone) != 0 {
		t.Errorf("gone: %+v", gone)
	}
}
