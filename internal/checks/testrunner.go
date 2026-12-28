package checks

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/yaml"

	"github.com/guettli/konmon/internal/watch"

	"github.com/guettli/konmon/internal/certs"
)

// TestFile is a *.test.yaml file: test cases for one check, run without a
// cluster by `konmon checks test`.
type TestFile struct {
	Check string     `json:"check"`
	Cases []TestCase `json:"cases"`
}

// TestCase runs the check on one object.
type TestCase struct {
	Name string `json:"name"`
	// Resource of the object: "pods", "deployments.apps", ...
	Resource string `json:"resource"`
	// Version defaults to v1.
	Version string `json:"version"`
	// Now defaults to 2026-01-01T00:00:00Z.
	Now     *time.Time     `json:"now"`
	Params  map[string]any `json:"params"`
	Object  map[string]any `json:"object"`
	Related []relatedCase  `json:"related"`
	// Available lists further resource types which exist but have no
	// objects.
	Available []string `json:"available"`
	History   []struct {
		UID                string    `json:"uid"`
		ObservedAt         time.Time `json:"observedAt"`
		Change             string    `json:"change"`
		Type               string    `json:"type"`
		Status             string    `json:"status"`
		Reason             string    `json:"reason"`
		Message            string    `json:"message"`
		LastTransitionTime string    `json:"lastTransitionTime"`
	} `json:"history"`
	// VolumeStats is what ctx.volumeStats returns; namespace and pvc
	// default to those of the object. Without it, the stats are not
	// collected yet (ctx.volumeStats throws); use [] for "not mounted".
	// VolumeStatsIncomplete: some kubelet could not be asked.
	VolumeStatsIncomplete bool `json:"volumeStatsIncomplete"`
	VolumeStats           []struct {
		Namespace      string    `json:"namespace"`
		PVC            string    `json:"pvc"`
		Node           string    `json:"node"`
		Pod            string    `json:"pod"`
		Volume         string    `json:"volume"`
		Time           time.Time `json:"time"`
		UsedBytes      *uint64   `json:"usedBytes"`
		CapacityBytes  *uint64   `json:"capacityBytes"`
		AvailableBytes *uint64   `json:"availableBytes"`
		Inodes         *uint64   `json:"inodes"`
		InodesUsed     *uint64   `json:"inodesUsed"`
		InodesFree     *uint64   `json:"inodesFree"`
		Stale          bool      `json:"stale"`
		// GrowthBytesPerDay, GrowthSince and FullAt: the trend.
		GrowthBytesPerDay *float64  `json:"growthBytesPerDay"`
		GrowthSince       time.Time `json:"growthSince"`
		FullAt            time.Time `json:"fullAt"`
	} `json:"volumeStats"`
	// SecretData is the data of the object (a Secret), as plain text:
	// konmon finds the credentials in it like in the cluster, and
	// ctx.credentials returns them. Without it, the Secrets are not read
	// yet (ctx.credentials throws); use {} for "no credentials".
	// CredentialsIncomplete: the Secrets could not be read.
	// CredentialsStale: the credentials are out of date.
	SecretData map[string]string `json:"secretData"`
	// SecretDataResourceVersion: the resourceVersion of the Secret when
	// its data was read (default: the same as the object's).
	SecretDataResourceVersion string `json:"secretDataResourceVersion"`
	CredentialsIncomplete     bool   `json:"credentialsIncomplete"`
	CredentialsStale          bool   `json:"credentialsStale"`
	// ServerVersions: what ctx.serverVersions returns (e.g. ["v1.36.1"]);
	// without it, it throws.
	ServerVersions []string `json:"serverVersions"`
	// NodeReboots: what ctx.nodeReboots returns, by Node name; without it,
	// null.
	NodeReboots map[string][]time.Time `json:"nodeReboots"`
	// NodeRebootsFailed: they could not be read (ctx.nodeReboots throws).
	NodeRebootsFailed bool `json:"nodeRebootsFailed"`
	// SkippedNamespaces are not looked into (--namespace,
	// --exclude-namespace), see ctx.coversNamespace.
	SkippedNamespaces []string `json:"skippedNamespaces"`
	// APIServerReadyz: what ctx.apiserverReadyz returns (time: now);
	// without it, it throws.
	APIServerReadyz *APIServerReadyz `json:"apiserverReadyz"`
	// NodeDisk is what ctx.nodeDisk returns for the object (a Node).
	// Without it, the stats are not collected yet (ctx.nodeDisk throws);
	// use {} for "no stats". NodeDiskIncomplete: some kubelet could not be
	// asked; NodeDiskStale: out of date.
	NodeDisk *struct {
		Root  *FsStatsCase `json:"root"`
		Image *FsStatsCase `json:"image"`
	} `json:"nodeDisk"`
	NodeDiskIncomplete bool `json:"nodeDiskIncomplete"`
	NodeDiskStale      bool `json:"nodeDiskStale"`
	// ContainerUsage is what ctx.containerUsage returns for the object
	// (a Pod): the use of its containers by name. Without it, the usage is
	// not collected yet (ctx.containerUsage throws); use {} for "not
	// measured". ContainerUsageIncomplete: the metrics API could not be
	// read. ContainerUsageStale: the usage is out of date.
	// ContainerUsageTime: the time of the measurement (default: now).
	ContainerUsage map[string]struct {
		CPUCores    float64 `json:"cpuCores"`
		MemoryBytes int64   `json:"memoryBytes"`
	} `json:"containerUsage"`
	ContainerUsageIncomplete bool      `json:"containerUsageIncomplete"`
	ContainerUsageStale      bool      `json:"containerUsageStale"`
	ContainerUsageTime       time.Time `json:"containerUsageTime"`
	// UsageHistory is what ctx.usageHistory returns, by
	// "namespace/Kind/name"; without it, null. UsageHistoryFailed: it
	// could not be read (ctx.usageHistory throws).
	UsageHistory map[string]struct {
		Since      time.Time `json:"since"`
		Containers map[string]struct {
			Hours           int     `json:"hours"`
			CPUCores        float64 `json:"cpuCores"`
			CPUMaxCores     float64 `json:"cpuMaxCores"`
			MemoryPeakBytes int64   `json:"memoryPeakBytes"`
		} `json:"containers"`
	} `json:"usageHistory"`
	UsageHistoryFailed bool `json:"usageHistoryFailed"`
	// Expect lists the findings; only the given fields are compared.
	Expect []map[string]any `json:"expect"`
	// ExpectError is a substring of the error, if the check should fail.
	ExpectError string `json:"expectError"`
}

