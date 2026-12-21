package cmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/watch"
)

func TestRepeatCheckWhile(t *testing.T) {
	var msg bytes.Buffer
	runs := 0
	err := repeatCheck(context.Background(), &msg, time.Millisecond, true, func(context.Context) (bool, error) {
		runs++
		switch runs {
		case 1:
			return true, errFindings // still matching
		case 2:
			return false, errors.New("list pods: unexpected error") // retried after a successful run
		case 3:
			return false, errIncomplete // nothing matches, but not everything was listed
		case 4:
			return true, nil
		}
		return false, errFindings // findings, but none matches
	})
	if err != nil || runs != 5 {
		t.Fatalf("err %v after %d runs", err, runs)
	}
	for _, want := range []string{"Trying again", "Not everything could be listed"} {
		if !strings.Contains(msg.String(), want) {
			t.Errorf("missing %q in:\n%s", want, msg.String())
		}
	}
}

func TestRepeatCheckStopsOnAnErrorBeforeTheFirstRun(t *testing.T) {
	runs := 0
	err := repeatCheck(context.Background(), &bytes.Buffer{}, time.Millisecond, true, func(context.Context) (bool, error) {
		runs++
		return false, errors.New("--check-param: no check x")
	})
	if err == nil || runs != 1 {
		t.Errorf("err %v after %d runs", err, runs)
	}
}

func TestRetryCheck(t *testing.T) {
	refused := &net.OpError{Op: "dial", Err: errors.New("connection refused")}
	bad := errors.New("bad flag")
	for _, c := range []struct {
		name     string
		retries  int
		errs     []error
		wantRuns int
		wantErr  error
	}{
		{"network error, then ok", 5, []error{refused, io.ErrUnexpectedEOF, nil}, 3, nil},
		{"gives up", 2, []error{refused, refused, refused, nil}, 3, refused},
		{"findings are no error to retry", 5, []error{errFindings}, 1, errFindings},
		{"other errors end it", 5, []error{bad, nil}, 1, bad},
		{"0 retries forever", 0, []error{refused, refused, refused, refused, refused, refused, refused, nil}, 8, nil},
	} {
		runs := 0
		err := retryCheck(context.Background(), &bytes.Buffer{}, c.retries, time.Millisecond, func(context.Context) (bool, error) {
			runs++
			return false, c.errs[runs-1]
		})
		if runs != c.wantRuns || (c.wantErr != nil && !errors.Is(err, c.wantErr)) || (c.wantErr == nil && runs == len(c.errs) && err != nil) {
			t.Errorf("%s: err %v after %d runs", c.name, err, runs)
		}
	}
}

func TestWhileLinesMatchEachConditionType(t *testing.T) {
	f := &checks.Finding{Check: "conditions", Condition: "Failed/FailureTarget"}
	line := `  ns jobs j Condition Failed/FailureTarget=True BackoffLimitExceeded: Job has reached the specified backoff limit [conditions]`
	re := regexp.MustCompile(`Failed=True`)
	if !slices.ContainsFunc(whileLines(f, line), re.MatchString) {
		t.Errorf("Failed=True does not match %v", whileLines(f, line))
	}
	if got := whileLines(&checks.Finding{Condition: "Ready"}, "x"); len(got) != 1 {
		t.Errorf("one condition type: %v", got)
	}
	// A pattern written for the quoted message of an older konmon.
	f.Message = "Condition Failed/FailureTarget=True BackoffLimitExceeded: Job has reached the specified backoff limit"
	f.Details = map[string]string{"status": "True", "reason": "BackoffLimitExceeded", "message": "Job has reached the specified backoff limit"}
	re = regexp.MustCompile(`Failed=True BackoffLimitExceeded "Job`)
	if !slices.ContainsFunc(whileLines(f, line), re.MatchString) {
		t.Errorf("old pattern does not match %v", whileLines(f, line))
	}
}

func TestAgeWindow(t *testing.T) {
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	o := checkOptions{ignoreYounger: "5m", ignoreOlder: "2026-10-30T12:00:00Z"}
	notBefore, notAfter, err := o.ageWindow(now)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		f    checks.Finding
		want bool
	}{
		{checks.Finding{Check: "conditions", Since: now.Add(-time.Minute)}, false},     // too young
		{checks.Finding{Check: "conditions", Since: now.Add(-time.Hour)}, true},        // inside
		{checks.Finding{Check: "conditions", Since: now.Add(-48 * time.Hour)}, false},  // too old
		{checks.Finding{Check: "container-image-tag"}, true},                           // no start time
		{checks.Finding{Check: checks.ErrorCheck, Since: now.Add(-time.Minute)}, true}, // never hidden
	} {
		if got := inAgeWindow(&c.f, notBefore, notAfter); got != c.want {
			t.Errorf("%s since %s: %v", c.f.Check, c.f.Since, got)
		}
	}
	for _, bad := range []checkOptions{{ignoreOlder: "yesterday"}, {ignoreYounger: "-5m"}} {
		if _, _, err := bad.ageWindow(now); err == nil {
			t.Errorf("want an error for %+v", bad)
		}
	}
}

func TestCheckNotesArePrintedWhenTheyChange(t *testing.T) {
	var n checkNotes
	var out bytes.Buffer
	n.print(&out, []string{"a", "b"})
	n.print(&out, []string{"a", "b"})
	n.print(&out, nil)
	n.print(&out, []string{"b"})
	if got := out.String(); got != "a\nb\nb\n" {
		t.Errorf("got %q", got)
	}
}

