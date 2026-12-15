package web

import (
	"path/filepath"
	"slices"
	"testing"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

func TestParseImage(t *testing.T) {
	for _, tc := range []struct {
		image, repo, tag, digest string
		floating                 bool
	}{
		{"nginx", "nginx", "", "", true},
		{"nginx:latest", "nginx", "latest", "", true},
		{"nginx:1.27", "nginx", "1.27", "", false},
		{"registry:5000/team/app:v2", "registry:5000/team/app", "v2", "", false},
		{"registry:5000/team/app", "registry:5000/team/app", "", "", true},
		{"app@sha256:abc", "app", "", "sha256:abc", false},
		{"app:v1@sha256:abc", "app", "v1", "sha256:abc", false},
	} {
		got := parseImage(tc.image)
		if got.Repository != tc.repo || got.Tag != tc.tag || got.Digest != tc.digest || got.Floating != tc.floating {
			t.Errorf("%s: got %+v", tc.image, got)
		}
	}
	for in, want := range map[string]string{
		"docker-pullable://nginx@sha256:abc": "sha256:abc",
		"docker.io/library/nginx@sha256:def": "sha256:def",
		"sha256:123":                         "sha256:123",
	} {
		if got := digestOf(in); got != want {
			t.Errorf("%s: got %s", in, got)
		}
	}
}

func TestImagesAPI(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	pods := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	pod := func(name, phase, id string) string {
		return `{"metadata":{"name":"` + name + `","labels":{"pod-template-hash":"h"},"ownerReferences":[{"kind":"ReplicaSet","name":"web-h","controller":true}]},
			"spec":{"initContainers":[{"name":"init","image":"busybox"}],"containers":[{"name":"app","image":"app:v1"},{"name":"side","image":"app:v1"}]},
			"status":{"phase":"` + phase + `","containerStatuses":[{"name":"app","imageID":"docker-pullable://app@` + id + `"}]}}`
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for i, p := range []string{pod("web-h-1", "Running", "sha256:a"), pod("web-h-2", "Running", "sha256:b"), pod("web-h-3", "Succeeded", "sha256:c")} {
			ref := store.ObjectRef{GVR: pods, Kind: "Pod", Namespace: "shop", Name: "p" + string(rune('0'+i)), UID: "uid" + string(rune('0'+i))}
			if _, err := tx.UpsertObject(ref, "1", "h", []byte(p), false, t0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []Image
	get(t, (&Server{Store: st}).Handler(), "/api/images", &got)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	app, bb := got[0], got[1]
	if app.Image != "app:v1" || app.Pods != 2 || app.Containers != 4 || !slices.Equal(app.ImageIDs, []string{"sha256:a", "sha256:b"}) ||
		!slices.Equal(app.Workloads, []string{"shop Deployment/web"}) || app.Floating {
		t.Errorf("app: %+v", app)
	}
	if bb.Image != "busybox" || !bb.Floating || bb.Pods != 2 || len(bb.ImageIDs) != 0 {
		t.Errorf("busybox: %+v", bb)
	}
}