// relatedCase is a further object of a TestCase.
type relatedCase struct {
	Resource string         `json:"resource"`
	Version  string         `json:"version"`
	Object   map[string]any `json:"object"`
	// SecretData of a related Secret, like secretData of the object;
	// read at the Secret's current resourceVersion.
	SecretData map[string]string `json:"secretData"`
	// ContainerUsage of a related Pod, like containerUsage of the
	// object (needs containerUsage on the case, {} will do).
	ContainerUsage map[string]struct {
		CPUCores    float64 `json:"cpuCores"`
		MemoryBytes int64   `json:"memoryBytes"`
	} `json:"containerUsage"`
}

// ParseTestFile parses a *.test.yaml file.
func ParseTestFile(data []byte) (*TestFile, error) {
	var tf TestFile
	if err := yaml.UnmarshalStrict(data, &tf); err != nil {
		return nil, err
	}
	if tf.Check == "" {
		return nil, errors.New("check is missing")
	}
	return &tf, nil
}

// TestResult is the outcome of one case.
type TestResult struct {
	Check string
	Case  string
	Err   error
}

// DefaultTestNow is the clock of a test case without now.
var DefaultTestNow = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// Tested reports whether RunTests applies to a test file: its check is not
// turned off by a flag and, for a test of a core check, not replaced by a
// user check. A check which is off by default is tested all the same: its
// tests must pass before someone enables it. A user test of a check which
// does not exist runs (and fails).
func (e *Engine) Tested(tf *TestFile, core bool) bool {
	for _, d := range e.all {
		if d.Name == tf.Check {
			return (!core || d.Core) && !e.flagOff[tf.Check]
		}
	}
	return !core
}