func TestUncoveredNotes(t *testing.T) {
	stats := errors.New("stats missing")
	failures := []checks.Failure{
		{Check: "gateway-references-missing", Object: "app/r1", Err: errors.New("resource gateways only listed"), Uncovered: true},
		{Check: "gateway-references-missing", Object: "app/r2", Err: errors.New("resource gateways only listed"), Uncovered: true},
		{Check: "gateway-references-missing", Object: "other/r3", Err: errors.New("x"), Uncovered: true}, // outside -n app
		{Check: "conditions", Object: "app/p", Err: errors.New("boom")},                                  // a real failure
		{Check: "pvc-full-soon", Object: "app/v", Err: stats, Uncovered: true},
		{Check: "node-disk-almost-full", Object: "/n1", Err: stats, Uncovered: true},
		{Check: "node-disk-almost-full", Object: "/n2", Err: stats, Uncovered: true},
	}
	// Without -n: cluster-scoped objects (Nodes) are named too.
	got := uncoveredNotes(failures, nil)
	want := []string{
		"resource gateways only listed: gateway-references-missing (2 objects, e.g. app/r1)",
		"stats missing: node-disk-almost-full (2 objects, e.g. n1), pvc-full-soon (1 object, e.g. app/v)",
		"x: gateway-references-missing (1 object, e.g. other/r3)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	// -n app: only objects in app.
	got = uncoveredNotes(failures, []string{"app"})
	want = []string{
		"resource gateways only listed: gateway-references-missing (2 objects, e.g. app/r1)",
		"stats missing: pvc-full-soon (1 object, e.g. app/v)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("-n app: got %q", got)
	}
}

func TestPlainNamespaces(t *testing.T) {
	if got := (&findingFilter{namespaces: []string{"a", "b", "a"}}).plainNamespaces(); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("got %v", got)
	}
	if got := (&findingFilter{namespaces: []string{"a", "team-*"}}).plainNamespaces(); got != nil {
		t.Errorf("glob: got %v", got)
	}
}

func TestListingNotes(t *testing.T) {
	pods := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	jobs := schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}
	secrets := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
	l := describeListing(&watch.ListResult{
		Forbidden:    []schema.GroupVersionResource{secrets},
		PerNamespace: map[schema.GroupVersionResource][]string{pods: {"a", "b"}, jobs: {"a", "b"}},
		ForbiddenIn:  map[string][]schema.GroupVersionResource{"c": {pods, jobs}},
	})
	if !l.partial() {
		t.Error("not partial")
	}
	got := strings.Join(l.notes([]string{"cause: x (1 object, e.g. a/b)"}), "\n")
	want := strings.Join([]string{
		"Not allowed to list in all namespaces, listed in a, b only: jobs.batch, pods",
		"Not allowed to list in namespace c: jobs.batch, pods",
		"Not allowed to list: secrets",
		"Not checked because cause: x (1 object, e.g. a/b)",
	}, "\n")
	if got != want {
		t.Errorf("notes:\n%s\nwant:\n%s", got, want)
	}
	if describeListing(&watch.ListResult{}).partial() {
		t.Error("an empty listing is partial")
	}
}

func TestEnableCheck(t *testing.T) {
	const off = "container-resources-missing"
	has := func(c checkFlags, only ...string) bool {
		t.Helper()
		e, _, err := c.engine(slog.New(slog.DiscardHandler), only)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(e.Checks(), func(d *checks.Definition) bool { return d.Name == off })
	}
	if has(checkFlags{}) {
		t.Errorf("%s runs without --enable-check", off)
	}
	if !has(checkFlags{enabled: []string{off}}) {
		t.Errorf("--enable-check %s does not run it", off)
	}
	if !has(checkFlags{}, off) {
		t.Errorf("'konmon check %s' does not run it", off)
	}
	if _, _, err := (&checkFlags{enabled: []string{"nope"}}).engine(slog.New(slog.DiscardHandler), nil); err == nil {
		t.Error("want an error for an unknown --enable-check value")
	}
}

func TestNotNegative(t *testing.T) {
	if err := notNegative(flagValue{"--for", 0}, flagValue{"--retention", time.Hour}); err != nil {
		t.Error(err)
	}
	err := notNegative(flagValue{"--for", time.Minute}, flagValue{"--retention", -time.Hour})
	if err == nil || err.Error() != "--retention must not be negative" {
		t.Errorf("got %v", err)
	}
}

func TestFailing(t *testing.T) {
	health := &checks.Finding{Check: "conditions", Severity: "warning"}
	orphan := &checks.Finding{Check: "orphaned", Severity: "info"}
	for _, tc := range []struct {
		name string
		f    *checks.Finding
		only []string
		want bool
	}{
		{"health, all checks", health, nil, true},
		{"health, by glob", health, []string{"cond*"}, true},
		{"hygiene, all checks", orphan, nil, false},
		{"hygiene, named", orphan, []string{"conditions", "orphaned"}, true},
		{"hygiene, by glob", orphan, []string{"orph*"}, false},
		{"hygiene, all by glob", orphan, []string{"*"}, false},
		{"hygiene, another check named", orphan, []string{"conditions"}, false},
	} {
		if got := failing(tc.f, tc.only); got != tc.want {
			t.Errorf("%s: failing = %v, want %v", tc.name, got, tc.want)
		}
	}
}
