package cmd

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/watch"
)

type fakeEvaluations struct {
	last time.Time
	n    uint64
}

func (f fakeEvaluations) LastEvaluation() time.Time { return f.last }
func (f fakeEvaluations) Evaluations() uint64       { return f.n }

func TestHealthServer(t *testing.T) {
	now := time.Now()
	interval := 30 * time.Second
	tests := []struct {
		name            string
		started, last   time.Time
		healthz, readyz int
	}{
		{"just started, no evaluation", now, time.Time{}, http.StatusOK, http.StatusServiceUnavailable},
		{"no evaluation after the grace", now.Add(-startupGrace - time.Second), time.Time{}, http.StatusServiceUnavailable, http.StatusServiceUnavailable},
		{"recent evaluation", now.Add(-time.Hour), now.Add(-interval), http.StatusOK, http.StatusOK},
		{"evaluations stopped", now.Add(-time.Hour), now.Add(-3*interval - 2*time.Minute), http.StatusServiceUnavailable, http.StatusServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := healthServer("", fakeEvaluations{last: tt.last}, nil, nil, nil, nil, nil, tt.started, interval)
			for path, want := range map[string]int{"/healthz": tt.healthz, "/readyz": tt.readyz} {
				rec := httptest.NewRecorder()
				srv.Handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
				if rec.Code != want {
					t.Errorf("%s: got %d, want %d (%s)", path, rec.Code, want, rec.Body)
				}
			}
		})
	}
}

func TestMetrics(t *testing.T) {
	last := time.UnixMilli(1_800_000_000_500)
	types := fakeTypes{
		stale:   []watch.StaleType{{GroupResource: schema.GroupResource{Group: "example.com", Resource: "widgets"}, Since: time.Unix(1_799_999_500, 0)}},
		skipped: []watch.SkippedType{{GroupResource: schema.GroupResource{Resource: "secrets"}, Reason: "Forbidden"}},
	}
	volumes := fakeVolumes{"n2": errors.New("x"), "n1": errors.New("y")}
	srv := healthServer("", fakeEvaluations{last: last, n: 42}, types, volumes, fakeContainers{errors.New("down")}, fakeContainers{errors.New("forbidden")}, fakeContainers{errors.New("status 404")}, time.Unix(1_799_999_000, 0), 30*time.Second)
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d", rec.Code)
	}
	for _, want := range []string{
		"# TYPE konmon_evaluations_total counter\nkonmon_evaluations_total 42\n",
		"\nkonmon_last_evaluation_timestamp_seconds 1800000000.5\n",
		"\nkonmon_evaluation_interval_seconds 30\n",
		"\nkonmon_start_time_seconds 1799999000\n",
		"\nkonmon_build_info{version=\"dev\"} 1\n",
		"# TYPE konmon_stale_resource_type_since_timestamp_seconds gauge\nkonmon_stale_resource_type_since_timestamp_seconds{resource=\"widgets.example.com\"} 1799999500\n",
		"# TYPE konmon_skipped_resource_type gauge\nkonmon_skipped_resource_type{resource=\"secrets\",reason=\"Forbidden\"} 1\n",
		"# TYPE konmon_volume_stats_failed_node gauge\nkonmon_volume_stats_failed_node{node=\"n1\"} 1\nkonmon_volume_stats_failed_node{node=\"n2\"} 1\n",
		"# TYPE konmon_container_usage_failed gauge\nkonmon_container_usage_failed 1\n",
		"# TYPE konmon_credentials_failed gauge\nkonmon_credentials_failed 1\n",
		"# TYPE konmon_apiserver_readyz_failed gauge\nkonmon_apiserver_readyz_failed 1\n",
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("missing %q in\n%s", want, rec.Body)
		}
	}

	rec = httptest.NewRecorder()
	srv = healthServer("", fakeEvaluations{}, fakeTypes{}, nil, nil, nil, nil, time.Now(), 30*time.Second)
	srv.Handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if strings.Contains(rec.Body.String(), "konmon_volume_stats_failed_node") || strings.Contains(rec.Body.String(), "konmon_container_usage_failed") {
		t.Errorf("volume stats and container usage are not collected, no metric expected:\n%s", rec.Body)
	}

	if !strings.Contains(rec.Body.String(), "\nkonmon_last_evaluation_timestamp_seconds 0\n") {
		t.Errorf("before the first evaluation the timestamp should be 0:\n%s", rec.Body)
	}
	if strings.Contains(rec.Body.String(), "konmon_stale_resource_type_since_timestamp_seconds{") ||
		!strings.HasSuffix(rec.Body.String(), "# TYPE konmon_skipped_resource_type gauge\n") {
		t.Errorf("no stale or skipped types: want no series of them:\n%s", rec.Body)
	}

	rec = httptest.NewRecorder()
	srv = healthServer("", fakeEvaluations{}, fakeTypes{}, nil, fakeContainers{}, nil, nil, time.Now(), 30*time.Second)
	srv.Handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "\nkonmon_container_usage_failed 0\n") {
		t.Errorf("container usage works: want 0:\n%s", rec.Body)
	}
}