// Untested lists what the tests of the core checks leave out: a core check
// without a test file, and parameters which no case sets to a value other
// than the default (a parameter read
// under a wrong name or unit would pass). Like a doc, they are required of
// core checks only. A check turned off by a flag or replaced by a user check
// is left out. A core test file for a check which does not exist (a typo in
// check:) is reported too.
func (e *Engine) Untested(core *Files) []string {
	defaults := map[string]map[string]any{}
	for _, d := range e.all {
		defaults[d.Name] = d.defaults
	}
	// The params set by the cases, by check. A value equal to the default
	// shows nothing.
	set := map[string]map[string]bool{}
	paths := map[string]string{}
	for _, p := range core.TestPaths() {
		tf := core.Tests[p]
		if set[tf.Check] == nil {
			set[tf.Check] = map[string]bool{}
		}
		paths[tf.Check] = p
		for _, tc := range tf.Cases {
			for name, v := range tc.Params {
				if !sameJSON(v, defaults[tf.Check][name]) {
					set[tf.Check][name] = true
				}
			}
		}
	}
	var problems []string
	for _, p := range core.TestPaths() {
		name := core.Tests[p].Check
		if !slices.ContainsFunc(e.all, func(d *Definition) bool { return d.Name == name }) {
			problems = append(problems, fmt.Sprintf("%s: no check named %q", p, name))
		}
	}
	for _, d := range e.all {
		if !d.Core || e.flagOff[d.Name] {
			continue
		}
		p, ok := paths[d.Name]
		if !ok {
			problems = append(problems, fmt.Sprintf("%s: a core check needs test cases: %s",
				d.Path, strings.TrimSuffix(d.Path, path.Ext(d.Path))+".test.yaml"))
			continue
		}
		var missing []string
		for name := range d.defaults {
			if !set[d.Name][name] {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			slices.Sort(missing)
			what := "parameter " + missing[0] + " to a value other than its default: add a case which shows its effect"
			if len(missing) > 1 {
				what = "parameters " + strings.Join(missing, ", ") + " to values other than their defaults: add a case which shows the effect of each"
			}
			problems = append(problems, fmt.Sprintf("%s: no case sets the %s", p, what))
		}
	}
	return problems
}

// sameJSON compares values by their JSON: a number from YAML and one from
// the check are equal.
func sameJSON(a, b any) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(ja) == string(jb)
}

// RunTests runs the cases of a test file against the check of that name.
func (e *Engine) RunTests(tf *TestFile) []TestResult {
	var def *Definition
	for _, d := range e.all {
		if d.Name == tf.Check {
			def = d
		}
	}
	results := make([]TestResult, 0, len(tf.Cases))
	for i := range tf.Cases {
		tc := &tf.Cases[i]
		name := tc.Name
		if name == "" {
			name = fmt.Sprintf("case %d", i+1)
		}
		var err error
		if def == nil {
			err = fmt.Errorf("no check named %q", tf.Check)
		} else {
			err = e.runCase(def, tc)
		}
		results = append(results, TestResult{Check: tf.Check, Case: name, Err: err})
	}
	return results
}

type testHistory map[string][]HistoryEntry

func (h testHistory) Conditions(uid string) []HistoryEntry { return h[uid] }

