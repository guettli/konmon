package checks

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/kubenorm/podselector"

	"github.com/guettli/konmon/internal/certs"
)

// maxGroupLen is the length a group title is cut to.
const maxGroupLen = 200

// oneLine makes a title from a check fit on one line: quoted (Go syntax)
// if it holds a control character, cut to limit runes ("…" at the end).
func oneLine(s string, limit int) string {
	if strings.IndexFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		s = strconv.Quote(s)
	}
	if r := []rune(s); len(r) > limit {
		s = string(r[:limit-1]) + "…"
	}
	return s
}

// maxFindingsPerCall protects against a check that returns one finding per
// array element of something large.
const maxFindingsPerCall = 100

// HistoryEntry is one change of a condition.
type HistoryEntry struct {
	ObservedAt         time.Time
	Change             string // "set" or "removed"
	Type               string
	Status             string
	Reason             string
	Message            string
	LastTransitionTime string
}

// History gives checks the condition history of objects.
type History interface {
	Conditions(uid string) []HistoryEntry
}

// jsRuntime is one goja runtime with all checks loaded. goja runtimes are not
// safe for concurrent use; each worker owns one.
type jsRuntime struct {
	vm      *goja.Runtime
	opts    Options
	checks  []*loadedCheck
	byName  map[string]*loadedCheck
	now     time.Time
	rand    uint64
	snap    *Snapshot
	hist    History
	current *loadedCheck
	// uncovered: the error the current call threw because it read objects
	// which are not known (see mustCover); a failure is uncovered only if
	// the call ended with it, not if the check caught it.
	uncovered *goja.Object
	// uncoveredErr is the error of uncovered, without "TypeError" and the
	// stack of the exception.
	uncoveredErr error
	// pendingHas: the current call asked ctx.has about a pending type and
	// got false, or caught the error of reading one.
	pendingHas error
	// resources: the result of ctx.resources() per check, for one
	// evaluation.
	resources map[*loadedCheck]goja.Value
	// Saved before any check code runs: a check may replace the globals.
	freezeFn goja.Callable
	dateCtor *goja.Object
	// broken is set if preparing an evaluation failed; all calls fail.
	broken error
	// threadClock returns the CPU clock of the calling, locked OS thread
	// (threadCPU; tests replace it). run sets cpu for its calls.
	threadClock func() (func() (time.Duration, bool), bool)
	cpu         func() (time.Duration, bool)
}

type loadedCheck struct {
	def *Definition
	fn  goja.Callable
	// base holds the functions of ctx; each call gets a fresh, frozen ctx
	// with base as prototype, so a check cannot leave state for the next
	// object (which may run in another runtime).
	base *goja.Object
}

// wallFactor: the wall-clock limit of a call is this times its CPU time
// limit (Options.Timeout).
const wallFactor = 10

// maxStackFrames is the number of frames a timeout error shows.
const maxStackFrames = 8

// timeoutError tells which limit a call hit and where the check was. Its
// message becomes the message of a check-error finding, which must not
// change from one evaluation to the next: the measured times are logged, not
// part of it.
type timeoutError struct {
	limit, wallLimit time.Duration
	cpu, wall        time.Duration
	// cpuKnown is false if the CPU time of the thread could not be read:
	// cpu is then the wall-clock time.
	cpuKnown bool
	stack    string
}

func (e *timeoutError) Error() string {
	var msg string
	switch {
	case !e.cpuKnown:
		msg = fmt.Sprintf("check took longer than %s", e.limit)
	case e.cpu >= e.limit:
		msg = fmt.Sprintf("check used more than %s of CPU time: it does too much work for one object", e.limit)
	default:
		msg = fmt.Sprintf("check did not finish within %s although it got less than %s of CPU time: konmon gets too little CPU (raise its CPU request, or the node is overloaded)", e.wallLimit, e.limit)
	}
	if e.stack != "" {
		msg += ", at " + e.stack
	}
	return msg
}

func round(d time.Duration) time.Duration {
	if d >= time.Second {
		return d.Round(10 * time.Millisecond)
	}
	return d.Round(time.Millisecond)
}

// formatStack formats the innermost frames of a JavaScript stack in one line:
// "fn (file.ts:12) <- caller (file.ts:40)". Without columns: where a loop is
// interrupted varies more within a line than between lines.
func formatStack(frames []goja.StackFrame) string {
	parts := make([]string, 0, min(len(frames), maxStackFrames)+1)
	for i := range frames {
		if len(parts) == maxStackFrames {
			parts = append(parts, "...")
			break
		}
		f := &frames[i]
		p := f.Position()
		if p.Filename == "" {
			parts = append(parts, f.FuncName())
			continue
		}
		parts = append(parts, fmt.Sprintf("%s (%s:%d)", f.FuncName(), p.Filename, p.Line))
	}
	return strings.Join(parts, " <- ")
}

func newRuntime(defs []*Definition, opts Options) (*jsRuntime, error) {
	rt := &jsRuntime{vm: goja.New(), opts: opts, byName: map[string]*loadedCheck{}, threadClock: threadCPU}
	// Checks must give the same result for the same input: Date and
	// Math.random are deterministic.
	rt.vm.SetTimeSource(func() time.Time { return rt.now })
	rt.vm.SetRandSource(rt.random)
	console := rt.vm.NewObject()
	for _, name := range []string{"log", "info", "warn", "error", "debug"} {
		if err := console.Set(name, rt.log); err != nil {
			return nil, err
		}
	}
	if err := rt.vm.Set("console", console); err != nil {
		return nil, err
	}
	rt.freezeFn, _ = goja.AssertFunction(rt.vm.Get("Object").ToObject(rt.vm).Get("freeze"))
	rt.dateCtor = rt.vm.Get("Date").ToObject(rt.vm)
	for _, d := range defs {
		obj, err := runProgram(rt.vm, d.program)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", d.Path, err)
		}
		fn, ok := goja.AssertFunction(obj.Get("check"))
		if !ok {
			return nil, fmt.Errorf("%s: no check function", d.Path)
		}
		lc := &loadedCheck{def: d, fn: fn}
		rt.checks = append(rt.checks, lc)
		rt.byName[d.Name] = lc
	}
	return rt, nil
}

