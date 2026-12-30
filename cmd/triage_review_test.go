package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guettli/konmon/internal/checks"
)

func TestTriageReview(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	// now is 2026-10-27.
	in := `# rules of team a
ignore:
  # still needed
  - namespace: team-a
    comment: used
  - namespace: gone # deleted in 2026-09
    comment: unused
  - check: orphaned
    until: "2026-10-01"
    comment: expired
  - check: conditions
    condition: Stalled
    until: "2026-11-01"
    comment: expires soon
  - check: pvc-*
    comment: no data
acknowledged:
  - name: w3
    comment: known
`
	if err := os.WriteFile(path, []byte(in), 0o600); err != nil {
		t.Fatal(err)
	}
	findings := []checks.Finding{
		*conditionFinding("team-a", "w1", "Stalled", "True", "Waiting"),
		*conditionFinding("team-b", "w3", "Degraded", "True", "Broken"),
	}
	input := strings.Join([]string{
		"d",           // expired: drop
		"?", "x", "d", // unused: what it matches, an unknown key, drop
		"k",                           // unchecked: keep
		"e", "2026-10-01", "e", "30d", // expiring: a wrong date is asked again, then extended
		"",           // used: next
		"e", "never", // acknowledged: it has no expiry, nothing changes
	}, "\n") + "\n"
	s, out := newTriage(t, path, input)
	enabled := []string{"conditions", "orphaned", "pvc-almost-full"}
	noData := map[string]string{"pvc-almost-full": "volume-stats: not every kubelet could be asked"}
	if err := s.review(findings, enabled, noData); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"6 rules in " + path + ", 4 to look at first.",
		"[1/6] " + path + ":ignore[2]\n      check: orphaned  until: 2026-10-01\n      expired, it matched until 2026-10-01\n      comment: expired",
		"[2/6] " + path + ":ignore[1]",
		"It matches no finding of this run.",
		`Unknown answer "x".`,
		"[3/6] " + path + ":ignore[2]\n      check: pvc-*\n      not known, its checks got no data: volume-stats: not every kubelet could be asked",
		"[4/6] " + path + ":ignore[1]",
		"matches 1 finding, expires soon: it matches until 2026-11-01",
		"that day is in the past",
		"It matches until 2026-11-26 now.",
		"[5/6] " + path + ":ignore[0]",
		"[6/6] " + path + ":acknowledged[0]\n      name: w3\n      matches 1 finding (still reported)",
		"Unchanged.",
		"Saved 3 changes",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in output:\n%s", want, out.String())
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `# rules of team a
ignore:
  # still needed
  - namespace: team-a
    comment: used
  - check: conditions
    condition: Stalled
    until: "2026-11-26"
    comment: expires soon
  - check: pvc-*
    comment: no data
acknowledged:
  - name: w3
    comment: known
`
	if string(data) != want {
		t.Errorf("got:\n%s\nwant:\n%s", data, want)
	}
}

func TestTriageReviewQuitAndEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "konmon.yaml")
	if err := os.WriteFile(path, []byte("ignore:\n  - namespace: gone\n    comment: unused\n  - namespace: old\n    comment: unused\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, out := newTriage(t, path, "q\n")
	if err := s.review(nil, []string{"conditions"}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "[1/2]") || strings.Contains(out.String(), "[2/2]") || !strings.Contains(out.String(), "No changes.") {
		t.Errorf("q must end the review:\n%s", out.String())
	}

	empty := filepath.Join(t.TempDir(), "empty.yaml")
	s, out = newTriage(t, empty, "")
	if err := s.review(nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "No ignore or acknowledged rules in") {
		t.Errorf("got:\n%s", out.String())
	}
}

func TestValidateReview(t *testing.T) {
	if err := validateReview(false, false, nil, nil); err != nil {
		t.Error(err)
	}
	for _, tc := range []struct {
		fromDB, baseline bool
		only, ns         []string
		want             string
	}{
		{true, false, nil, nil, "--from-db"},
		{false, true, nil, nil, "--baseline"},
		{false, false, []string{"orphaned"}, nil, "check names"},
		{false, false, nil, []string{"dev"}, "--namespace"},
	} {
		if err := validateReview(tc.fromDB, tc.baseline, tc.only, tc.ns); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("got %v, want an error with %q", err, tc.want)
		}
	}
}
