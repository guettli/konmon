package secretdata

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filippo.io/age"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/guettli/konmon/internal/store"
)

func identity(t *testing.T) *age.HybridIdentity {
	t.Helper()
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSealOpen(t *testing.T) {
	id, other := identity(t), identity(t)
	p := &Plain{UID: "u1", ResourceVersion: "7", Type: "Opaque", Data: map[string][]byte{"password": []byte("hunter2")}}
	sealed, err := Seal(p, []age.Recipient{id.Recipient()})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("hunter2")) || bytes.Contains(sealed, []byte("password")) {
		t.Fatal("plaintext in the ciphertext")
	}
	got, err := Open(sealed, "u1", "7", []age.Identity{other, id})
	if err != nil || string(got.Data["password"]) != "hunter2" || got.Type != "Opaque" {
		t.Fatalf("open: %+v %v", got, err)
	}
	if _, err := Open(sealed, "u1", "7", []age.Identity{other}); err == nil {
		t.Error("opened with another identity")
	}
	// A row copied to another Secret or version.
	if _, err := Open(sealed, "u2", "7", []age.Identity{id}); err == nil {
		t.Error("opened as another Secret")
	}
	if _, err := Open(sealed, "u1", "8", []age.Identity{id}); err == nil {
		t.Error("opened as another version")
	}
	// Padded: a short and a longer value give the same size.
	long, err := Seal(&Plain{
		UID: "u1", ResourceVersion: "7", Type: "Opaque",
		Data: map[string][]byte{"password": bytes.Repeat([]byte("x"), 300)},
	}, []age.Recipient{id.Recipient()})
	if err != nil {
		t.Fatal(err)
	}
	if len(long) != len(sealed) {
		t.Errorf("sizes %d and %d: not padded", len(sealed), len(long))
	}
	if _, err := Seal(p, nil); err == nil {
		t.Error("sealed without recipients")
	}
}

func TestTracker(t *testing.T) {
	var tr Tracker
	data := map[string][]byte{"a": []byte("1"), "b": []byte("2")}
	if !tr.Changed("u", "Opaque", data) || tr.Changed("u", "Opaque", map[string][]byte{"b": []byte("2"), "a": []byte("1")}) {
		t.Error("first or same")
	}
	// Ambiguous concatenations differ.
	if !tr.Changed("u", "Opaque", map[string][]byte{"a": []byte("12")}) {
		t.Error("changed data")
	}
	if !tr.Changed("u", "kubernetes.io/tls", map[string][]byte{"a": []byte("12")}) {
		t.Error("changed type")
	}
	// A new process (restart): changed once.
	var restarted Tracker
	if !restarted.Changed("u", "kubernetes.io/tls", map[string][]byte{"a": []byte("12")}) {
		t.Error("restart")
	}
}

const sentinel = "SENTINEL-7d1f0c-do-not-store"

func secret(name string, typ corev1.SecretType, data map[string][]byte, annotations map[string]string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name, UID: types.UID("uid-" + name), ResourceVersion: "1", Annotations: annotations},
		Type:       typ, Data: data,
	}
}

// meta is what the metadata-only watch reports.
func meta(s *corev1.Secret) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetNamespace(s.Namespace)
	u.SetName(s.Name)
	u.SetUID(s.UID)
	u.SetResourceVersion(s.ResourceVersion)
	u.SetAnnotations(s.Annotations)
	return u
}

func waitRows(t *testing.T, st *store.Store, uid string, n int) []store.SecretData {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rows, err := st.SecretDataHistory(context.Background(), uid)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) >= n || time.Now().After(deadline) {
			return rows
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCollector(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	id := identity(t)
	db := secret("db", corev1.SecretTypeOpaque, map[string][]byte{"password": []byte(sentinel)}, nil)
	helm := secret("sh.helm.release.v1.web.v1", "helm.sh/release.v1", map[string][]byte{"release": []byte(sentinel)}, nil)
	token := secret("sa-token", corev1.SecretTypeServiceAccountToken, map[string][]byte{"token": []byte(sentinel)},
		map[string]string{corev1.ServiceAccountNameKey: "default"})
	client := fake.NewClientset(db, helm, token)
	var gets atomic.Int32
	client.PrependReactor("get", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		gets.Add(1)
		return false, nil, nil
	})
	c := &Collector{Client: client.CoreV1(), Store: st, Recipients: []age.Recipient{id.Recipient()}, Rate: 1000}
	done := make(chan error)
	go func() { done <- c.Run(ctx) }()
	for _, s := range []*corev1.Secret{db, helm, token} {
		c.Observe(meta(s))
	}
	rows := waitRows(t, st, "uid-db", 1)
	if len(rows) != 1 || rows[0].Name != "db" || rows[0].ResourceVersion != "1" {
		t.Fatalf("rows: %+v", rows)
	}
	p, err := Open(rows[0].Ciphertext, "uid-db", "1", []age.Identity{id})
	if err != nil || string(p.Data["password"]) != sentinel {
		t.Fatalf("open: %+v %v", p, err)
	}
	// Helm releases and service account tokens: not even read.
	if n := gets.Load(); n != 1 {
		t.Errorf("%d reads, want 1", n)
	}
	// The same version again: not read. Only the metadata changed: read,
	// not stored. The data changed: stored. (Versions 2 and 3 may be read
	// as one: the newest event replaces a waiting one.)
	c.Observe(meta(db))
	db.ResourceVersion, db.Labels = "2", map[string]string{"a": "b"}
	if _, err := client.CoreV1().Secrets("shop").Update(ctx, db, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	c.Observe(meta(db))
	db.ResourceVersion, db.Data = "3", map[string][]byte{"password": []byte("rotated")}
	if _, err := client.CoreV1().Secrets("shop").Update(ctx, db, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	c.Observe(meta(db))
	rows = waitRows(t, st, "uid-db", 2)
	if len(rows) != 2 || rows[0].ResourceVersion != "3" || gets.Load() < 2 {
		t.Errorf("after changes: %d rows, newest %s, %d reads", len(rows), rows[0].ResourceVersion, gets.Load())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var metrics strings.Builder
	c.WriteMetrics(&metrics)
	if !strings.Contains(metrics.String(), "konmon_secret_versions_stored_total 2\n") ||
		!strings.Contains(metrics.String(), "konmon_secret_data_forbidden 0\n") {
		t.Errorf("metrics:\n%s", metrics.String())
	}
	_ = st.Close()
	// The value is nowhere in the database files (WAL included).
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte(sentinel)) || bytes.Contains(b, []byte("rotated")) {
			t.Errorf("%s holds a secret value", f)
		}
	}
}

func TestCollectorForbidden(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	client := fake.NewClientset()
	client.PrependReactor("get", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "db", nil)
	})
	c := &Collector{Client: client.CoreV1(), Store: st, Recipients: []age.Recipient{identity(t).Recipient()}, Rate: 1000}
	c.Observe(meta(secret("db", corev1.SecretTypeOpaque, nil, nil)))
	done := make(chan error)
	go func() { done <- c.Run(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
	var metrics strings.Builder
	c.WriteMetrics(&metrics)
	if !strings.Contains(metrics.String(), "konmon_secret_data_forbidden 1\n") {
		t.Errorf("metrics:\n%s", metrics.String())
	}
	// Later Secrets are not noted any more.
	c.Observe(meta(secret("other", corev1.SecretTypeOpaque, nil, nil)))
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pending) != 0 {
		t.Errorf("pending: %v", c.pending)
	}
}