// random is a xorshift generator, reset before every call.
func (rt *jsRuntime) random() float64 {
	rt.rand ^= rt.rand << 13
	rt.rand ^= rt.rand >> 7
	rt.rand ^= rt.rand << 17
	return float64(rt.rand>>11) / (1 << 53)
}

func (rt *jsRuntime) log(call goja.FunctionCall) goja.Value {
	args := make([]any, 0, len(call.Arguments))
	for _, a := range call.Arguments {
		args = append(args, a.String())
	}
	name := ""
	if rt.current != nil {
		name = rt.current.def.Name
	}
	rt.opts.Log.Debug(fmt.Sprint(args...), "check", name)
	return goja.Undefined()
}

// begin prepares the runtime for one evaluation: one ctx base per check.
func (rt *jsRuntime) begin(snap *Snapshot, hist History, now time.Time) {
	rt.snap, rt.hist, rt.now = snap, hist, now
	rt.resources = map[*loadedCheck]goja.Value{}
	rt.broken = nil
	defer func() {
		if r := recover(); r != nil {
			rt.broken = fmt.Errorf("prepare evaluation: %v", r)
		}
	}()
	for _, lc := range rt.checks {
		lc.base = rt.newContextBase(lc)
	}
}

func (rt *jsRuntime) freeze(o *goja.Object) {
	if _, err := rt.freezeFn(goja.Undefined(), o); err != nil {
		panic(err)
	}
}

// set sets a property without calling setters a check may have put on
// Object.prototype.
func (rt *jsRuntime) set(o *goja.Object, name string, v any) {
	must(o.DefineDataProperty(name, rt.vm.ToValue(v), goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE))
}

func (rt *jsRuntime) newDate(t time.Time) goja.Value {
	d, err := rt.vm.New(rt.dateCtor, rt.vm.ToValue(t.UnixMilli()))
	must(err)
	return d
}

// callContext is the ctx argument of one call. It is fresh and frozen, so a
// check cannot change ctx.now or ctx itself for the next object. This is
// not isolation: module variables and globals are shared between calls.
func (rt *jsRuntime) callContext(lc *loadedCheck, resource *goja.Object) *goja.Object {
	ctx := rt.vm.NewObject()
	must(ctx.SetPrototype(lc.base))
	rt.set(ctx, "now", rt.newDate(rt.now))
	rt.set(ctx, "resource", resource)
	rt.freeze(ctx)
	return ctx
}

