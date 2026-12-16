package web

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

func TestReferences(t *testing.T) {
	spec, err := podSpec(json.RawMessage(`{
		"imagePullSecrets": [{"name": "pull"}],
		"volumes": [
			{"name": "cfg", "configMap": {"name": "app"}},
			{"name": "tls", "secret": {"secretName": "cert"}},
			{"name": "all", "projected": {"sources": [{"configMap": {"name": "extra"}}, {"secret": {"name": "token"}}]}},
			{"name": "data", "persistentVolumeClaim": {"claimName": "data"}},
			{"name": "vault", "csi": {"driver": "secrets-store", "nodePublishSecretRef": {"name": "creds"}}}
		],
		"initContainers": [{"name": "init", "envFrom": [{"configMapRef": {"name": "app"}}]}],
		"containers": [{"name": "main", "env": [
			{"name": "PASSWORD", "valueFrom": {"secretKeyRef": {"name": "db", "key": "pw"}}},
			{"name": "MODE", "valueFrom": {"configMapKeyRef": {"name": "app", "key": "mode"}}},
			{"name": "PLAIN", "value": "app"}
		]}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		resource, name string
		want           []string
	}{
		{"configmaps", "app", []string{"volume cfg", "envFrom of container init", "env MODE of container main"}},
		{"configmaps", "extra", []string{"volume all"}},
		{"configmaps", "db", nil},
		{"secrets", "db", []string{"env PASSWORD of container main"}},
		{"secrets", "cert", []string{"volume tls"}},
		{"secrets", "token", []string{"volume all"}},
		{"secrets", "pull", []string{"imagePullSecrets"}},
		{"secrets", "creds", []string{"volume vault (csi)"}},
		{"persistentvolumeclaims", "data", []string{"volume data"}},
		{"serviceaccounts", "default", []string{"serviceAccountName"}},
		{"serviceaccounts", "app", nil},
	} {
		if got := references(spec, tc.resource, tc.name); !slices.Equal(got, tc.want) {
			t.Errorf("%s %s: got %q, want %q", tc.resource, tc.name, got, tc.want)
		}
	}
	cron, _ := cronJobSpec(json.RawMessage(`{"jobTemplate": {"spec": {"template": {"spec": {"serviceAccountName": "backup"}}}}}`))
	if got := references(cron, "serviceaccounts", "backup"); len(got) != 1 {
		t.Errorf("cronjob: %q", got)
	}
}

func TestClaimTemplates(t *testing.T) {
	spec := json.RawMessage(`{"volumeClaimTemplates": [{"metadata": {"name": "data"}}]}`)
	for claim, want := range map[string]bool{"data-web-0": true, "data-web-12": true, "data-web-": false, "data-web-x": false, "data-webby-0": false, "other-web-0": false} {
		if got := len(claimTemplates(spec, "web", claim)) == 1; got != want {
			t.Errorf("%s: got %v", claim, got)
		}
	}
}

func TestClassUsers(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	ref := func(res, kind, ns, name string) store.ObjectRef {
		return store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: res}, Kind: kind, Namespace: ns, Name: name, UID: "uid-" + name}
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for _, o := range []struct {
			ref  store.ObjectRef
			data string
		}{
			{ref("persistentvolumeclaims", "PersistentVolumeClaim", "a", "fast-1"), `{"spec":{"storageClassName":"fast"}}`},
			{ref("persistentvolumeclaims", "PersistentVolumeClaim", "b", "slow-1"), `{"spec":{"storageClassName":"slow"}}`},
			{ref("persistentvolumeclaims", "PersistentVolumeClaim", "b", "faster"), `{"spec":{"storageClassName":"faster"}}`},
			{ref("persistentvolumes", "PersistentVolume", "", "pv-fast"), `{"spec":{"storageClassName":"fast"}}`},
		} {
			if _, err := tx.UpsertObject(o.ref, "1", "h", []byte(o.data), false, t0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	users, more, err := (&Server{Store: st}).classUsers(ctx, "fast")
	names := make([]string, 0, len(users))
	for _, u := range users {
		names = append(names, u.Name)
	}
	if err != nil || more || !slices.Equal(names, []string{"fast-1", "pv-fast"}) {
		t.Errorf("got %v %v %v", names, more, err)
	}
}
