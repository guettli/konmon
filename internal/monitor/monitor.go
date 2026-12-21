// Package monitor connects the watcher, the store and the notifier: it writes
// every change to the store, runs the checks periodically, and keeps the
// findings (and alerts) up to date.
package monitor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/watch"
)

// Source provides the current objects of the cluster.
type Source interface {
	Synced() bool
	Snapshot() []watch.Item
	// Available returns the types whose objects are fully known.
	Available() []schema.GroupVersionResource
	// Pending returns the watched types whose objects are not known yet.
	Pending() []watch.PendingType
	// Stale returns the watched types whose list and watch calls fail.
	Stale() []watch.StaleType
}

// Notifier receives the state of all findings after each evaluation.
type Notifier interface {
	Notify(ctx context.Context, now time.Time, firing, resolved []store.FindingRow) error
}

// Config configures a Monitor.
type Config struct {
	Checks *checks.Engine
	// Ignore drops findings (config rules, --ignore-finding-regex): it
	// returns the rule which matches, or "". nil drops none.
	Ignore func(f *checks.Finding, now time.Time) string
	// Escalate returns the severity of a finding which is open for openFor
	// (config escalate rules), the after of the rule which raised it and
	// the rule; rule "" leaves the severity. nil escalates none.
	Escalate func(f *checks.Finding, openFor time.Duration, now time.Time) (severity string, after time.Duration, rule string)
	// Namespaces are glob patterns of the namespaces to look into: objects
	// of other namespaces are ignored completely. Empty: all namespaces.
	Namespaces []string
	// ExcludeNamespaces are glob patterns of namespaces to ignore completely.
	ExcludeNamespaces []string
	// StoreType decides which resource types are written to the database.
	// Types only read by checks stay in memory. nil stores everything.
	StoreType func(schema.GroupResource) bool
	// ObservePod is called with every Pod of the watch (not of excluded
	// namespaces), stored or not, outside of a transaction; it must not
	// block. nil: none.
	ObservePod func(obj *unstructured.Unstructured)
	// ObserveSecret is called like ObservePod with every Secret (its
	// metadata: the watch never has the data). nil: none.
	ObserveSecret func(obj *unstructured.Unstructured)
	// ForgetSecret is called with the UID of each deleted Secret. nil: none.
	ForgetSecret func(uid string)
	// StoreRevisions decides for which resource types full revisions are kept.
	StoreRevisions func(schema.GroupResource) bool
	// HistoryWindow is how much condition history checks can see.
	HistoryWindow time.Duration
	// VolumeStats returns the usage of volumes for checks which use
	// "volume-stats" (see checks.Snapshot.SetVolumeStats); nil (or a nil
	// map) means not known yet.
	VolumeStats func(now time.Time) (stats map[checks.VolumeKey]checks.VolumeStats, complete bool)
	// NodeDisks returns the usage of the disks of the Nodes, from the same
	// kubelet summaries (see checks.Snapshot.SetNodeDisks); nil (or a nil
	// map) means not known yet.
	NodeDisks func(now time.Time) (disks map[string]checks.NodeDisk, complete bool)
	// ContainerUsage returns the use of the containers for checks which use
	// "container-usage" (see checks.Snapshot.SetContainerUsage); nil (or a
	// nil map) if it is not known yet.
	ContainerUsage func(now time.Time) (usage map[checks.PodKey]checks.PodUsage, complete bool)
	// Credentials returns the certificates and tokens in Secrets for checks
	// which use "credentials" (see checks.Snapshot.SetCredentials); nil
	// (or a nil map) if they are not known yet.
	Credentials func(now time.Time) (creds map[checks.SecretKey]checks.SecretCredentials, complete bool)
	// ServerVersions returns the versions of the API servers seen recently
	// (see checks.Snapshot.SetServerVersions); none if not known yet.
	ServerVersions func() []string
	// APIServerReadyz returns the readiness of the API servers (see
	// checks.Snapshot.SetAPIServerReadyz); nil if not known.
	APIServerReadyz func(now time.Time) *checks.APIServerReadyz
	// For is how long a finding must be open before it fires.
	For time.Duration
	// EvalInterval is the time between two evaluations.
	EvalInterval time.Duration
	// ResendResolved is how long resolved findings are passed to the notifier.
	ResendResolved time.Duration
	// Retention is how long history is kept. 0 keeps it forever.
	Retention time.Duration
	Log       *slog.Logger
}

