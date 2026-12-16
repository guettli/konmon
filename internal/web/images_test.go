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
		image, normal, tag, digest string
		floating                   bool
	}{
		{"nginx", "docker.io/library/nginx:latest", "latest", "", true},
		{"nginx:latest", "docker.io/library/nginx:latest", "latest", "", true},
		{"docker.io/library/nginx:1.27", "docker.io/library/nginx:1.27", "1.27", "", false},
		{"grafana/loki:3", "docker.io/grafana/loki:3", "3", "", false},
		{"registry:5000/team/app:v2", "registry:5000/team/app:v2", "v2", "", false},
		{"localhost/app", "localhost/app:latest", "latest", "", true},
		{"ghcr.io/x/app@sha256:abc", "ghcr.io/x/app@sha256:abc", "", "sha256:abc", false},
		{"ghcr.io/x/app:v1@sha256:abc", "ghcr.io/x/app:v1@sha256:abc", "v1", "sha256:abc", false},
	} {
		got := parseImage(tc.image)
		if got.Image != tc.normal || got.Tag != tc.tag || got.Digest != tc.digest || got.Floating != tc.floating {
			t.Errorf("%s: got %+v", tc.image, got)
		}
	}
	for _, tc := range []struct {
		id, digest string
		registry   bool
	}{
		{"docker-pullable://nginx@sha256:abc", "sha256:abc", true},
		{"docker.io/library/nginx@sha256:def", "sha256:def", true},
		{"sha256:123", "sha256:123", false},
		{"docker://sha256:456", "sha256:456", false},
	} {
		if d, reg := digestOf(tc.id); d != tc.digest || reg != tc.registry {
			t.Errorf("%s: got %s %v", tc.id, d, reg)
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
	if app.Image != "docker.io/library/app:v1" || app.Pods != 2 || app.Containers != 4 || !slices.Equal(app.ImageIDs, []string{"sha256:a", "sha256:b"}) ||
		!slices.Equal(app.Workloads, []string{"shop Deployment/web"}) || app.Floating {
		t.Errorf("app: %+v", app)
	}
	if bb.Image != "docker.io/library/busybox:latest" || !bb.Floating || bb.Pods != 2 || len(bb.ImageIDs) != 0 {
		t.Errorf("busybox: %+v", bb)
	}
}
