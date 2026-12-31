// Package checks loads checks written in TypeScript or JavaScript and runs
// them on the objects of a cluster. The core checks of konmon use the same
// mechanism as user checks: they are files embedded in the binary.
package checks

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"path"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Options configure Load.
type Options struct {
	// Disabled are glob patterns of check names to drop. It wins over
	// Enable.
	Disabled []string
	// Enable are glob patterns of check names to turn on, also those which
	// are off by default (enabled: false in their definition).
	Enable []string
	// Only are glob patterns of the check names to keep; empty keeps all.
	// A pattern which matches no check is an error (a typo would otherwise
	// run no check at all). A pattern which is a check name turns that
	// check on, also one which is off by default.
	Only []string
	// Params overrides parameters: check name → param → value (JSON or a
	// plain string). The check name may be a glob pattern: the param is
	// set on every matching check which has it (see resolveParams).
	Params map[string]map[string]string
	// Timeout is the limit of CPU time for one call of a check function (on
	// Linux; elsewhere wall-clock time). The wall-clock limit is wallFactor
	// times this.
	Timeout time.Duration
	// Workers is the number of JavaScript runtimes; 0 means GOMAXPROCS.
	Workers int
	// Exclude removes resource types from the match of all checks (e.g.
	// --exclude-resource). Checks can still read them if listed in reads.
	Exclude func(schema.GroupResource) bool
	Log     *slog.Logger
}

// Engine runs checks. Evaluate must not be called concurrently.
type Engine struct {
	defs []*Definition
	// all are the loaded checks, also the ones which do not run.
	all []*Definition
	// flagOff are the checks which flags turned off (Disabled, Only), not
	// the ones which are only off by default.
	flagOff  map[string]bool
	opts     Options
	mu       sync.Mutex
	runtimes []*jsRuntime
	// lastRun: when a check with an Interval last ran, by name.
	lastRun map[string]time.Time
}

// Load compiles core and user checks. A user check with the name of a core
// check replaces it.
func Load(core, user []Source, opts Options) (*Engine, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = time.Second
	}
	if opts.Workers <= 0 {
		opts.Workers = runtime.GOMAXPROCS(0)
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	byName := map[string]*Definition{}
	var order []string
	add := func(srcs []Source, isCore bool) error {
		seen := map[string]string{}
		for _, src := range srcs {
			prg, err := compile(src)
			if err != nil {
				return err
			}
			d, err := define(src, prg, isCore)
			if err != nil {
				return err
			}
			if other, dup := seen[d.Name]; dup {
				return fmt.Errorf("check %q is defined in %s and %s", d.Name, other, src.Path)
			}
			seen[d.Name] = src.Path
			if old, ok := byName[d.Name]; ok {
				opts.Log.Info("check overrides core check", "check", d.Name, "path", src.Path, "core", old.Path)
			} else {
				order = append(order, d.Name)
			}
			byName[d.Name] = d
		}
		return nil
	}
	if err := add(core, true); err != nil {
		return nil, err
	}
	if err := add(user, false); err != nil {
		return nil, err
	}
	params, err := resolveParams(order, byName, opts.Params)
	if err != nil {
		return nil, err
	}
	for _, p := range slices.Concat(opts.Only, opts.Enable) {
		if !slices.ContainsFunc(order, func(name string) bool { return globMatch(name, []string{p}) }) {
			return nil, fmt.Errorf("no check matches %q", p)
		}
	}
	e := &Engine{opts: opts, flagOff: map[string]bool{}}
	for _, name := range order {
		d := byName[name]
		e.all = append(e.all, d)
		if globMatch(name, opts.Disabled) || (len(opts.Only) > 0 && !globMatch(name, opts.Only)) {
			e.flagOff[name] = true
			continue
		}
		// A check which is off by default needs --enable-check, or its name
		// as an argument of `konmon check`.
		if !d.EnabledByDefault && !globMatch(name, opts.Enable) && !literalMatch(name, opts.Only) {
			continue
		}
		if err := d.setParams(params[name]); err != nil {
			return nil, err
		}
		e.defs = append(e.defs, d)
	}
	if len(e.defs) == 0 && len(opts.Only) > 0 {
		return nil, fmt.Errorf("no check left to run: selected %v, enabled %v, disabled %v",
			opts.Only, opts.Enable, opts.Disabled)
	}
	if opts.Log != nil {
		for _, d := range e.all {
			switch d.LegacyCategory {
			case "hygiene":
				opts.Log.Warn("category is deprecated, use severity: this hygiene check reports info, which never alerts", "check", d.Name, "path", d.Path)
			case "health":
				opts.Log.Warn("category is deprecated and ignored, use severity", "check", d.Name, "path", d.Path)
			}
		}
	}
	byNameAsc := func(defs []*Definition) { sort.Slice(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name }) }
	byNameAsc(e.defs)
	byNameAsc(e.all)
	return e, nil
}

// Checks returns the checks which run, sorted by name.
func (e *Engine) Checks() []*Definition { return e.defs }