// Monitor is the single writer of the store.
type Monitor struct {
	cfg      Config
	store    *store.Store
	source   Source
	notifier Notifier

	// boots: the boot IDs of the Nodes by uid, see nodeReboots; loaded
	// from the store at the first evaluation.
	boots map[string][]store.NodeBoot

	// usageHistory: the use of the workloads for checks which use
	// "usage-history", read from the store at usageHistoryAt.
	usageHistory   map[checks.WorkloadKey]checks.WorkloadUsage
	usageHistoryAt time.Time

	lastEval    atomic.Int64  // unix ms of the last successful evaluation
	evaluations atomic.Uint64 // successful evaluations
	// notifyFailing: the last evaluation could not send its alerts (Run
	// only).
	notifyFailing bool
}

// notifyError is an error of sending alerts: the evaluation itself worked,
// and the next one sends them again.
type notifyError struct{ err error }

func (e *notifyError) Error() string { return "notify: " + e.err.Error() }
func (e *notifyError) Unwrap() error { return e.err }

// evaluated logs the result of an evaluation of Run. An Alertmanager which
// cannot be reached is logged when it starts and when it ends, not at every
// evaluation: konmon sends all open alerts again each time anyway.
func (m *Monitor) evaluated(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return // shutting down: a cancelled request says nothing about Alertmanager
	}
	var ne *notifyError
	switch {
	case errors.As(err, &ne):
		if !m.notifyFailing {
			m.notifyFailing = true
			m.cfg.Log.Warn("cannot send alerts to Alertmanager; every evaluation tries again", "err", ne.err)
		}
	case err != nil:
		m.cfg.Log.Error("evaluation failed", "err", err)
	case m.notifyFailing:
		m.notifyFailing = false
		m.cfg.Log.Info("sending alerts to Alertmanager again")
	}
}

// New creates a Monitor. notifier may be nil.
func New(cfg Config, s *store.Store, source Source, notifier Notifier) *Monitor {
	return &Monitor{cfg: cfg, store: s, source: source, notifier: notifier}
}

// Evaluations returns the number of successful evaluations.
func (m *Monitor) Evaluations() uint64 { return m.evaluations.Load() }

// LastEvaluation returns the time of the last successful evaluation.
func (m *Monitor) LastEvaluation() time.Time {
	v := m.lastEval.Load()
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v)
}

const (
	flushInterval = time.Second
	maxBatch      = 1000
	pruneInterval = time.Hour
)