func (e *Engine) runCase(def *Definition, tc *TestCase) error {
	// Test cases start from the defaults of the source, not from
	// --check-param or the config file: the tests must not depend on them.
	d := *def
	d.Params = maps.Clone(def.defaults)
	for k, v := range tc.Params {
		if _, ok := d.Params[k]; !ok {
			return fmt.Errorf("check %s has no param %q", d.Name, k)
		}
		d.Params[k] = v
	}
	item, err := testItem(tc.Resource, tc.Version, tc.Object)
	if err != nil {
		return fmt.Errorf("object: %w", err)
	}
	items := []Item{item}
	available := []schema.GroupVersionResource{item.GVR}
	related := make([]Item, 0, len(tc.Related)) // NewSnapshot sorts items
	for i, r := range tc.Related {
		it, err := testItem(r.Resource, r.Version, r.Object)
		if err != nil {
			return fmt.Errorf("related %d: %w", i, err)
		}
		if r.SecretData != nil && (it.GVR.Group != "" || it.GVR.Resource != "secrets") {
			return fmt.Errorf("related %d: secretData on a %s, not a Secret", i, it.GVR.Resource)
		}
		items = append(items, it)
		related = append(related, it)
		available = append(available, it.GVR)
	}
	for _, r := range tc.Available {
		gr, err := ParseResource(r)
		if err != nil {
			return fmt.Errorf("available: %w", err)
		}
		available = append(available, gr.WithVersion("v1"))
	}
	hist := testHistory{}
	for _, h := range tc.History {
		uid := h.UID
		if uid == "" {
			uid = string(item.Obj.GetUID())
		}
		hist[uid] = append(hist[uid], HistoryEntry{
			ObservedAt: h.ObservedAt, Change: h.Change, Type: h.Type, Status: h.Status,
			Reason: h.Reason, Message: h.Message, LastTransitionTime: h.LastTransitionTime,
		})
	}
	now := DefaultTestNow
	if tc.Now != nil {
		now = *tc.Now
	}

	rt, err := newRuntime([]*Definition{&d}, e.opts)
	if err != nil {
		return err
	}
	snap := NewSnapshot(items, available)
	snap.SetServerVersions(tc.ServerVersions)
	if tc.NodeReboots != nil {
		snap.SetNodeReboots(tc.NodeReboots)
	}
	if tc.APIServerReadyz != nil {
		r := *tc.APIServerReadyz
		r.Time = now
		snap.SetAPIServerReadyz(&r)
	}
	if len(tc.SkippedNamespaces) > 0 {
		snap.SetSkippedNamespaces(func(ns string) bool { return slices.Contains(tc.SkippedNamespaces, ns) })
	}
	if tc.NodeRebootsFailed {
		snap.SetNodeRebootsFailed()
	}
	volumes := map[VolumeKey]VolumeStats{}
	for _, v := range tc.VolumeStats {
		key := VolumeKey{Namespace: v.Namespace, PVC: v.PVC}
		if key.Namespace == "" {
			key.Namespace = item.Obj.GetNamespace()
		}
		if key.PVC == "" {
			key.PVC = item.Obj.GetName()
		}
		t := v.Time
		if t.IsZero() {
			t = now
		}
		volumes[key] = VolumeStats{
			Node: v.Node, Pod: v.Pod, Volume: v.Volume, Time: t,
			UsedBytes: v.UsedBytes, CapacityBytes: v.CapacityBytes, AvailableBytes: v.AvailableBytes,
			Inodes: v.Inodes, InodesUsed: v.InodesUsed, InodesFree: v.InodesFree, Stale: v.Stale,
		}
		if v.GrowthBytesPerDay != nil {
			st := volumes[key]
			st.Trend = &VolumeTrend{BytesPerDay: *v.GrowthBytesPerDay, Since: v.GrowthSince, FullAt: v.FullAt}
			volumes[key] = st
		}
	}
	if tc.VolumeStats != nil {
		snap.SetVolumeStats(volumes, !tc.VolumeStatsIncomplete)
	}
	if tc.ContainerUsage != nil {
		usage := map[PodKey]PodUsage{}
		if len(tc.ContainerUsage) > 0 {
			t := tc.ContainerUsageTime
			if t.IsZero() {
				t = now
			}
			pu := PodUsage{
				Namespace: item.Obj.GetNamespace(), Pod: item.Obj.GetName(), Time: t,
				Containers: map[string]ContainerUsage{}, Stale: tc.ContainerUsageStale,
			}
			for name, c := range tc.ContainerUsage {
				pu.Containers[name] = ContainerUsage{CPU: c.CPUCores, Memory: c.MemoryBytes}
			}
			usage[PodKey{Namespace: pu.Namespace, Pod: pu.Pod}] = pu
		}
		for i, r := range tc.Related {
			if r.ContainerUsage == nil {
				continue
			}
			obj := related[i].Obj
			pu := PodUsage{Namespace: obj.GetNamespace(), Pod: obj.GetName(), Time: now, Containers: map[string]ContainerUsage{}}
			for name, c := range r.ContainerUsage {
				pu.Containers[name] = ContainerUsage{CPU: c.CPUCores, Memory: c.MemoryBytes}
			}
			usage[PodKey{Namespace: pu.Namespace, Pod: pu.Pod}] = pu
		}
		snap.SetContainerUsage(usage, !tc.ContainerUsageIncomplete)
	} else if slices.ContainsFunc(tc.Related, func(r relatedCase) bool { return r.ContainerUsage != nil }) {
		return errors.New("containerUsage of a related object needs containerUsage on the case")
	}
	if tc.UsageHistory != nil {
		h := map[WorkloadKey]WorkloadUsage{}
		for k, v := range tc.UsageHistory {
			parts := strings.SplitN(k, "/", 3)
			if len(parts) != 3 {
				return fmt.Errorf("usageHistory: key %q is not namespace/Kind/name", k)
			}
			wu := WorkloadUsage{Since: v.Since, Containers: map[string]ContainerHistory{}}
			for name, c := range v.Containers {
				wu.Containers[name] = ContainerHistory{Hours: c.Hours, CPU: c.CPUCores, CPUMax: c.CPUMaxCores, MemoryPeak: c.MemoryPeakBytes}
			}
			h[WorkloadKey{Namespace: parts[0], Kind: parts[1], Name: parts[2]}] = wu
		}
		snap.SetUsageHistory(h)
	}
	if tc.UsageHistoryFailed {
		snap.SetUsageHistoryFailed()
	}
	relatedData := false
	for _, r := range tc.Related {
		relatedData = relatedData || r.SecretData != nil
	}
	if tc.SecretData != nil || relatedData {
		creds := map[SecretKey]SecretCredentials{}
		for i, r := range tc.Related {
			if len(r.SecretData) == 0 {
				continue
			}
			obj := related[i].Obj
			data := map[string][]byte{}
			for k, v := range r.SecretData {
				data[k] = []byte(v)
			}
			creds[SecretKey{Namespace: obj.GetNamespace(), Name: obj.GetName()}] = SecretCredentials{
				Credentials: certs.FromSecret(obj.GetLabels(), data),
				Stale:       tc.CredentialsStale,
			}
		}
		data := map[string][]byte{}
		for k, v := range tc.SecretData {
			data[k] = []byte(v)
		}
		if len(tc.SecretData) > 0 {
			creds[SecretKey{Namespace: item.Obj.GetNamespace(), Name: item.Obj.GetName()}] = SecretCredentials{
				ResourceVersion: tc.SecretDataResourceVersion,
				Credentials:     certs.FromSecret(item.Obj.GetLabels(), data),
				Stale:           tc.CredentialsStale,
			}
		}
		snap.SetCredentials(creds, !tc.CredentialsIncomplete)
	}
	if tc.NodeDisk != nil {
		disks := map[string]NodeDisk{}
		if tc.NodeDisk.Root != nil || tc.NodeDisk.Image != nil {
			disks[item.Obj.GetName()] = NodeDisk{
				Node: item.Obj.GetName(), Time: now, Root: tc.NodeDisk.Root.stats(), Image: tc.NodeDisk.Image.stats(), Stale: tc.NodeDiskStale,
			}
		}
		snap.SetNodeDisks(disks, !tc.NodeDiskIncomplete)
	}
	rt.begin(snap, hist, now)
	if !d.Matches(item.GVR.GroupResource()) {
		return fmt.Errorf("check %s does not match resource %s", d.Name, tc.Resource)
	}
	res := rt.run(task{item: item, defs: []*Definition{&d}})
	if len(res.failures) > 0 {
		if tc.ExpectError == "" {
			return fmt.Errorf("check failed: %w", res.failures[0].Err)
		}
		if !strings.Contains(res.failures[0].Err.Error(), tc.ExpectError) {
			return fmt.Errorf("error %q does not contain %q", res.failures[0].Err.Error(), tc.ExpectError)
		}
		return nil
	}
	if tc.ExpectError != "" {
		return fmt.Errorf("expected an error containing %q, got none", tc.ExpectError)
	}
	return compareFindings(res.findings, tc.Expect, now)
}