func (rt *jsRuntime) newContextBase(lc *loadedCheck) *goja.Object {
	vm := rt.vm
	ctx := vm.NewObject()
	rt.set(ctx, "params", wrap(vm, lc.def.Params))
	rt.set(ctx, "serverVersions", func() goja.Value {
		if !lc.def.uses("server-version") {
			panic(vm.NewTypeError(fmt.Sprintf("check %s uses ctx.serverVersions but does not declare uses: [\"server-version\"]", lc.def.Name)))
		}
		if len(rt.snap.serverVersions) == 0 {
			rt.throwUncovered(errors.New("the version of the API server is not known yet"))
		}
		vals := make([]any, 0, len(rt.snap.serverVersions))
		for _, v := range rt.snap.serverVersions {
			vals = append(vals, v)
		}
		a := vm.NewArray(vals...)
		rt.freeze(a)
		return a
	})
	rt.set(ctx, "nodeReboots", func(node string) goja.Value {
		if !lc.def.uses("node-boots") {
			panic(vm.NewTypeError(fmt.Sprintf("check %s uses ctx.nodeReboots but does not declare uses: [\"node-boots\"]", lc.def.Name)))
		}
		if rt.snap.nodeRebootsFailed {
			rt.throwUncovered(errors.New("the reboots of Nodes could not be read"))
		}
		if rt.snap.nodeReboots == nil {
			return goja.Null()
		}
		times := rt.snap.nodeReboots[node]
		vals := make([]any, 0, len(times))
		for _, t := range times {
			vals = append(vals, rt.newDate(t))
		}
		a := vm.NewArray(vals...)
		rt.freeze(a)
		return a
	})
	rt.set(ctx, "apiserverReadyz", func() goja.Value {
		if !lc.def.uses("apiserver-readyz") {
			panic(vm.NewTypeError(fmt.Sprintf("check %s uses ctx.apiserverReadyz but does not declare uses: [\"apiserver-readyz\"]", lc.def.Name)))
		}
		r := rt.snap.apiserverReadyz
		if r == nil {
			rt.throwUncovered(errors.New("the readiness of the API server is not known (yet)"))
		}
		failed := make([]any, 0, len(r.Failed))
		for _, f := range r.Failed {
			o := vm.NewObject()
			rt.set(o, "name", f.Name)
			rt.set(o, "message", f.Message)
			rt.freeze(o)
			failed = append(failed, o)
		}
		fa := vm.NewArray(failed...)
		rt.freeze(fa)
		o := vm.NewObject()
		rt.set(o, "time", rt.newDate(r.Time))
		rt.set(o, "failed", fa)
		rt.freeze(o)
		return o
	})
	rt.set(ctx, "has", func(resource string) bool {
		gr := rt.resource(lc, resource)
		if err := rt.snap.pendingErr(gr); err != nil {
			// Not "not served": the check reports what it can without the
			// type, and its previous findings of the object are kept.
			rt.pendingHas = err
			return false
		}
		return rt.snap.Available(gr)
	})
	rt.set(ctx, "coversNamespace", func(namespace string) bool {
		return rt.snap.CoversNamespace(namespace)
	})
	rt.set(ctx, "resources", func() goja.Value {
		// The same frozen array for all calls of an evaluation, so a check
		// can cache what it derives from it.
		if v, ok := rt.resources[lc]; ok {
			return v
		}
		// A pending type exists, its objects are only not known yet:
		// reading it throws, and the findings of the object are kept.
		seen := map[schema.GroupResource]bool{}
		var names []string
		add := func(gr schema.GroupResource) {
			if !seen[gr] && lc.def.canRead(gr) {
				seen[gr] = true
				names = append(names, FormatResource(gr))
			}
		}
		for gr := range rt.snap.available {
			add(gr)
		}
		for gr := range rt.snap.pending {
			add(gr)
		}
		sort.Strings(names)
		vals := make([]any, len(names))
		for i, n := range names {
			vals[i] = n
		}
		arr := vm.NewArray(vals...)
		rt.freeze(arr)
		rt.resources[lc] = arr
		return arr
	})
	rt.set(ctx, "get", func(resource string, namespace goja.Value, name string) goja.Value {
		gr := rt.readable(lc, resource)
		ns := ""
		if namespace != nil && !goja.IsUndefined(namespace) && !goja.IsNull(namespace) {
			ns = namespace.String()
		}
		rt.mustCover(gr, ns, false)
		obj := rt.snap.get(gr, ns, name)
		if obj == nil {
			return goja.Null()
		}
		return wrap(vm, obj.Object)
	})
	rt.set(ctx, "list", func(resource string, opts goja.Value) goja.Value {
		gr := rt.readable(lc, resource)
		o := rt.listOptions(opts)
		if o.ownerNamespace != "" && !o.hasNamespace {
			// Owned objects are in the namespace of their owner.
			rt.mustCover(gr, o.ownerNamespace, false)
		} else {
			rt.mustCover(gr, o.namespace, !o.hasNamespace)
		}
		objs := rt.snap.list(gr, o)
		vals := make([]any, 0, len(objs))
		for _, o := range objs {
			vals = append(vals, wrap(vm, o.Object))
		}
		return vm.NewArray(vals...)
	})
	history := vm.NewObject()
	rt.set(history, "conditions", func(obj goja.Value, since goja.Value) goja.Value {
		if !lc.def.uses("history") {
			panic(vm.NewTypeError(fmt.Sprintf("check %s uses ctx.history but does not declare uses: [\"history\"]", lc.def.Name)))
		}
		if rt.hist == nil {
			panic(vm.NewTypeError("condition history is not available (no database)"))
		}
		uid := uidOf(vm, obj)
		var sinceT time.Time
		if since != nil && !goja.IsUndefined(since) && !goja.IsNull(since) {
			t, err := toTime(since.Export())
			if err != nil {
				panic(vm.NewTypeError("history.conditions: since: " + err.Error()))
			}
			sinceT = t
		}
		var vals []any
		for _, h := range rt.hist.Conditions(uid) {
			if h.ObservedAt.Before(sinceT) {
				continue
			}
			o := vm.NewObject()
			at, _ := vm.New(vm.Get("Date"), vm.ToValue(h.ObservedAt.UnixMilli()))
			must(o.Set("observedAt", at))
			must(o.Set("change", h.Change))
			must(o.Set("type", h.Type))
			must(o.Set("status", h.Status))
			must(o.Set("reason", h.Reason))
			must(o.Set("message", h.Message))
			must(o.Set("lastTransitionTime", h.LastTransitionTime))
			vals = append(vals, o)
		}
		return vm.NewArray(vals...)
	})
	rt.freeze(history)
	rt.set(ctx, "history", history)
	rt.set(ctx, "volumeStats", func(pvc goja.Value) goja.Value {
		if !lc.def.uses("volume-stats") {
			panic(vm.NewTypeError(fmt.Sprintf("check %s uses ctx.volumeStats but does not declare uses: [\"volume-stats\"]", lc.def.Name)))
		}
		key := volumeKeyOf(vm, pvc)
		if rt.snap.volumes == nil {
			// Not collected yet: the previous findings of the PVC are kept.
			rt.throwUncovered(errors.New("volume stats are not collected yet"))
		}
		st, ok := rt.snap.volumes[key]
		switch {
		case ok && st.Stale:
			rt.throwUncovered(fmt.Errorf("volume stats of %s/%s are out of date: the kubelet of node %s could not be asked", key.Namespace, key.PVC, st.Node))
		case !ok && !rt.snap.volumesComplete:
			rt.throwUncovered(errStatsMissing)
		case !ok:
			return goja.Null()
		}
		o := vm.NewObject()
		must(o.Set("node", st.Node))
		must(o.Set("pod", st.Pod))
		if st.Trend != nil {
			must(o.Set("growthBytesPerDay", st.Trend.BytesPerDay))
			must(o.Set("growthSince", rt.newDate(st.Trend.Since)))
			if !st.Trend.FullAt.IsZero() {
				must(o.Set("fullAt", rt.newDate(st.Trend.FullAt)))
			}
		}
		must(o.Set("volume", st.Volume))
		must(o.Set("time", rt.newDate(st.Time)))
		for name, v := range map[string]*uint64{
			"usedBytes": st.UsedBytes, "capacityBytes": st.CapacityBytes, "availableBytes": st.AvailableBytes,
			"inodes": st.Inodes, "inodesUsed": st.InodesUsed, "inodesFree": st.InodesFree,
		} {
			if v != nil {
				must(o.Set(name, float64(*v)))
			}
		}
		rt.freeze(o)
		return o
	})
	rt.set(ctx, "nodeDisk", func(node goja.Value) goja.Value {
		if !lc.def.uses("volume-stats") {
			panic(vm.NewTypeError(fmt.Sprintf("check %s uses ctx.nodeDisk but does not declare uses: [\"volume-stats\"]", lc.def.Name)))
		}
		name := nodeNameOf(vm, node)
		if rt.snap.nodeDisks == nil {
			rt.throwUncovered(errors.New("node disk stats are not collected yet"))
		}
		d, ok := rt.snap.nodeDisks[name]
		switch {
		case ok && d.Stale:
			rt.throwUncovered(fmt.Errorf("disk stats of node %s are out of date: its kubelet could not be asked", name))
		case !ok && !rt.snap.nodeDisksComplete:
			rt.throwUncovered(errStatsMissing)
		case !ok, d.Root == nil:
			return goja.Null()
		}
		fs := func(f *FsStats) goja.Value {
			if f == nil {
				return goja.Null()
			}
			o := vm.NewObject()
			for name, v := range map[string]*uint64{
				"usedBytes": f.UsedBytes, "capacityBytes": f.CapacityBytes, "availableBytes": f.AvailableBytes,
				"inodes": f.Inodes, "inodesUsed": f.InodesUsed, "inodesFree": f.InodesFree,
			} {
				if v != nil {
					must(o.Set(name, float64(*v)))
				}
			}
			rt.freeze(o)
			return o
		}
		o := vm.NewObject()
		must(o.Set("time", rt.newDate(d.Time)))
		must(o.Set("root", fs(d.Root)))
		must(o.Set("image", fs(d.Image)))
		rt.freeze(o)
		return o
	})
	rt.set(ctx, "containerUsage", func(pod goja.Value) goja.Value {
		if !lc.def.uses("container-usage") {
			panic(vm.NewTypeError(fmt.Sprintf("check %s uses ctx.containerUsage but does not declare uses: [\"container-usage\"]", lc.def.Name)))
		}
		key, created := podKeyOf(vm, pod)
		if rt.snap.containers == nil {
			// Not collected yet: the previous findings of the Pod are kept.
			rt.throwUncovered(errors.New("container usage is not collected yet"))
		}
		pu, ok := rt.snap.containers[key]
		switch {
		case ok && pu.Stale:
			rt.throwUncovered(fmt.Errorf("container usage of %s/%s is out of date: the metrics API could not be read, or did not list the Pod, for a while", key.Namespace, key.Pod))
		case !ok && !rt.snap.containersComplete:
			rt.throwUncovered(errors.New("container usage is not known: the metrics API could not be read"))
		case !ok, !created.IsZero() && !pu.Time.IsZero() && pu.Time.Before(created):
			// Not measured yet, or a measurement of an earlier Pod of the
			// same name.
			return goja.Null()
		}
		containers := vm.NewObject()
		for name, cu := range pu.Containers {
			c := vm.NewObject()
			must(c.Set("cpuCores", cu.CPU))
			must(c.Set("memoryBytes", float64(cu.Memory)))
			rt.freeze(c)
			must(containers.Set(name, c))
		}
		rt.freeze(containers)
		o := vm.NewObject()
		must(o.Set("time", rt.newDate(pu.Time)))
		must(o.Set("containers", containers))
		rt.freeze(o)
		return o
	})
	rt.set(ctx, "usageHistory", func(namespace, kind, name string) goja.Value {
		if !lc.def.uses("usage-history") {
			panic(vm.NewTypeError(fmt.Sprintf("check %s uses ctx.usageHistory but does not declare uses: [\"usage-history\"]", lc.def.Name)))
		}
		if rt.snap.usageHistoryFailed {
			rt.throwUncovered(errors.New("the usage history could not be read from the database"))
		}
		if rt.snap.usageHistory == nil {
			return goja.Null()
		}
		wu, ok := rt.snap.usageHistory[WorkloadKey{Namespace: namespace, Kind: kind, Name: name}]
		if !ok {
			return goja.Null()
		}
		containers := vm.NewObject()
		for cname, ch := range wu.Containers {
			c := vm.NewObject()
			must(c.Set("hours", ch.Hours))
			must(c.Set("cpuCores", ch.CPU))
			must(c.Set("cpuMaxCores", ch.CPUMax))
			must(c.Set("memoryPeakBytes", float64(ch.MemoryPeak)))
			rt.freeze(c)
			must(containers.Set(cname, c))
		}
		rt.freeze(containers)
		o := vm.NewObject()
		must(o.Set("since", rt.newDate(wu.Since)))
		must(o.Set("containers", containers))
		rt.freeze(o)
		return o
	})
	rt.set(ctx, "podSelectors", func(obj goja.Value, resource string) goja.Value {
		return rt.podSelectors(obj, resource)
	})
	rt.set(ctx, "certificates", func(data goja.Value) goja.Value {
		if data == nil || goja.IsUndefined(data) || goja.IsNull(data) {
			return rt.certArray(nil)
		}
		return rt.certArray(certs.Parse([]byte(data.String())))
	})
	rt.set(ctx, "credentials", func(secret goja.Value) goja.Value {
		if !lc.def.uses("credentials") {
			panic(vm.NewTypeError(fmt.Sprintf("check %s uses ctx.credentials but does not declare uses: [\"credentials\"]", lc.def.Name)))
		}
		key, rv := secretKeyOf(vm, secret)
		if rt.snap.credentials == nil {
			// Not read yet: the previous findings of the Secret are kept.
			rt.throwUncovered(errors.New("the data of Secrets is not read yet"))
		}
		sc, ok := rt.snap.credentials[key]
		switch {
		case ok && sc.Stale:
			rt.throwUncovered(fmt.Errorf("the credentials of Secret %s/%s are out of date: the Secrets could not be read for a while", key.Namespace, key.Name))
		case ok && rv != "" && sc.ResourceVersion != "" && rv != sc.ResourceVersion:
			// Changed (e.g. renewed) since it was read: wait for the next
			// read instead of reporting the old certificate.
			rt.throwUncovered(fmt.Errorf("the Secret %s/%s changed since its data was read", key.Namespace, key.Name))
		case !ok && !rt.snap.credentialsComplete:
			rt.throwUncovered(errors.New("the data of Secrets is not known: the Secrets could not be read"))
		}
		vals := make([]any, 0, len(sc.Credentials))
		for _, c := range sc.Credentials {
			o := vm.NewObject()
			must(o.Set("key", c.Key))
			must(o.Set("what", c.What))
			must(o.Set("certificates", rt.certArray(c.Certificates)))
			if c.Token == nil {
				must(o.Set("token", goja.Null()))
			} else {
				t := vm.NewObject()
				must(t.Set("subject", c.Token.Subject))
				must(t.Set("issuer", c.Token.Issuer))
				if c.Token.IssuedAt.IsZero() {
					must(t.Set("issuedAt", goja.Null()))
				} else {
					must(t.Set("issuedAt", rt.newDate(c.Token.IssuedAt)))
				}
				must(t.Set("notAfter", rt.newDate(c.Token.NotAfter)))
				rt.freeze(t)
				must(o.Set("token", t))
			}
			rt.freeze(o)
			vals = append(vals, o)
		}
		a := vm.NewArray(vals...)
		rt.freeze(a)
		return a
	})
	rt.set(ctx, "log", rt.log)
	rt.freeze(ctx)
	return ctx
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func (rt *jsRuntime) resource(lc *loadedCheck, resource string) schema.GroupResource {
	gr, err := ParseResource(resource)
	if err != nil {
		panic(rt.vm.NewTypeError(err.Error()))
	}
	if !lc.def.canRead(gr) {
		panic(rt.vm.NewTypeError(fmt.Sprintf("check %s may not read %s: add it to reads", lc.def.Name, resource)))
	}
	return gr
}

// mustCover throws if the objects of a type in a namespace (all: in all
// namespaces) are not known, and marks the call as uncovered.
func (rt *jsRuntime) mustCover(gr schema.GroupResource, namespace string, all bool) {
	if err := rt.snap.covers(gr, namespace, all); err != nil {
		rt.throwUncovered(err)
	}
}

// mustNotBePending throws if the objects of a type are not known yet, and
// marks the call as uncovered: "no objects" would be the wrong answer.
func (rt *jsRuntime) mustNotBePending(gr schema.GroupResource) {
	if err := rt.snap.pendingErr(gr); err != nil {
		// If the check catches it and returns normally, its findings are
		// kept like after ctx.has of a pending type.
		rt.pendingHas = err
		rt.throwUncovered(err)
	}
}

// errStatsMissing: ctx.volumeStats and ctx.nodeDisk of an object on a
// node whose kubelet could not be asked. One text, so that the checks
// which need the stats are named in one note.
var errStatsMissing = errors.New("the kubelet of some node could not be asked for volume and disk stats")

// throwUncovered throws err as a TypeError and remembers it (see uncovered
// and uncoveredErr).
func (rt *jsRuntime) throwUncovered(err error) {
	e := rt.vm.NewTypeError(err.Error())
	rt.uncovered, rt.uncoveredErr = e, err
	panic(e)
}

// isUncovered reports whether the call ended with the error of
// throwUncovered.
func (rt *jsRuntime) isUncovered(err error) bool {
	var ex *goja.Exception
	return rt.uncovered != nil && errors.As(err, &ex) && ex.Value() != nil && ex.Value().SameAs(rt.uncovered)
}

// readable resolves a resource name and makes sure its objects are known.
// A type which is not watched must not look like a type without objects.
func (rt *jsRuntime) readable(lc *loadedCheck, resource string) schema.GroupResource {
	gr := rt.resource(lc, resource)
	rt.mustNotBePending(gr)
	if !rt.snap.Available(gr) {
		panic(rt.vm.NewTypeError(fmt.Sprintf(
			"resource %s is not available (not served by the cluster, forbidden, or not synced yet); use ctx.has() for optional types", resource)))
	}
	return gr
}

func (rt *jsRuntime) listOptions(v goja.Value) listOptions {
	var o listOptions
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return o
	}
	obj := v.ToObject(rt.vm)
	if ns := obj.Get("namespace"); ns != nil && !goja.IsUndefined(ns) && !goja.IsNull(ns) {
		o.namespace, o.hasNamespace = ns.String(), true
	}
	if l := obj.Get("labels"); l != nil && !goja.IsUndefined(l) && !goja.IsNull(l) {
		lo := l.ToObject(rt.vm)
		o.labels = map[string]string{}
		for _, k := range lo.Keys() {
			o.labels[k] = lo.Get(k).String()
		}
	}
	if owner := obj.Get("owner"); owner != nil && !goja.IsUndefined(owner) && !goja.IsNull(owner) {
		o.owner = uidOf(rt.vm, owner)
		if s, ok := owner.Export().(string); !ok || s == "" {
			if md := owner.ToObject(rt.vm).Get("metadata"); md != nil && !goja.IsUndefined(md) {
				if ns := md.ToObject(rt.vm).Get("namespace"); ns != nil && !goja.IsUndefined(ns) && !goja.IsNull(ns) {
					o.ownerNamespace = ns.String()
				}
			}
		}
	}
	return o
}