// Run consumes events until ctx is done.
func (m *Monitor) Run(ctx context.Context, events <-chan any) error {
	flush := time.NewTicker(flushInterval)
	defer flush.Stop()
	eval := time.NewTicker(m.cfg.EvalInterval)
	defer eval.Stop()
	prune := time.NewTicker(pruneInterval)
	defer prune.Stop()

	// first: no evaluation of a synced source yet. The first one runs as
	// soon as the source has synced, not one EvalInterval after the start:
	// konmon is not ready (/readyz) before it.
	first := true
	var batch []any
	doFlush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := m.apply(ctx, batch, time.Now())
		batch = batch[:0]
		return err
	}
	for {
		select {
		case <-ctx.Done():
			// Use a fresh context: the events are already received and should
			// not get lost on shutdown.
			flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if len(batch) > 0 {
				return m.apply(flushCtx, batch, time.Now())
			}
			return nil
		case ev := <-events:
			if u, ok := ev.(watch.Upsert); ok && m.cfg.ObservePod != nil && u.GVR.Group == "" && u.GVR.Resource == "pods" &&
				!m.excluded(u.Obj.GetNamespace()) {
				m.cfg.ObservePod(u.Obj)
			}
			if u, ok := ev.(watch.Upsert); ok && m.cfg.ObserveSecret != nil && u.GVR.Group == "" && u.GVR.Resource == "secrets" &&
				!m.excluded(u.Obj.GetNamespace()) {
				m.cfg.ObserveSecret(u.Obj)
			}
			if d, ok := ev.(watch.Delete); ok && m.cfg.ForgetSecret != nil && d.GVR.Group == "" && d.GVR.Resource == "secrets" {
				m.cfg.ForgetSecret(d.UID)
			}
			if u, ok := ev.(watch.Upsert); ok && !m.stored(u.GVR) {
				// Only read by checks (e.g. Leases, which change all the
				// time): the watcher's cache has it, the database not. No
				// write transaction for it.
				continue
			}
			batch = append(batch, ev)
			if len(batch) >= maxBatch {
				if err := doFlush(); err != nil {
					return err
				}
			}
		case <-flush.C:
			if err := doFlush(); err != nil {
				return err
			}
			if first && m.source.Synced() {
				first = false
				eval.Reset(m.cfg.EvalInterval)
				m.evaluated(ctx, m.Evaluate(ctx, time.Now()))
			}
		case <-eval.C:
			if err := doFlush(); err != nil {
				return err
			}
			if m.source.Synced() {
				first = false
			}
			m.evaluated(ctx, m.Evaluate(ctx, time.Now()))
		case <-prune.C:
			m.prune(ctx, time.Now())
		}
	}
}

// excluded reports whether the objects of a namespace are not looked into:
// outside of Namespaces, or matched by ExcludeNamespaces. Cluster-scoped
// objects (namespace "") are always looked into.
func (m *Monitor) excluded(namespace string) bool {
	if namespace == "" {
		return false
	}
	if len(m.cfg.Namespaces) > 0 && !matchGlob(namespace, m.cfg.Namespaces) {
		return true
	}
	return matchGlob(namespace, m.cfg.ExcludeNamespaces)
}

// matchGlob reports whether the namespace matches one of the patterns.
func matchGlob(namespace string, patterns []string) bool {
	for _, p := range patterns {
		if ok, err := path.Match(p, namespace); err == nil && ok {
			return true
		}
	}
	return false
}

func (m *Monitor) stored(gvr schema.GroupVersionResource) bool {
	return m.cfg.StoreType == nil || m.cfg.StoreType(gvr.GroupResource())
}

