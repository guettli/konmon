package web

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

func searchServer(t *testing.T) http.Handler {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cm := schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	pods := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	objects := []struct {
		ref  store.ObjectRef
		json string
	}{
		{
			store.ObjectRef{GVR: cm, Kind: "ConfigMap", Namespace: "shop", Name: "settings", UID: "u-cm"},
			`{"kind":"ConfigMap","metadata":{"name":"settings","namespace":"shop"},"data":{"app.conf":"listen 8080\nupstream <backend> \"quoted\"\nserver_name grüße.example"}}`,
		},
		// The term only in the last-applied copy: no match.
		{
			store.ObjectRef{GVR: cm, Kind: "ConfigMap", Namespace: "shop", Name: "applied", UID: "u-applied"},
			`{"kind":"ConfigMap","metadata":{"name":"applied","namespace":"shop","annotations":{"kubectl.kubernetes.io/last-applied-configuration":"{\"data\":{\"x\":\"needle-in-copy\"}}"}},"data":{"x":"y"}}`,
		},
		{
			store.ObjectRef{GVR: pods, Kind: "Pod", Namespace: "db", Name: "pg-0", UID: "u-pod"},
			`{"kind":"Pod","metadata":{"name":"pg-0","namespace":"db"},"spec":{"containers":[{"name":"pg","image":"ghcr.io/cloudnative-pg/postgresql:17"}]}}`,
		},
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for _, o := range objects {
			if _, err := tx.UpsertObject(o.ref, "1", o.ref.UID, []byte(o.json), false, t0); err != nil {
				return err
			}
		}
		if err := tx.MarkDeleted("u-pod", t0); err != nil {
			return err
		}
		_, err := tx.UpdateConditions("u-pod", []store.Condition{{Type: "Ready", Status: "False", Reason: "ContainersNotReady", Message: "containers with unready status: [pg]"}}, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return (&Server{Store: st, Now: func() time.Time { return t0 }, MaxConcurrent: 2}).Handler()
}

func search(t *testing.T, h http.Handler, query string) SearchResult {
	t.Helper()
	var r SearchResult
	get(t, h, "/api/search?"+query, &r)
	return r
}

func names(r SearchResult) string {
	n := make([]string, 0, len(r.Objects))
	for _, o := range r.Objects {
		n = append(n, o.Name)
	}
	return strings.Join(n, " ")
}

func TestSearch(t *testing.T) {
	h := searchServer(t)
	// Content, case-insensitive, with the path and the match as it is.
	r := search(t, h, "q=LISTEN+8080")
	if names(r) != "settings" || r.Objects[0].Snippet.Path != "data.app.conf" ||
		r.Objects[0].Snippet.Match != "listen" || !strings.Contains(r.Objects[0].Snippet.Post, "8080 ⏎ upstream") {
		t.Fatalf("listen: %+v", r.Objects)
	}
	// Escaped characters in JSON, non-ASCII, a phrase.
	for _, q := range []string{"q=%3Cbackend%3E", "q=%22quoted%22+upstream", "q=gr%C3%BC%C3%9Fe", `q="upstream+<backend>"`} {
		if r := search(t, h, q); names(r) != "settings" {
			t.Errorf("%s: %q", q, names(r))
		}
	}
	// Every word, in different fields; not if one is missing.
	if r := search(t, h, "q=settings+8080"); names(r) != "settings" {
		t.Errorf("and: %q", names(r))
	}
	if r := search(t, h, "q=settings+9090"); names(r) != "" {
		t.Errorf("and, missing: %q", names(r))
	}
	// Not in the copy of last-applied.
	if r := search(t, h, "q=needle-in-copy"); names(r) != "" {
		t.Errorf("last-applied: %q", names(r))
	}
	// A deleted object, marked; the namespace and kind filters.
	r = search(t, h, "q=cloudnative")
	if names(r) != "pg-0" || r.Objects[0].DeletedAt.IsZero() || r.Objects[0].Snippet.Path != "spec.containers[0].image" {
		t.Errorf("deleted: %+v", r.Objects)
	}
	if r := search(t, h, "q=cloudnative&namespace=shop"); names(r) != "" {
		t.Errorf("namespace: %q", names(r))
	}
	if r := search(t, h, "q=cloudnative&kind=ConfigMap"); names(r) != "" {
		t.Errorf("kind: %q", names(r))
	}
	// Condition changes.
	r = search(t, h, "q=unready+status")
	if len(r.Conditions) != 1 || r.Conditions[0].Name != "pg-0" || r.Conditions[0].Type != "Ready" {
		t.Errorf("conditions: %+v", r.Conditions)
	}
	// By the object's name or namespace (not in the condition's text).
	for _, q := range []string{"q=pg-0", "q=ready+pg-0", "q=unready&namespace=db"} {
		if r := search(t, h, q); len(r.Conditions) != 1 {
			t.Errorf("conditions %s: %+v", q, r.Conditions)
		}
	}
	// The kind, case-insensitive.
	if r := search(t, h, "q=cloudnative&kind=pod"); names(r) != "pg-0" {
		t.Errorf("kind pod: %q", names(r))
	}
	// limit: the rest is truncated.
	r = search(t, h, "q=kind&limit=1")
	if len(r.Objects) != 1 || len(r.Truncated) == 0 || r.Truncated[0] != "objects" {
		t.Errorf("limit: %+v %v", r.Objects, r.Truncated)
	}
	for _, q := range []string{"q=ab", "q=", "q=a+b+c+d", `q=""""`, "q=abc&limit=0"} {
		if rec := get(t, h, "/api/search?"+q, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, rec.Code)
		}
	}
}

func TestSearchFindings(t *testing.T) {
	h := testServer(t).Handler()
	var r SearchResult
	get(t, h, "/api/search?q=available%3Dfalse", &r)
	if len(r.Findings) != 1 || r.Findings[0].Check != "conditions" || r.Findings[0].Snippet.Match != "Available=False" {
		t.Errorf("open: %+v", r.Findings)
	}
	// A resolved one too.
	get(t, h, "/api/search?q=gone", &r)
	if len(r.Findings) != 1 || r.Findings[0].Resolved.IsZero() {
		t.Errorf("resolved: %+v", r.Findings)
	}
}

func TestSnippet(t *testing.T) {
	long := strings.Repeat("ä", 100) + "Needle" + strings.Repeat("ö", 100)
	s, ok := snippet(long, "needle")
	if !ok || s.Match != "Needle" || !strings.HasPrefix(s.Pre, "…") || len([]rune(s.Pre)) != snippetContext+1 ||
		len([]rune(s.Post)) != snippetContext+1 {
		t.Errorf("%+v", s)
	}
	if got := searchWords(`a "B  c" D`); strings.Join(got, "|") != "a|b c|d" {
		t.Errorf("words: %q", got)
	}
	if got := prefilter([]string{"<backend>", "grüße", "listen"}); got != "listen" {
		t.Errorf("prefilter: %q", got)
	}
}

func TestSearchOneAtATime(t *testing.T) {
	old := searchSlotWait
	searchSlotWait = 10 * time.Millisecond
	t.Cleanup(func() { searchSlotWait = old })
	s := &Server{Store: testServer(t).Store}
	h := s.Handler()
	s.searchSlot <- struct{}{}
	if rec := get(t, h, "/api/search?q=web", nil); rec.Code != http.StatusTooManyRequests {
		t.Errorf("busy: %d", rec.Code)
	}
	<-s.searchSlot
	if rec := get(t, h, "/api/search?q=web", nil); rec.Code != http.StatusOK {
		t.Errorf("free: %d", rec.Code)
	}
}