// volumeKeyOf accepts a PersistentVolumeClaim object.
func volumeKeyOf(vm *goja.Runtime, v goja.Value) VolumeKey {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		panic(vm.NewTypeError("volumeStats: expected a PersistentVolumeClaim"))
	}
	md := v.ToObject(vm).Get("metadata")
	if md == nil || goja.IsUndefined(md) || goja.IsNull(md) {
		panic(vm.NewTypeError("volumeStats: expected a PersistentVolumeClaim"))
	}
	m := md.ToObject(vm)
	str := func(name string) string {
		if x := m.Get(name); x != nil && !goja.IsUndefined(x) && !goja.IsNull(x) {
			return x.String()
		}
		return ""
	}
	key := VolumeKey{Namespace: str("namespace"), PVC: str("name")}
	if key.Namespace == "" || key.PVC == "" {
		panic(vm.NewTypeError("volumeStats: expected a PersistentVolumeClaim with metadata.namespace and metadata.name"))
	}
	return key
}

// workloadKinds are the apiVersion and kind of the resources podSelectors
// knows; the object of a check need not have them.
var workloadKinds = map[string][2]string{
	"pods":                   {"v1", "Pod"},
	"replicationcontrollers": {"v1", "ReplicationController"},
	"deployments":            {"apps/v1", "Deployment"},
	"statefulsets":           {"apps/v1", "StatefulSet"},
	"daemonsets":             {"apps/v1", "DaemonSet"},
	"replicasets":            {"apps/v1", "ReplicaSet"},
	"jobs":                   {"batch/v1", "Job"},
	"cronjobs":               {"batch/v1", "CronJob"},
	"rollouts":               {"argoproj.io/v1alpha1", "Rollout"},
}