func testItem(resource, version string, obj map[string]any) (Item, error) {
	if obj == nil {
		return Item{}, errors.New("missing")
	}
	gr, err := ParseResource(resource)
	if err != nil {
		return Item{}, err
	}
	if version == "" {
		version = "v1"
	}
	u := &unstructured.Unstructured{Object: normalize(obj).(map[string]any)}
	if MetadataOnly(gr) {
		u = watch.StripToMetadata(u) // as konmon gets it from the cluster
	}
	if u.GetUID() == "" {
		u.SetUID(types.UID("uid-" + u.GetNamespace() + "-" + u.GetName()))
	}
	return Item{GVR: gr.WithVersion(version), Obj: u}, nil
}

// normalize turns whole float64 numbers (YAML/JSON) into int64, as the API
// server's objects have them.
func normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			t[k] = normalize(x)
		}
		return t
	case []any:
		for i, x := range t {
			t[i] = normalize(x)
		}
		return t
	case float64:
		if t == float64(int64(t)) {
			return int64(t)
		}
	}
	return v
}

func compareFindings(got []Finding, want []map[string]any, now time.Time) error {
	if len(got) != len(want) {
		return fmt.Errorf("got %d findings, want %d:\n%s", len(got), len(want), formatFindings(got, now))
	}
	for i, w := range want {
		g := findingFields(&got[i])
		keys := make([]string, 0, len(w))
		for k := range w {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			gv, ok := g[k]
			if !ok {
				return fmt.Errorf("finding %d: unknown field %q", i, k)
			}
			if !equalField(k, gv, w[k]) {
				return fmt.Errorf("finding %d: %s = %v, want %v\n%s", i, k, gv, w[k], formatFindings(got, now))
			}
		}
	}
	return nil
}