// AllChecks returns all loaded checks, sorted by name: also the ones which
// flags turned off and the ones which are off by default.
func (e *Engine) AllChecks() []*Definition { return e.all }

// State tells why a check runs or not, for `konmon checks list --all`.
func (e *Engine) State(name string) string {
	switch {
	case slices.ContainsFunc(e.defs, func(d *Definition) bool { return d.Name == name }):
		return "enabled"
	case e.flagOff[name]:
		return "disabled"
	default:
		return "off by default"
	}
}

// Watch reports whether objects of a type are needed: some check runs on
// them or reads them.
func (e *Engine) Watch(gr schema.GroupResource) bool {
	if Denied(gr) {
		return false
	}
	for _, d := range e.defs {
		if e.matches(d, gr) || d.reads.contains(gr) {
			return true
		}
	}
	return false
}

func (e *Engine) matches(d *Definition, gr schema.GroupResource) bool {
	return d.Matches(gr) && (e.opts.Exclude == nil || !e.opts.Exclude(gr))
}

// Store reports whether objects of a type are checked, and so worth keeping
// in the database. Types which are only read by checks, or matched only by
// checks with store: false, stay in memory.
func (e *Engine) Store(gr schema.GroupResource) bool {
	for _, d := range e.defs {
		if d.StoreObjects && e.matches(d, gr) {
			return true
		}
	}
	return false
}

// UsesNodeBoots reports whether a check needs the reboots of Nodes
// (Snapshot.SetNodeReboots).
func (e *Engine) UsesNodeBoots() bool {
	for _, d := range e.defs {
		if d.uses("node-boots") {
			return true
		}
	}
	return false
}

// UsesAPIServerReadyz reports whether a check needs the readiness of the
// API servers (Snapshot.SetAPIServerReadyz).
func (e *Engine) UsesAPIServerReadyz() bool {
	for _, d := range e.defs {
		if d.uses("apiserver-readyz") {
			return true
		}
	}
	return false
}

// UsesServerVersion reports whether a check needs the versions of the API
// servers (Snapshot.SetServerVersions).
func (e *Engine) UsesServerVersion() bool {
	for _, d := range e.defs {
		if d.uses("server-version") {
			return true
		}
	}
	return false
}

// UsesHistory reports whether a check needs condition history.
func (e *Engine) UsesHistory() bool {
	for _, d := range e.defs {
		if d.uses("history") {
			return true
		}
	}
	return false
}

// UsesVolumeStats reports whether a check needs the usage of volumes
// (Snapshot.SetVolumeStats).
func (e *Engine) UsesVolumeStats() bool {
	for _, d := range e.defs {
		if d.uses("volume-stats") {
			return true
		}
	}
	return false
}

// UsesCredentials reports whether a check needs the certificates and
// tokens in the data of Secrets (Snapshot.SetCredentials).
func (e *Engine) UsesCredentials() bool {
	for _, d := range e.defs {
		if d.uses("credentials") {
			return true
		}
	}
	return false
}

// UsesContainerUsage reports whether a check needs the use of containers
// (Snapshot.SetContainerUsage).
func (e *Engine) UsesContainerUsage() bool {
	for _, d := range e.defs {
		if d.uses("container-usage") {
			return true
		}
	}
	return false
}

// UsesUsageHistory reports whether a check needs the use of the
// containers of workloads over time (Snapshot.SetUsageHistory).
func (e *Engine) UsesUsageHistory() bool {
	for _, d := range e.defs {
		if d.uses("usage-history") {
			return true
		}
	}
	return false
}

// Failure is a check which threw (or returned invalid findings) for one
// object. The previous findings of that check for that object should stay
// as they are: the check did not say they are resolved.
type Failure struct {
	Check string
	UID   string
	// Object is namespace/name, for messages.
	Object string
	Err    error
	// Uncovered: the check read what konmon could not get: a type in a
	// namespace whose objects could not be listed (RBAC, see
	// Snapshot.SetPartial), a type not synced yet, the stats of a kubelet.
	// That is no problem of the cluster: no ErrorCheck finding. Err is then
	// the plain error, without "TypeError" and stack.
	Uncovered bool
}

// Result of one evaluation.
type Result struct {
	// Findings of all checks, including one ErrorCheck finding per Failure.
	Findings []Finding
	Failures []Failure
	// Skipped are the checks which did not run: their Interval has not
	// passed since they last ran. Their previous findings stay as they are.
	Skipped  []string
	Objects  int
	Calls    int
	Duration time.Duration
}

type task struct {
	idx  int
	item Item
	defs []*Definition
}

type taskResult struct {
	findings []Finding
	failures []Failure
	calls    int
}

