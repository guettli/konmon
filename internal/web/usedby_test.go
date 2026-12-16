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

func TestPriorityUsers(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	deploy := func(name, class string) (store.ObjectRef, string) {
		return store.ObjectRef{GVR: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, Kind: "Deployment", Namespace: "ns", Name: name, UID: "uid-" + name},
			`{"spec":{"template":{"spec":{"priorityClassName":"` + class + `"}}}}`
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for _, d := range [][2]string{{"a", "high"}, {"b", "low"}, {"c", "higher"}} {
			ref, data := deploy(d[0], d[1])
			if _, err := tx.UpsertObject(ref, "1", "h", []byte(data), false, t0); err != nil {
				return err
			}
		}
		// A Pod of a ReplicaSet: listed through its workload, not itself.
		pod := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "pods"}, Kind: "Pod", Namespace: "ns", Name: "a-1", UID: "uid-a-1"}
		_, err := tx.UpsertObject(pod, "1", "h", []byte(`{"metadata":{"ownerReferences":[{"kind":"ReplicaSet","controller":true}]},"spec":{"priorityClassName":"high"}}`), false, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	users, _, err := (&Server{Store: st}).priorityUsers(ctx, "high")
	if err != nil || len(users) != 1 || users[0].Name != "a" {
		t.Errorf("got %+v %v", users, err)
	}
}

func TestMissingKeys(t *testing.T) {
	spec, err := podSpec(json.RawMessage(`{
		"volumes": [
			{"name": "cfg", "configMap": {"name": "app", "items": [{"key": "a.conf", "path": "a"}, {"key": "gone.conf", "path": "g"}]}},
			{"name": "opt", "configMap": {"name": "app", "optional": true, "items": [{"key": "maybe", "path": "m"}]}},
			{"name": "all", "projected": {"sources": [{"configMap": {"name": "app", "items": [{"key": "proj", "path": "p"}]}}]}},
			{"name": "other", "configMap": {"name": "other", "items": [{"key": "x", "path": "x"}]}}
		],
		"containers": [{"name": "main", "env": [
			{"name": "MODE", "valueFrom": {"configMapKeyRef": {"name": "app", "key": "mode"}}},
			{"name": "LEVEL", "valueFrom": {"configMapKeyRef": {"name": "app", "key": "level"}}},
			{"name": "OPT", "valueFrom": {"configMapKeyRef": {"name": "app", "key": "opt", "optional": true}}}
		]}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	// level is in binaryData: a volume item could take it, an env var not.
	got := missingKeys(spec, "app", map[string]bool{"a.conf": true, "mode": true, "level": true}, map[string]bool{"a.conf": true, "mode": true})
	want := []string{"key gone.conf (volume cfg)", "key proj (volume all)", "key level (env LEVEL of container main)"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestUsersOfMissingKeys(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	pod := `{"spec":{"containers":[{"name":"main","env":[{"name":"MODE","valueFrom":{"configMapKeyRef":{"name":"app","key":"mode"}}},
		{"name":"GONE","valueFrom":{"configMapKeyRef":{"name":"gone","key":"x"}}}]}]}}`
	done := `{"status":{"phase":"Succeeded"},"spec":{"containers":[{"name":"main","env":[{"name":"MODE","valueFrom":{"configMapKeyRef":{"name":"app","key":"mode"}}}]}]}}`
	err = st.Update(ctx, func(tx *store.Tx) error {
		cm := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}, Kind: "ConfigMap", Namespace: "shop", Name: "app", UID: "uid-cm"}
		if _, err := tx.UpsertObject(cm, "1", "h", []byte(`{"data":{"other":"x"},"binaryData":{"logo":"AA=="}}`), false, t0); err != nil {
			return err
		}
		p := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "pods"}, Kind: "Pod", Namespace: "shop", Name: "web", UID: "uid-pod"}
		if _, err := tx.UpsertObject(p, "1", "h", []byte(pod), false, t0); err != nil {
			return err
		}
		p.Name, p.UID = "job", "uid-done"
		_, err := tx.UpsertObject(p, "1", "h", []byte(done), false, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	users, _, err := (&Server{Store: st}).usersOf(ctx, "configmaps", "shop", "app")
	// The finished Pod is listed, not marked: it does not start again.
	if err != nil || len(users) != 2 || users[0].Name != "job" || users[0].Missing != nil ||
		!slices.Equal(users[1].Missing, []string{"key mode (env MODE of container main)"}) {
		t.Errorf("users: %+v %v", users, err)
	}
	// The ConfigMap is not stored: listed, nothing is marked.
	users, _, err = (&Server{Store: st}).usersOf(ctx, "configmaps", "shop", "gone")
	if err != nil || len(users) != 1 || users[0].Missing != nil {
		t.Errorf("gone: %+v %v", users, err)
	}
}