func findingFields(f *Finding) map[string]any {
	details := map[string]any{}
	for k, v := range f.Details {
		details[k] = v
	}
	since := ""
	if !f.Since.IsZero() {
		since = f.Since.UTC().Format(time.RFC3339)
	}
	return map[string]any{
		"key": f.Key, "message": f.Message, "since": since, "condition": f.Condition,
		"container": f.Container, "severity": f.Severity, "details": details, "group": f.Group,
	}
}

func equalField(k string, got, want any) bool {
	if k == "details" {
		wm, ok := want.(map[string]any)
		if !ok {
			return false
		}
		gm, _ := got.(map[string]any)
		for dk, dv := range wm {
			if fmt.Sprint(gm[dk]) != fmt.Sprint(dv) {
				return false
			}
		}
		return len(wm) == len(gm)
	}
	if k == "since" {
		if t, ok := want.(time.Time); ok {
			want = t.UTC().Format(time.RFC3339)
		}
		if s, ok := want.(string); ok {
			if t, err := time.Parse(time.RFC3339, s); err == nil {
				want = t.UTC().Format(time.RFC3339)
			}
		}
	}
	return reflect.DeepEqual(got, want) || fmt.Sprint(got) == fmt.Sprint(want)
}

func formatFindings(fs []Finding, now time.Time) string {
	var b strings.Builder
	for i := range fs {
		data, err := json.Marshal(findingFields(&fs[i]))
		if err != nil {
			data = []byte(err.Error()) // only for the message of a failed test
		}
		fmt.Fprintf(&b, "    %s\n      %s\n", fs[i].Line(now), data)
	}
	return b.String()
}

// FsStatsCase is a filesystem in a test case.
type FsStatsCase struct {
	UsedBytes      *uint64 `json:"usedBytes"`
	CapacityBytes  *uint64 `json:"capacityBytes"`
	AvailableBytes *uint64 `json:"availableBytes"`
	Inodes         *uint64 `json:"inodes"`
	InodesUsed     *uint64 `json:"inodesUsed"`
	InodesFree     *uint64 `json:"inodesFree"`
}

func (f *FsStatsCase) stats() *FsStats {
	if f == nil {
		return nil
	}
	return &FsStats{
		UsedBytes: f.UsedBytes, CapacityBytes: f.CapacityBytes, AvailableBytes: f.AvailableBytes,
		Inodes: f.Inodes, InodesUsed: f.InodesUsed, InodesFree: f.InodesFree,
	}
}