// podSelectors returns the pod template of a Pod, a built-in workload or
// an Argo Rollout with the selectors of its pod affinity, anti-affinity
// and topology spread constraints, and the namespaces they select (see
// package podselector of kubenorm), or null.
func (rt *jsRuntime) podSelectors(obj goja.Value, resource string) goja.Value {
	kind, ok := workloadKinds[resource]
	if !ok || obj == nil || goja.IsUndefined(obj) || goja.IsNull(obj) {
		return goja.Null()
	}
	var exported map[string]any
	switch e := obj.Export().(type) {
	case *roObject: // an object of the cluster, see wrap
		exported = e.m
	case map[string]any: // an object the check built
		exported = e
	default:
		return goja.Null()
	}
	m := make(map[string]any, len(exported)+2)
	for k, v := range exported {
		m[k] = v
	}
	m["apiVersion"], m["kind"] = kind[0], kind[1]
	t, ok := podselector.TemplateOf(m)
	if !ok {
		return goja.Null()
	}
	vm := rt.vm
	podLabels := vm.NewObject()
	for k, v := range t.Labels {
		must(podLabels.Set(k, v))
	}
	rt.freeze(podLabels)
	selectors := make([]any, 0)
	for _, s := range podselector.AllSelectorsOf(t.Spec, joinPath(t.Path, "spec"), t.Namespace) {
		ls, ok := rt.plainValue(s.LabelSelector)
		if !ok {
			continue
		}
		nsSelector := goja.Null()
		if s.NamespaceLabelSelector != nil {
			if nsSelector, ok = rt.plainValue(s.NamespaceLabelSelector); !ok {
				continue
			}
		}
		namespaces := make([]any, 0, len(s.Namespaces))
		for _, n := range s.Namespaces {
			namespaces = append(namespaces, n)
		}
		nsArray := vm.NewArray(namespaces...)
		rt.freeze(nsArray)
		o := vm.NewObject()
		must(o.Set("path", s.Path))
		must(o.Set("labelSelector", ls))
		must(o.Set("selector", s.Selector.String()))
		must(o.Set("namespaces", nsArray))
		must(o.Set("namespaceSelector", nsSelector))
		must(o.Set("ownNamespaceOnly", s.OwnNamespaceOnly(t.Namespace)))
		rt.freeze(o)
		selectors = append(selectors, o)
	}
	sets := make([]any, 0, 1+len(t.ExtraLabels))
	for _, set := range t.LabelSets() {
		l := vm.NewObject()
		for k, v := range set {
			must(l.Set(k, v))
		}
		rt.freeze(l)
		sets = append(sets, l)
	}
	setArray := vm.NewArray(sets...)
	rt.freeze(setArray)
	selArray := vm.NewArray(selectors...)
	rt.freeze(selArray)
	o := vm.NewObject()
	must(o.Set("path", t.Path))
	must(o.Set("labels", podLabels))
	must(o.Set("labelSets", setArray))
	must(o.Set("selectors", selArray))
	rt.freeze(o)
	return o
}

