package cmd

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/config"
)

func TestRuleProblems(t *testing.T) {
	cfg, err := config.Parse([]byte(`
ignore:
  - check: pod-container-waiting
    namespace: dev
    comment: used
  - namespace: gone
    comment: |
      the namespace
      was deleted
  - check: pod-container-waiting
    until: "2026-11-30"
    comment: expired
  - check: pod-container-waiting
    until: "2027-01-10"
    comment: expires soon
  - check: pod-container-waiting
    until: "2027-03-01"
    comment: expires later
  - check: check-error
    key: broken-check
    comment: a failing check counts
  - check: pvc-*
    comment: only for checks without data
  - check: "*-expires-soon"
    comment: one of its checks got data
  - check: node-reboots
    comment: turned off
acknowledged:
  - name: fixed
    comment: fixed meanwhile
`), "konmon.yaml")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	pods := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	findings := []checks.Finding{
		{Check: "pod-container-waiting", GVR: pods, Namespace: "dev", Name: "web", Message: "container waiting"},
		{Check: checks.ErrorCheck, Key: "broken-check", Message: "TypeError"},
	}
	ig := &ignorer{config: cfg, regexps: []*regexp.Regexp{regexp.MustCompile("waiting"), regexp.MustCompile("TypeError")}}
	enabled := []string{"pod-container-waiting", "broken-check", "pvc-almost-full", "pvc-full-soon", "certificate-expires-soon", "secret-credential-expires-soon"}
	noData := map[string]string{
		"pvc-almost-full":                "volume-stats: not every kubelet could be asked",
		"pvc-full-soon":                  "volume-stats: not every kubelet could be asked",
		"secret-credential-expires-soon": "credentials: not every Secret could be read",
	}
	got := ig.ruleProblems(findings, now, 14*24*time.Hour, enabled, noData)
	want := []string{
		"konmon.yaml:ignore[1]: matches no finding of this run (the namespace was deleted)",
		"konmon.yaml:ignore[2]: expired, it matched until 2026-11-30 (expired)",
		"konmon.yaml:ignore[3]: expires soon, it matches until 2027-01-10 (expires soon)",
		"konmon.yaml:ignore[6]: not known, its checks got no data: volume-stats: not every kubelet could be asked (only for checks without data)",
		"konmon.yaml:ignore[7]: matches no finding of this run (one of its checks got data)",
		"konmon.yaml:ignore[8]: matches no finding of this run; no check of this run is one it is for (turned off?) (turned off)",
		"konmon.yaml:acknowledged[0]: matches no finding of this run (fixed meanwhile)",
		// A regex never hides a failing check.
		"--ignore-finding-regex TypeError: matches no finding of this run",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d problems, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("problem %d: got %q, want %q", i, got[i], want[i])
		}
	}
	if ig.rules() != 12 {
		t.Errorf("rules: got %d, want 12", ig.rules())
	}
	if got[3].counts() || !got[4].counts() {
		t.Errorf("counts: an unchecked rule must not count for exit 4, an unused one must")
	}
	// 0: no rule is reported for expiring soon.
	for _, p := range ig.ruleProblems(findings, now, 0, enabled, noData) {
		if p.Problem == "expiring" {
			t.Errorf("reported without --expiring-within: %s", p)
		}
	}
}

func TestPrintRuleProblems(t *testing.T) {
	for _, tc := range []struct {
		name       string
		problems   []ruleProblem
		rules      int
		within     time.Duration
		incomplete bool
		want       string
	}{
		{"no rules", nil, 0, 0, false, "Rules: none (--config, --ignore-finding-regex).\n"},
		{"all used", nil, 3, 14 * 24 * time.Hour, false, "Rules: all 3 match a finding of this run, none expires within 14d.\n"},
		{"all used, no expiry window", nil, 1, 0, false, "Rules: the one rule matches a finding of this run.\n"},
		{
			"one unused, incomplete",
			[]ruleProblem{{Source: "c.yaml:ignore[0]", Problem: "unused", Comment: "x"}},
			2, 12 * time.Hour, true,
			"Rules to clean up (1 of 2):\n  c.yaml:ignore[0]: matches no finding of this run (x)\n" +
				"Not everything could be listed or checked (see above): a rule for what is missing looks unused.\n" +
				"A rule which matches nothing now may be for a problem which comes back from time to time (a nightly Job, a rollout): check before you delete it.\n",
		},
		{
			"only expired, incomplete",
			[]ruleProblem{{Source: "c.yaml:ignore[0]", Problem: "expired", Until: "2026-01-01"}},
			1, 0, true,
			"Rules to clean up (1 of 1):\n  c.yaml:ignore[0]: expired, it matched until 2026-01-01\n",
		},
	} {
		var out bytes.Buffer
		printRuleProblems(&out, tc.problems, tc.rules, tc.within, tc.incomplete)
		if out.String() != tc.want {
			t.Errorf("%s: got\n%s\nwant\n%s", tc.name, out.String(), tc.want)
		}
	}
}

func TestChecksWithoutData(t *testing.T) {
	defs := []*checks.Definition{
		{Name: "pvc-almost-full", Uses: []string{"volume-stats"}},
		{Name: "node-reboots", Uses: []string{"node-boots"}},
		{Name: "conditions"},
	}
	got := checksWithoutData(defs, map[string]string{"volume-stats": "not every kubelet could be asked"})
	if len(got) != 1 || got["pvc-almost-full"] != "volume-stats: not every kubelet could be asked" {
		t.Errorf("got %v", got)
	}
}

func TestValidateUnusedRules(t *testing.T) {
	for _, tc := range []struct {
		name       string
		l          checkLoop
		only, ns   []string
		wantErr    string
		wantUnused bool
	}{
		{"off", checkLoop{expiringWithin: "14d"}, []string{"csr-pending"}, []string{"dev"}, "", false},
		{"on", checkLoop{unusedRules: true, expiringWithin: "14d"}, nil, nil, "", true},
		{"fail implies on", checkLoop{failUnused: true, expiringWithin: "0d"}, nil, nil, "", true},
		{"namespace", checkLoop{unusedRules: true, expiringWithin: "14d"}, nil, []string{"dev"}, "not with --namespace", true},
		{"check names", checkLoop{failUnused: true, expiringWithin: "14d"}, []string{"csr-pending"}, nil, "not with check names", true},
		{"repeat", checkLoop{unusedRules: true, repeat: true, expiringWithin: "14d"}, nil, nil, "not with --repeat", true},
		{"while", checkLoop{unusedRules: true, while: ".", expiringWithin: "14d"}, nil, nil, "not with --while", true},
		{"bad window", checkLoop{unusedRules: true, expiringWithin: "soon"}, nil, nil, "--expiring-within", false},
	} {
		err := tc.l.validateUnusedRules(tc.only, tc.ns)
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: got %v, want an error with %q", tc.name, err, tc.wantErr)
		case tc.wantErr == "" && tc.l.unusedRules != tc.wantUnused:
			t.Errorf("%s: unusedRules %v", tc.name, tc.l.unusedRules)
		}
	}
}