type fakeTypes struct {
	stale   []watch.StaleType
	skipped []watch.SkippedType
}

func (f fakeTypes) Stale() []watch.StaleType     { return f.stale }
func (f fakeTypes) Skipped() []watch.SkippedType { return f.skipped }

func TestLabelValue(t *testing.T) {
	if got, want := labelValue("a\\b\"c\nd"), `a\\b\"c\nd`; got != want {
		t.Errorf("labelValue = %s, want %s", got, want)
	}
}

func TestGlobMatcherIgnoresCase(t *testing.T) {
	match, err := globMatcher([]string{"Leases.*"})
	if err != nil {
		t.Fatal(err)
	}
	if !match(schema.GroupResource{Group: "coordination.k8s.io", Resource: "leases"}) {
		t.Error("Leases.* must match leases.coordination.k8s.io")
	}
}

func TestRunNamespaceExcluded(t *testing.T) {
	runOpts.namespaces = []string{"app-*"}
	runOpts.checks.excludeNamespaces = []string{"app-test"}
	t.Cleanup(func() { runOpts.namespaces, runOpts.checks.excludeNamespaces = nil, nil })
	for _, tc := range []struct {
		namespace string
		want      bool
	}{
		{"app-a", false},
		{"app-test", true}, // --exclude-namespace wins
		{"kube-system", true},
	} {
		if got := runNamespaceExcluded(tc.namespace); got != tc.want {
			t.Errorf("runNamespaceExcluded(%q) = %v, want %v", tc.namespace, got, tc.want)
		}
	}
	runOpts.namespaces = nil
	if runNamespaceExcluded("kube-system") {
		t.Error("without --namespace every namespace is looked into")
	}
}

func TestSplitResourceNameIgnoresCase(t *testing.T) {
	resource, group, name, err := splitResourceName("Deployments.Apps/My-App")
	if err != nil || resource != "deployments" || group != "apps" || name != "My-App" {
		t.Errorf("got %q %q %q %v", resource, group, name, err)
	}
}

type fakeContainers struct{ err error }

func (f fakeContainers) Err() error { return f.err }

type fakeVolumes map[string]error

func (f fakeVolumes) Failed() map[string]error { return f }

func TestListenWebLoopbackOnly(t *testing.T) {
	old := dbPath
	t.Cleanup(func() { dbPath = old })
	dbPath = filepath.Join(t.TempDir(), "konmon.db")
	st, err := store.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if _, _, err := listenWeb(t.Context(), "0.0.0.0:0"); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Errorf("0.0.0.0: %v", err)
	}
	ln, web, err := listenWeb(t.Context(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	_ = web.Close()
}

func TestSecretsRecipients(t *testing.T) {
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	pub := id.Recipient().String()
	if r, err := secretsRecipients(nil, ""); err != nil || r != nil {
		t.Errorf("none: %v %v", r, err)
	}
	if r, err := secretsRecipients([]string{pub}, ""); err != nil || len(r) != 1 {
		t.Errorf("one: %v %v", r, err)
	}
	file := filepath.Join(t.TempDir(), "recipients.txt")
	if err := os.WriteFile(file, []byte("# team\n"+pub+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := secretsRecipients([]string{pub}, file); err != nil || len(r) != 2 {
		t.Errorf("flag and file: %v %v", r, err)
	}
	// A private key given by mistake: refused, without echoing it.
	classic, err := age.GenerateX25519Identity() //nolint:staticcheck // a classic key, refused
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{id.String(), "age1pq1nonsense", classic.Recipient().String()} {
		_, err := secretsRecipients([]string{bad}, "")
		if err == nil || strings.Contains(err.Error(), id.String()) {
			t.Errorf("%.12s...: %v", bad, err)
		}
	}
	if err := os.WriteFile(file, []byte(id.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := secretsRecipients(nil, file); err == nil || strings.Contains(err.Error(), id.String()) {
		t.Errorf("identity in the file: %v", err)
	}
}

func TestSecretsKeygen(t *testing.T) {
	file := filepath.Join(t.TempDir(), "secrets.key")
	secretsKeygenOut = file
	t.Cleanup(func() { secretsKeygenOut = "" })
	var out strings.Builder
	secretsKeygenCmd.SetOut(&out)
	if err := secretsKeygenCmd.RunE(secretsKeygenCmd, nil); err != nil {
		t.Fatal(err)
	}
	pub := strings.TrimSpace(out.String())
	if _, err := secretsRecipients([]string{pub}, ""); err != nil {
		t.Errorf("public key %q: %v", pub, err)
	}
	if strings.Contains(out.String(), "AGE-SECRET-KEY") {
		t.Error("private key printed")
	}
	st, err := os.Stat(file)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", st, err)
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	ids, err := age.ParseIdentities(f)
	if err != nil || len(ids) != 1 {
		t.Errorf("identities: %v %v", ids, err)
	}
	// Not overwritten.
	if err := secretsKeygenCmd.RunE(secretsKeygenCmd, nil); err == nil {
		t.Error("overwrote the key")
	}
}