// apply writes a batch of watch events in one transaction.
func (m *Monitor) apply(ctx context.Context, batch []any, now time.Time) error {
	var changed, history, deleted int
	err := m.store.Update(ctx, func(tx *store.Tx) error {
		for _, ev := range batch {
			switch e := ev.(type) {
			case watch.Upsert:
				if m.excluded(e.Obj.GetNamespace()) {
					continue
				}
				if !m.stored(e.GVR) {
					continue
				}
				c, h, err := m.upsert(tx, e, now)
				if err != nil {
					return err
				}
				if c {
					changed++
				}
				history += h
			case watch.Delete:
				if err := tx.MarkDeleted(e.UID, now); err != nil {
					return err
				}
				deleted++
			case watch.Synced:
				if !m.stored(e.GVR) {
					continue
				}
				n, err := tx.MarkMissingDeleted(e.GVR.GroupResource(), e.UIDs, now)
				if err != nil {
					return err
				}
				if n > 0 {
					m.cfg.Log.Info("objects deleted while not watching", "resource", e.GVR.String(), "count", n)
				}
				deleted += n
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("apply %d events: %w", len(batch), err)
	}
	m.cfg.Log.Debug("applied events", "events", len(batch), "changed", changed, "conditionChanges", history, "deleted", deleted)
	return nil
}

func (m *Monitor) upsert(tx *store.Tx, e watch.Upsert, now time.Time) (changed bool, historyRows int, err error) {
	obj := e.Obj
	data, err := json.Marshal(withoutManagedFields(obj.Object))
	if err != nil {
		return false, 0, fmt.Errorf("encode %s %s/%s: %w", e.GVR.Resource, obj.GetNamespace(), obj.GetName(), err)
	}
	hash, err := contentHash(obj)
	if err != nil {
		return false, 0, err
	}
	ref := store.ObjectRef{
		GVR: e.GVR, Kind: obj.GetKind(), Namespace: obj.GetNamespace(), Name: obj.GetName(), UID: string(obj.GetUID()),
	}
	keep := m.cfg.StoreRevisions != nil && m.cfg.StoreRevisions(e.GVR.GroupResource())
	changed, err = tx.UpsertObject(ref, obj.GetResourceVersion(), hash, data, keep, now)
	if err != nil || !changed {
		return changed, 0, err
	}
	historyRows, err = tx.UpdateConditions(ref.UID, Conditions(obj, e.GVR), now)
	return changed, historyRows, err
}

// withoutManagedFields returns a shallow copy of the object without
// metadata.managedFields, for the database: the watcher keeps their
// managers for checks (orphaned), but contentHash ignores them, so a stored
// copy would go stale.
func withoutManagedFields(obj map[string]any) map[string]any {
	meta, ok := obj["metadata"].(map[string]any)
	if !ok {
		return obj
	}
	if _, ok := meta["managedFields"]; !ok {
		return obj
	}
	m := make(map[string]any, len(meta))
	for k, v := range meta {
		if k != "managedFields" {
			m[k] = v
		}
	}
	o := make(map[string]any, len(obj))
	maps.Copy(o, obj)
	o["metadata"] = m
	return o
}

// volatileConditionFields change without anything happening (heartbeats).
var volatileConditionFields = []string{"lastHeartbeatTime", "lastProbeTime", "lastUpdateTime"}

// contentHash hashes the object without fields which change without a real
// change: resourceVersion, managedFields and condition heartbeats.
func contentHash(obj *unstructured.Unstructured) (string, error) {
	c := obj.DeepCopy()
	unstructured.RemoveNestedField(c.Object, "metadata", "resourceVersion")
	unstructured.RemoveNestedField(c.Object, "metadata", "managedFields")
	for _, p := range conditionPaths {
		conds, found, err := unstructured.NestedSlice(c.Object, p...)
		if err != nil || !found {
			continue
		}
		for _, raw := range conds {
			if m, ok := raw.(map[string]any); ok {
				for _, f := range volatileConditionFields {
					delete(m, f)
				}
			}
		}
		if err := unstructured.SetNestedSlice(c.Object, conds, p...); err != nil {
			return "", err
		}
	}
	data, err := json.Marshal(c.Object)
	if err != nil {
		return "", fmt.Errorf("hash %s/%s: %w", obj.GetNamespace(), obj.GetName(), err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

var conditionPaths = [][]string{
	{"status", "conditions"},
	{"spec", "status", "conditions"}, // hetznerbaremetalhosts, see check-conditions
}

// Conditions extracts status.conditions of an object.
func Conditions(obj *unstructured.Unstructured, gvr schema.GroupVersionResource) []store.Condition {
	p := conditionPaths[0]
	if gvr.Resource == "hetznerbaremetalhosts" {
		p = conditionPaths[1]
	}
	raw, _, err := unstructured.NestedSlice(obj.Object, p...)
	if err != nil {
		return nil
	}
	result := make([]store.Condition, 0, len(raw))
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			continue
		}
		c := store.Condition{}
		c.Type, _ = m["type"].(string)
		if c.Type == "" {
			continue
		}
		c.Status, _ = m["status"].(string)
		c.Reason, _ = m["reason"].(string)
		c.Message, _ = m["message"].(string)
		c.LastTransitionTime, _ = m["lastTransitionTime"].(string)
		result = append(result, c)
	}
	return result
}

// Evaluate runs the checks, updates the findings and notifies. It does not
// evaluate until the source has synced: otherwise findings of objects which
// are not listed yet would be resolved. Findings of types which are still
// pending keep their state.
func (m *Monitor) Evaluate(ctx context.Context, now time.Time) error {
	if !m.source.Synced() {
		m.cfg.Log.Debug("not synced yet, skipping evaluation")
		// Alerts of the store (from before a restart) are sent again, or
		// Alertmanager would resolve them.
		return m.notifyOpen(ctx, now, 4*m.cfg.EvalInterval)
	}
	// Objects of pending types are missing: findings of these types keep
	// their state, and those of checks which read them, unless the type is
	// stuck. Then a check which reads it reports what it can without it,
	// and an uncovered failure (no check-error finding) keeps its previous
	// findings of the object.
	pending := map[schema.GroupResource]struct{}{}
	pendingChecks := map[string]struct{}{}
	for _, p := range m.source.Pending() {
		pending[p.GroupResource] = struct{}{}
		if p.Stuck {
			continue
		}
		for _, d := range m.cfg.Checks.Checks() {
			if d.DependsOn(p.GroupResource) {
				pendingChecks[d.Name] = struct{}{}
			}
		}
	}
	var items []checks.Item
	for _, it := range m.source.Snapshot() {
		if m.excluded(it.Obj.GetNamespace()) {
			continue
		}
		items = append(items, checks.Item{GVR: it.GVR, Obj: it.Obj})
	}
	var hist checks.History
	if m.cfg.Checks.UsesHistory() {
		rows, err := m.store.ConditionHistorySince(ctx, now.Add(-m.cfg.HistoryWindow))
		if err != nil {
			return err
		}
		hist = StoreHistory(rows)
	}
	// A slow check must not stall the event loop for long: Evaluate runs in
	// it. An aborted evaluation changes no findings, but the firing alerts
	// are sent again, or Alertmanager would resolve them.
	evalCtx, cancel := context.WithTimeout(ctx, 3*m.cfg.EvalInterval)
	snap := checks.NewSnapshot(items, m.source.Available())
	snap.SetSkippedNamespaces(m.excluded)
	for gr := range pending {
		snap.SetPending(gr)
	}
	for _, st := range m.source.Stale() {
		snap.SetStale(st.GroupResource, st.Since)
	}
	if m.cfg.VolumeStats != nil {
		if v, complete := m.cfg.VolumeStats(now); v != nil {
			snap.SetVolumeStats(v, complete)
		}
	}
	if m.cfg.NodeDisks != nil {
		if d, complete := m.cfg.NodeDisks(now); d != nil {
			snap.SetNodeDisks(d, complete)
		}
	}
	if m.cfg.ContainerUsage != nil {
		if u, complete := m.cfg.ContainerUsage(now); u != nil {
			snap.SetContainerUsage(u, complete)
		}
	}
	if m.cfg.Checks.UsesNodeBoots() {
		if r, err := m.nodeReboots(ctx, now, items); err != nil {
			// ctx.nodeReboots throws: the previous findings stay.
			m.cfg.Log.Warn("cannot read the boots of Nodes", "err", err)
			snap.SetNodeRebootsFailed()
		} else {
			snap.SetNodeReboots(r)
		}
	}
	if m.cfg.Checks.UsesUsageHistory() {
		if h, err := m.readUsageHistory(ctx, now); err != nil {
			// ctx.usageHistory throws: the previous findings stay.
			m.cfg.Log.Warn("cannot read the usage history", "err", err)
			snap.SetUsageHistoryFailed()
		} else {
			snap.SetUsageHistory(h)
		}
	}
	if m.cfg.ServerVersions != nil {
		snap.SetServerVersions(m.cfg.ServerVersions())
	}
	if m.cfg.APIServerReadyz != nil {
		snap.SetAPIServerReadyz(m.cfg.APIServerReadyz(now))
	}
	if m.cfg.Credentials != nil {
		if c, complete := m.cfg.Credentials(now); c != nil {
			snap.SetCredentials(c, complete)
		}
	}
	res, err := m.cfg.Checks.Evaluate(evalCtx, snap, hist, now)
	cancel()
	if err != nil {
		nctx, ncancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		nerr := m.notifyOpen(nctx, now, 0)
		ncancel()
		var ne *notifyError
		switch {
		case errors.As(nerr, &ne):
			// Alertmanager is down: Run logs that once, not here every time.
			m.cfg.Log.Debug("notify after aborted evaluation", "err", nerr)
		case nerr != nil:
			m.cfg.Log.Error("notify after aborted evaluation", "err", nerr)
		}
		return err
	}
	if res.Duration > m.cfg.EvalInterval {
		m.cfg.Log.Warn("evaluation is slower than --eval-interval", "duration", res.Duration.Round(time.Millisecond),
			"objects", res.Objects, "calls", res.Calls)
	}
	failed := make(map[[2]string]struct{}, len(res.Failures))
	for _, f := range res.Failures {
		failed[[2]string{f.Check, f.UID}] = struct{}{}
		if f.Uncovered {
			// A type it reads is pending: the watcher logs that.
			m.cfg.Log.Debug("check could not run", "check", f.Check, "uid", f.UID, "err", f.Err)
			continue
		}
		m.cfg.Log.Warn("check failed", "check", f.Check, "uid", f.UID, "err", f.Err)
	}
	current := make([]checks.Finding, 0, len(res.Findings))
	ignoredBy := map[string]string{} // finding ID → rule
	for i := range res.Findings {
		if m.cfg.Ignore != nil {
			if rule := m.cfg.Ignore(&res.Findings[i], now); rule != "" {
				ignoredBy[res.Findings[i].ID()] = rule
				continue
			}
		}
		current = append(current, res.Findings[i])
	}
	m.cfg.Log.Debug("evaluated", "objects", res.Objects, "calls", res.Calls, "findings", len(current),
		"ignored", len(ignoredBy), "failures", len(res.Failures), "duration", res.Duration.Round(time.Millisecond))

	// A check which failed for an object keeps its previous findings for
	// that object: otherwise they would resolve, and fire again later with
	// a new start time. The same for objects of a type which is pending,
	// and for checks which did not run (intervalSeconds).
	skipped := make(map[string]struct{}, len(res.Skipped))
	for _, name := range res.Skipped {
		skipped[name] = struct{}{}
	}
	keep := func(r *store.FindingRow) bool {
		if _, ok := skipped[r.Finding.Check]; ok {
			return true
		}
		if _, ok := skipped[r.Finding.Key]; ok && r.Finding.Check == checks.ErrorCheck {
			return true
		}
		if _, ok := pending[r.Finding.GVR.GroupResource()]; ok {
			return true
		}
		if _, ok := pendingChecks[r.Finding.Check]; ok {
			return true
		}
		_, ok := failed[[2]string{r.Finding.Check, r.Finding.UID}]
		return ok
	}
	var open, resolved []store.FindingRow
	err = m.store.Update(ctx, func(tx *store.Tx) error {
		var err error
		open, resolved, err = tx.SyncFindings(current, keep, now)
		return err
	})
	if err != nil {
		return err
	}
	for i := range resolved {
		f := &resolved[i].Finding
		if rule, ok := ignoredBy[f.ID()]; ok {
			// Still there, but a rule (new or changed config) drops it now.
			m.cfg.Log.Info("finding ignored", "finding", f.Line(now), "rule", rule, "openFor", now.Sub(resolved[i].FirstSeen).Round(time.Second))
			continue
		}
		m.cfg.Log.Info("finding resolved", "finding", f.Line(now), "openFor", now.Sub(resolved[i].FirstSeen).Round(time.Second))
	}
	var firing []store.FindingRow
	for _, r := range open {
		if forDur := m.forOf(&r.Finding); now.Sub(r.FirstSeen) >= forDur {
			// Log once: in the evaluation where the finding crossed For.
			if now.Sub(r.FirstSeen)-m.cfg.EvalInterval < forDur {
				m.cfg.Log.Info("finding firing", "finding", r.Finding.Line(now))
			}
			// An escalate rule may raise info, which never alerts, to warning.
			if sev, after, rule := m.escalate(&r, now.Sub(r.FirstSeen), now); rule != "" &&
				now.Sub(r.FirstSeen)-m.cfg.EvalInterval < after {
				m.cfg.Log.Info("finding escalated", "finding", r.Finding.Line(now), "severity", sev, "rule", rule)
			}
			if checks.Alerts(r.Finding.Severity) {
				firing = append(firing, r)
			}
		}
	}
	m.evaluations.Add(1)
	if m.lastEval.Swap(now.UnixMilli()) == 0 {
		m.cfg.Log.Info("first evaluation finished", "open", len(open))
	}
	if m.notifier == nil {
		return nil
	}
	recent, err := m.store.ResolvedSince(ctx, now.Add(-m.cfg.ResendResolved))
	if err != nil {
		return err
	}
	// Only report resolved findings which fired before.
	var resolvedFired []store.FindingRow
	for _, r := range recent {
		// LastSeen, not ResolvedAt: the alert must have fired at the last
		// evaluation which saw the finding, and the labels of the resolved
		// alert must be those of the firing one.
		if r.LastSeen.Sub(r.FirstSeen) >= m.forOf(&r.Finding) {
			m.escalate(&r, r.LastSeen.Sub(r.FirstSeen), now)
			if checks.Alerts(r.Finding.Severity) {
				resolvedFired = append(resolvedFired, r)
			}
		}
	}
	if err := m.notifier.Notify(ctx, now, firing, resolvedFired); err != nil {
		return &notifyError{err}
	}
	return nil
}

// forOf is how long a finding must be open before it fires: the check's
// forSeconds, or --for.
func (m *Monitor) forOf(f *checks.Finding) time.Duration {
	if f.For > 0 {
		return f.For
	}
	return m.cfg.For
}

// escalate applies the escalate rules to a finding which is open for
// openFor: it sets the raised severity and returns it, the rule's after and
// the rule ("" if none raised it).
func (m *Monitor) escalate(r *store.FindingRow, openFor time.Duration, now time.Time) (string, time.Duration, string) {
	if m.cfg.Escalate == nil {
		return r.Finding.Severity, 0, ""
	}
	sev, after, rule := m.cfg.Escalate(&r.Finding, openFor, now)
	if rule != "" {
		r.Finding.Severity = sev
	}
	return sev, after, rule
}

// notifyOpen sends the findings which fired at their last evaluation,
// according to the store. maxAge (0: any) skips findings not seen for
// longer: after a long downtime the store is stale, Alertmanager has
// resolved them, and the next evaluation tells.
func (m *Monitor) notifyOpen(ctx context.Context, now time.Time, maxAge time.Duration) error {
	if m.notifier == nil {
		return nil
	}
	open, err := m.store.FindingsAt(ctx, now)
	if err != nil {
		return err
	}
	var firing []store.FindingRow
	for _, r := range open {
		if r.ResolvedAt.IsZero() && r.LastSeen.Sub(r.FirstSeen) >= m.forOf(&r.Finding) &&
			(maxAge == 0 || now.Sub(r.LastSeen) < maxAge) {
			m.escalate(&r, r.LastSeen.Sub(r.FirstSeen), now)
			if checks.Alerts(r.Finding.Severity) {
				firing = append(firing, r)
			}
		}
	}
	if err := m.notifier.Notify(ctx, now, firing, nil); err != nil {
		return &notifyError{err}
	}
	return nil
}

// StoreHistory gives checks the condition history read from the store.
type StoreHistory map[string][]store.HistoryRow

func (h StoreHistory) Conditions(uid string) []checks.HistoryEntry {
	rows := h[uid]
	result := make([]checks.HistoryEntry, 0, len(rows))
	for _, r := range rows {
		result = append(result, checks.HistoryEntry{
			ObservedAt: r.ObservedAt, Change: r.Change, Type: r.Type, Status: r.Status,
			Reason: r.Reason, Message: r.Message, LastTransitionTime: r.LastTransitionTime,
		})
	}
	return result
}

func (m *Monitor) prune(ctx context.Context, now time.Time) {
	if m.cfg.Retention <= 0 {
		return
	}
	var n int64
	err := m.store.Update(ctx, func(tx *store.Tx) error {
		var err error
		n, err = tx.Prune(now.Add(-m.cfg.Retention))
		return err
	})
	if err != nil {
		m.cfg.Log.Error("prune failed", "err", err)
		return
	}
	m.cfg.Log.Info("pruned history", "rows", n, "olderThan", now.Add(-m.cfg.Retention).Format(time.RFC3339))
}