// plainValue converts v to a plain JS value via JSON (e.g. a
// metav1.LabelSelector to {matchLabels, matchExpressions}).
func (rt *jsRuntime) plainValue(v any) (goja.Value, bool) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	var plain any
	if err := json.Unmarshal(data, &plain); err != nil {
		return nil, false
	}
	return rt.vm.ToValue(plain), true
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// certArray converts certificates for a check: a frozen array of frozen
// objects.
func (rt *jsRuntime) certArray(list []certs.Cert) goja.Value {
	vm := rt.vm
	vals := make([]any, 0, len(list))
	for _, c := range list {
		o := vm.NewObject()
		must(o.Set("subject", c.Subject))
		must(o.Set("issuer", c.Issuer))
		must(o.Set("notBefore", rt.newDate(c.NotBefore)))
		must(o.Set("notAfter", rt.newDate(c.NotAfter)))
		must(o.Set("isCA", c.IsCA))
		must(o.Set("publiclyTrusted", c.PubliclyTrusted))
		names := make([]any, 0, len(c.DNSNames))
		for _, n := range c.DNSNames {
			names = append(names, n)
		}
		dns := vm.NewArray(names...)
		rt.freeze(dns)
		must(o.Set("dnsNames", dns))
		rt.freeze(o)
		vals = append(vals, o)
	}
	a := vm.NewArray(vals...)
	rt.freeze(a)
	return a
}

// secretKeyOf accepts a Secret object; rv is its resourceVersion.
func secretKeyOf(vm *goja.Runtime, v goja.Value) (key SecretKey, rv string) {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		panic(vm.NewTypeError("credentials: expected a Secret"))
	}
	md := v.ToObject(vm).Get("metadata")
	if md == nil || goja.IsUndefined(md) || goja.IsNull(md) {
		panic(vm.NewTypeError("credentials: expected a Secret"))
	}
	m := md.ToObject(vm)
	str := func(name string) string {
		if x := m.Get(name); x != nil && !goja.IsUndefined(x) && !goja.IsNull(x) {
			return x.String()
		}
		return ""
	}
	key = SecretKey{Namespace: str("namespace"), Name: str("name")}
	if key.Namespace == "" || key.Name == "" {
		panic(vm.NewTypeError("credentials: expected a Secret with metadata.namespace and metadata.name"))
	}
	return key, str("resourceVersion")
}