// Evaluate runs all checks on all objects of the snapshot. hist may be nil.
// It fails only if ctx ends; errors of single checks are reported as
// Failures.
func (e *Engine) Evaluate(ctx context.Context, snap *Snapshot, hist History, now time.Time) (*Result, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	start := time.Now()
	for len(e.runtimes) < e.opts.Workers {
		rt, err := newRuntime(e.defs, e.opts)
		if err != nil {
			return nil, err
		}
		e.runtimes = append(e.runtimes, rt)
	}

	due, skipped := e.due(now)
	byType := map[schema.GroupResource][]*Definition{}
	var tasks []task
	for i, it := range snap.Items() {
		gr := it.GVR.GroupResource()
		defs, ok := byType[gr]
		if !ok {
			for _, d := range due {
				if e.matches(d, gr) {
					defs = append(defs, d)
				}
			}
			byType[gr] = defs
		}
		if len(defs) > 0 {
			tasks = append(tasks, task{idx: i, item: it, defs: defs})
		}
	}

	results := make([]taskResult, len(snap.Items()))
	ch := make(chan task)
	var wg sync.WaitGroup
	for _, rt := range e.runtimes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rt.begin(snap, hist, now)
			for t := range ch {
				results[t.idx] = rt.run(t)
			}
		}()
	}
	var err error
feed:
	for _, t := range tasks {
		// select picks a random ready case: without this check a cancelled
		// evaluation could still run (and return) everything.
		if err = ctx.Err(); err != nil {
			break
		}
		select {
		case ch <- t:
		case <-ctx.Done():
			err = ctx.Err()
			break feed
		}
	}
	close(ch)
	wg.Wait()
	if err != nil {
		return nil, fmt.Errorf("evaluation aborted: %w", err)
	}

	res := &Result{Skipped: skipped, Objects: len(tasks), Duration: time.Since(start)}
	for i := range results {
		res.Findings = append(res.Findings, results[i].findings...)
		res.Failures = append(res.Failures, results[i].failures...)
		res.Calls += results[i].calls
	}
	res.Findings = append(res.Findings, errorFindings(e.defs, res.Failures)...)
	e.ran(due, snap, res.Failures, now)
	return res, nil
}

// due returns the checks to run at now, and the names of those whose
// Interval has not passed since they last ran. A hundredth of the Interval
// is slack: the evaluations are not exactly --eval-interval apart.
func (e *Engine) due(now time.Time) ([]*Definition, []string) {
	var due []*Definition
	var skipped []string
	for _, d := range e.defs {
		if last, ok := e.lastRun[d.Name]; ok && d.Interval > 0 && now.Sub(last) < d.Interval-d.Interval/100 {
			skipped = append(skipped, d.Name)
			continue
		}
		due = append(due, d)
	}
	return due, skipped
}

// ran records the runs of the checks with an Interval. A check which could
// not see everything (a type it depends on is pending or stale, an
// uncovered failure) runs again at the next evaluation.
func (e *Engine) ran(due []*Definition, snap *Snapshot, failures []Failure, now time.Time) {
	uncovered := map[string]bool{}
	for _, f := range failures {
		if f.Uncovered {
			uncovered[f.Check] = true
		}
	}
	for _, d := range due {
		if d.Interval <= 0 || uncovered[d.Name] || snap.dependsOnPending(d) {
			continue
		}
		if e.lastRun == nil {
			e.lastRun = map[string]time.Time{}
		}
		e.lastRun[d.Name] = now
	}
}

// resolveParams expands glob patterns in the check names of params: a
// pattern sets a param on each check it matches which has that param, so
// '*-expires-soon.warningDays=30' sets it on all checks of that family.
// A pattern which sets a param on no check is an error, like an unknown
// check name. A check named literally wins over a pattern; two patterns
// which set the same param of a check to different values are an error.
func resolveParams(order []string, byName map[string]*Definition, params map[string]map[string]string) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	set := func(check, param, value string) {
		if out[check] == nil {
			out[check] = map[string]string{}
		}
		out[check][param] = value
	}
	var patterns []string
	for name, ps := range params {
		if !strings.ContainsAny(name, "*?[\\") {
			if _, ok := byName[name]; !ok {
				return nil, fmt.Errorf("params for unknown check %q", name)
			}
			for k, v := range ps {
				set(name, k, v)
			}
			continue
		}
		if _, err := path.Match(name, ""); err != nil {
			return nil, fmt.Errorf("params for checks %q: %w", name, err)
		}
		patterns = append(patterns, name)
	}
	sort.Strings(patterns)
	fromPattern := map[[2]string]string{} // check, param → pattern
	for _, p := range patterns {
		names := slices.Sorted(maps.Keys(params[p]))
		for _, param := range names {
			value := params[p][param]
			matched := false
			for _, name := range order {
				if ok, _ := path.Match(p, name); !ok {
					continue
				}
				if _, has := byName[name].Params[param]; !has {
					continue
				}
				matched = true
				if _, literal := params[name][param]; literal {
					continue
				}
				if other, ok := fromPattern[[2]string{name, param}]; ok && out[name][param] != value {
					return nil, fmt.Errorf("params %s.%s and %s.%s both set %s.%s", other, param, p, param, name, param)
				}
				fromPattern[[2]string{name, param}] = p
				set(name, param, value)
			}
			if !matched {
				return nil, fmt.Errorf("params %s.%s: no check matches %q and has param %q", p, param, p, param)
			}
		}
	}
	return out, nil
}