// nodeNameOf accepts a Node object.
func nodeNameOf(vm *goja.Runtime, v goja.Value) string {
	if v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
		if md := v.ToObject(vm).Get("metadata"); md != nil && !goja.IsUndefined(md) && !goja.IsNull(md) {
			if n := md.ToObject(vm).Get("name"); n != nil && !goja.IsUndefined(n) && !goja.IsNull(n) && n.String() != "" {
				return n.String()
			}
		}
	}
	panic(vm.NewTypeError("nodeDisk: expected a Node with metadata.name"))
}

// podKeyOf accepts a Pod object; created is its creationTimestamp (zero if
// not set).
func podKeyOf(vm *goja.Runtime, v goja.Value) (key PodKey, created time.Time) {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		panic(vm.NewTypeError("containerUsage: expected a Pod"))
	}
	md := v.ToObject(vm).Get("metadata")
	if md == nil || goja.IsUndefined(md) || goja.IsNull(md) {
		panic(vm.NewTypeError("containerUsage: expected a Pod"))
	}
	m := md.ToObject(vm)
	str := func(name string) string {
		if x := m.Get(name); x != nil && !goja.IsUndefined(x) && !goja.IsNull(x) {
			return x.String()
		}
		return ""
	}
	key = PodKey{Namespace: str("namespace"), Pod: str("name")}
	if key.Namespace == "" || key.Pod == "" {
		panic(vm.NewTypeError("containerUsage: expected a Pod with metadata.namespace and metadata.name"))
	}
	created, _ = time.Parse(time.RFC3339, str("creationTimestamp"))
	return key, created
}

// uidOf accepts an object (its metadata.uid) or a UID string.
func uidOf(vm *goja.Runtime, v goja.Value) string {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		panic(vm.NewTypeError("expected an object or a uid"))
	}
	if s, ok := v.Export().(string); ok {
		return s
	}
	md := v.ToObject(vm).Get("metadata")
	if md == nil || goja.IsUndefined(md) {
		panic(vm.NewTypeError("expected an object with metadata.uid"))
	}
	uid := md.ToObject(vm).Get("uid")
	if uid == nil || goja.IsUndefined(uid) {
		panic(vm.NewTypeError("expected an object with metadata.uid"))
	}
	return uid.String()
}

func (rt *jsRuntime) run(t task) taskResult {
	var res taskResult
	// The time limit of a call is CPU time of this thread: the goroutine
	// stays on it for all calls of the task.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if clock, ok := rt.threadClock(); ok {
		rt.cpu = clock
	} else {
		rt.cpu = nil
	}
	vm := rt.vm
	obj := wrap(vm, t.item.Obj.Object)
	resource := vm.NewObject()
	rt.set(resource, "group", t.item.GVR.Group)
	rt.set(resource, "version", t.item.GVR.Version)
	rt.set(resource, "resource", t.item.GVR.Resource)
	rt.freeze(resource)
	for _, d := range t.defs {
		lc := rt.byName[d.Name]
		rt.uncovered, rt.uncoveredErr, rt.pendingHas = nil, nil, nil
		findings, err := rt.call(lc, obj, resource, t.item)
		res.calls++
		failure := Failure{Check: d.Name, UID: string(t.item.Obj.GetUID()), Object: t.item.Obj.GetNamespace() + "/" + t.item.Obj.GetName()}
		if err != nil {
			failure.Err, failure.Uncovered = err, rt.isUncovered(err)
			if failure.Uncovered {
				failure.Err = rt.uncoveredErr
			}
			res.failures = append(res.failures, failure)
			continue
		}
		res.findings = append(res.findings, findings...)
		if rt.pendingHas != nil {
			// Its findings are what it could check; the uncovered failure
			// keeps those it could not.
			failure.Err, failure.Uncovered = rt.pendingHas, true
			res.failures = append(res.failures, failure)
		}
	}
	return res
}

func (rt *jsRuntime) call(lc *loadedCheck, obj goja.Value, resource *goja.Object, item Item) (findings []Finding, err error) {
	if rt.broken != nil {
		return nil, rt.broken
	}
	rt.current = lc
	rt.rand = 0x9E3779B97F4A7C15
	// The limit is CPU time of the call: a process which waits for a CPU
	// (a busy node, a small CPU request) must not fail its checks. The
	// wall-clock limit ends a call which gets almost no CPU. Without a CPU
	// clock (not Linux, or it cannot be read) the limit is wall-clock time.
	var cpuStart time.Duration
	cpuOK := rt.cpu != nil
	if cpuOK {
		cpuStart, cpuOK = rt.cpu()
	}
	readCPU := rt.cpu
	start := time.Now()
	limit, wallLimit := rt.opts.Timeout, rt.opts.Timeout*wallFactor
	// A timer which fires just after the call ended must not interrupt the
	// next call: done is checked under the lock.
	var mu sync.Mutex
	done := false
	var timer *time.Timer
	var watch func()
	watch = func() {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return
		}
		wall := time.Since(start)
		used := wall
		if cpuOK {
			if c, ok := readCPU(); ok {
				used = c - cpuStart
			} else {
				cpuOK = false
			}
		}
		if !cpuOK {
			wallLimit = limit
		}
		if used < limit && wall < wallLimit {
			next := min(limit-used, wallLimit-wall)
			timer = time.AfterFunc(max(next, time.Millisecond), watch)
			return
		}
		rt.vm.Interrupt(&timeoutError{limit: limit, wallLimit: wallLimit, cpu: used, wall: wall, cpuKnown: cpuOK})
	}
	mu.Lock()
	timer = time.AfterFunc(limit, watch)
	mu.Unlock()
	defer func() {
		mu.Lock()
		done = true
		timer.Stop()
		mu.Unlock()
		rt.vm.ClearInterrupt()
		rt.current = nil
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	v, err := lc.fn(goja.Undefined(), obj, rt.callContext(lc, resource))
	if err != nil {
		var ie *goja.InterruptedError
		if errors.As(err, &ie) {
			if te, ok := ie.Value().(*timeoutError); ok {
				te.stack = formatStack(ie.Stack())
				rt.opts.Log.Warn("check call stopped", "check", lc.def.Name,
					"object", item.Obj.GetNamespace()+"/"+item.Obj.GetName(),
					"cpu", round(te.cpu), "wall", round(te.wall), "cpuKnown", te.cpuKnown, "err", te)
				return nil, te
			}
		}
		return nil, err
	}
	return toFindings(lc.def, item, v)
}

// detailValue formats a value of details: objects and arrays as JSON (an
// error for cycles), other values with fmt.
func detailValue(v any) (string, error) {
	switch t := v.(type) {
	case string:
		return t, nil
	case map[string]any, []any, *roObject, *roArray:
		b, err := json.Marshal(v)
		return string(b), err
	}
	return fmt.Sprint(v), nil
}

func toFindings(d *Definition, item Item, v goja.Value) ([]Finding, error) {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil, nil
	}
	exported, ok := unwrap(v.Export()).([]any)
	if !ok {
		return nil, fmt.Errorf("check returned %s, want an array of findings", v.ExportType())
	}
	if len(exported) > maxFindingsPerCall {
		return nil, fmt.Errorf("check returned %d findings, the limit is %d", len(exported), maxFindingsPerCall)
	}
	keys := map[string]struct{}{}
	findings := make([]Finding, 0, len(exported))
	for i, e := range exported {
		m, ok := unwrap(e).(map[string]any)
		if !ok {
			return nil, fmt.Errorf("finding %d is %T, want an object", i, e)
		}
		f := newFinding(d, item)
		var err error
		if f.Message, err = stringField(m, "message"); err != nil {
			return nil, fmt.Errorf("finding %d: %w", i, err)
		}
		if f.Message == "" {
			return nil, fmt.Errorf("finding %d: message is empty", i)
		}
		if f.Key, err = stringField(m, "key"); err != nil {
			return nil, fmt.Errorf("finding %d: %w", i, err)
		}
		if f.Condition, err = stringField(m, "condition"); err != nil {
			return nil, fmt.Errorf("finding %d: %w", i, err)
		}
		if f.Container, err = stringField(m, "container"); err != nil {
			return nil, fmt.Errorf("finding %d: %w", i, err)
		}
		if f.Group, err = stringField(m, "group"); err != nil {
			return nil, fmt.Errorf("finding %d: %w", i, err)
		}
		f.Group = oneLine(f.Group, maxGroupLen)
		if sev, err := stringField(m, "severity"); err != nil {
			return nil, fmt.Errorf("finding %d: %w", i, err)
		} else if sev != "" {
			if !validSeverity(sev) {
				return nil, fmt.Errorf("finding %d: severity must be critical, warning or info", i)
			}
			if d.LegacyCategory != "hygiene" { // a hygiene check never alerts
				f.Severity = sev
			}
		}
		if s, ok := m["since"]; ok && s != nil {
			if f.Since, err = toTime(s); err != nil {
				return nil, fmt.Errorf("finding %d: since: %w", i, err)
			}
		}
		if dm, ok := m["details"]; ok && dm != nil {
			mm, ok := unwrap(dm).(map[string]any)
			if !ok {
				return nil, fmt.Errorf("finding %d: details must be an object", i)
			}
			f.Details = make(map[string]string, len(mm))
			for k, v := range mm {
				if v == nil {
					continue
				}
				if f.Details[k], err = detailValue(v); err != nil {
					return nil, fmt.Errorf("finding %d: details.%s: %w", i, k, err)
				}
			}
		}
		if _, dup := keys[f.Key]; dup {
			return nil, fmt.Errorf("two findings with key %q: set a distinct key per finding", f.Key)
		}
		keys[f.Key] = struct{}{}
		findings = append(findings, f)
	}
	return findings, nil
}

func newFinding(d *Definition, item Item) Finding {
	return Finding{
		Check: d.Name, Severity: d.Severity,
		GVR: item.GVR, Kind: item.Obj.GetKind(), Namespace: item.Obj.GetNamespace(), Name: item.Obj.GetName(),
		UID: string(item.Obj.GetUID()), For: d.For,
	}
}

// errorFindings returns one check-error finding per failing check, not one
// per object: a check which fails for many objects (e.g. a type in reads is
// forbidden) is one problem. The finding belongs to no object, so it stays
// the same finding while the failing objects change.
func errorFindings(defs []*Definition, failures []Failure) []Finding {
	byCheck := map[string][]Failure{}
	for _, f := range failures {
		if f.Uncovered {
			continue
		}
		byCheck[f.Check] = append(byCheck[f.Check], f)
	}
	var findings []Finding
	for _, d := range defs {
		fs := byCheck[d.Name]
		if len(fs) == 0 {
			continue
		}
		msg := fmt.Sprintf("check %s failed for %s: %v", d.Name, fs[0].Object, fs[0].Err)
		if len(fs) > 1 {
			msg = fmt.Sprintf("check %s failed for %d objects, e.g. %s: %v", d.Name, len(fs), fs[0].Object, fs[0].Err)
		}
		findings = append(findings, Finding{
			Check: ErrorCheck, Severity: SeverityWarning,
			Key: d.Name, Message: msg,
		})
	}
	return findings
}

func stringField(m map[string]any, key string) (string, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string, got %T", key, v)
	}
	return s, nil
}

// toTime accepts a Date, an RFC3339 string or Unix milliseconds.
func toTime(v any) (time.Time, error) {
	switch t := v.(type) {
	case time.Time:
		return t, nil
	case string:
		if t == "" {
			return time.Time{}, nil
		}
		return time.Parse(time.RFC3339, t)
	case int64:
		return time.UnixMilli(t), nil
	case float64:
		return time.UnixMilli(int64(t)), nil
	}
	return time.Time{}, fmt.Errorf("want a Date, an RFC3339 string or Unix milliseconds, got %T", v)
}
