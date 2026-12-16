package checks

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Item is one object of the cluster.
type Item struct {
	GVR schema.GroupVersionResource
	Obj *unstructured.Unstructured
}

// Snapshot is a consistent view of the cluster for one evaluation, with
// indexes for ctx.get and ctx.list. Objects must not be modified.
type Snapshot struct {
	items     []Item
	available map[schema.GroupResource]schema.GroupVersionResource
	byType    map[schema.GroupResource][]*unstructured.Unstructured
	byName    map[nameKey]*unstructured.Unstructured
	byOwner   map[string][]ownedItem
	// partial types were only listed in these namespaces.
	partial map[schema.GroupResource][]string
	// skipNamespace: see SetSkippedNamespaces; nil if none is skipped.
	skipNamespace func(string) bool
	// pending types are watched, but their objects are not known yet.
	pending map[schema.GroupResource]struct{}
	// stale types: their list and watch calls fail since the time.
	stale map[schema.GroupResource]time.Time
	// volumes: see SetVolumeStats; nil if not known.
	volumes         map[VolumeKey]VolumeStats
	volumesComplete bool
	// containers: see SetContainerUsage; nil if not known.
	containers         map[PodKey]PodUsage
	containersComplete bool
	// credentials: see SetCredentials; nil if not known.
	credentials         map[SecretKey]SecretCredentials
	credentialsComplete bool
	// nodeDisks: see SetNodeDisks; nil if not known.
	nodeDisks         map[string]NodeDisk
	nodeDisksComplete bool
	// serverVersions: see SetServerVersions; empty if not known.
	serverVersions []string
	// nodeReboots: see SetNodeReboots; nil if not known.
	nodeReboots       map[string][]time.Time
	nodeRebootsFailed bool
	// apiserverReadyz: see SetAPIServerReadyz; nil if not known.
	apiserverReadyz *APIServerReadyz
	// usageHistory: see SetUsageHistory; nil if not known.
	usageHistory       map[WorkloadKey]WorkloadUsage
	usageHistoryFailed bool
}

type nameKey struct {
	gr              schema.GroupResource
	namespace, name string
}

type ownedItem struct {
	gr  schema.GroupResource
	obj *unstructured.Unstructured
}

// NewSnapshot indexes items. available lists the resource types which are
// fully known (listed or synced): reading other types is an error, so a
// type which is not watched never looks like a type without objects.
func NewSnapshot(items []Item, available []schema.GroupVersionResource) *Snapshot {
	s := &Snapshot{
		items:     items,
		available: make(map[schema.GroupResource]schema.GroupVersionResource, len(available)),
		byType:    map[schema.GroupResource][]*unstructured.Unstructured{},
		byName:    make(map[nameKey]*unstructured.Unstructured, len(items)),
		byOwner:   map[string][]ownedItem{},
	}
	for _, gvr := range available {
		s.available[gvr.GroupResource()] = gvr
	}
	// Sort for deterministic results of ctx.list and of the evaluation order.
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.GVR.Group != b.GVR.Group {
			return a.GVR.Group < b.GVR.Group
		}
		if a.GVR.Resource != b.GVR.Resource {
			return a.GVR.Resource < b.GVR.Resource
		}
		if a.Obj.GetNamespace() != b.Obj.GetNamespace() {
			return a.Obj.GetNamespace() < b.Obj.GetNamespace()
		}
		return a.Obj.GetName() < b.Obj.GetName()
	})
	for _, it := range items {
		gr := it.GVR.GroupResource()
		s.byType[gr] = append(s.byType[gr], it.Obj)
		s.byName[nameKey{gr, it.Obj.GetNamespace(), it.Obj.GetName()}] = it.Obj
		for _, ref := range it.Obj.GetOwnerReferences() {
			s.byOwner[string(ref.UID)] = append(s.byOwner[string(ref.UID)], ownedItem{gr, it.Obj})
		}
	}
	return s
}

// Items returns all objects, sorted by type, namespace and name.
func (s *Snapshot) Items() []Item { return s.items }

// Available reports whether the objects of a type are known.
func (s *Snapshot) Available(gr schema.GroupResource) bool {
	_, ok := s.available[gr]
	return ok
}

// SetPending marks a watched type whose objects are not known yet (its
// first list has not finished): checks which read it, also through
// ctx.has, cannot run for now. That is not a finding of the checked object.
func (s *Snapshot) SetPending(gr schema.GroupResource) {
	if s.pending == nil {
		s.pending = map[schema.GroupResource]struct{}{}
	}
	s.pending[gr] = struct{}{}
}

// SetStale marks a watched type whose list and watch calls have failed
// since a time: its objects may be out of date. Checks which read it are
// treated as for a pending type: a check which compares an old object with
// the clock (e.g. a Lease's renewTime) must not report the outage of
// konmon's watch as one of the cluster. The objects of the type are still
// checked themselves.
func (s *Snapshot) SetStale(gr schema.GroupResource, since time.Time) {
	if s.stale == nil {
		s.stale = map[schema.GroupResource]time.Time{}
	}
	s.stale[gr] = since
}

// pendingErr returns an error if the type is pending (see SetPending) or
// stale (see SetStale).
// dependsOnPending reports whether the check depends on a type which is
// pending or stale.
func (s *Snapshot) dependsOnPending(d *Definition) bool {
	for gr := range s.pending {
		if d.DependsOn(gr) && s.pendingErr(gr) != nil {
			return true
		}
	}
	for gr := range s.stale {
		if d.DependsOn(gr) && s.pendingErr(gr) != nil {
			return true
		}
	}
	return false
}

func (s *Snapshot) pendingErr(gr schema.GroupResource) error {
	if _, ok := s.pending[gr]; ok && !s.Available(gr) {
		return fmt.Errorf("resource %s is not synced yet", FormatResource(gr))
	}
	if since, ok := s.stale[gr]; ok && s.Available(gr) {
		return fmt.Errorf("resource %s may be out of date: listing and watching it fails since %s",
			FormatResource(gr), since.UTC().Format(time.RFC3339))
	}
	return nil
}

// SetPartial marks a type whose objects were only listed in some
// namespaces: reading it elsewhere is an error, so an object in another
// namespace never looks missing.
func (s *Snapshot) SetPartial(gr schema.GroupResource, namespaces []string) {
	if s.partial == nil {
		s.partial = map[schema.GroupResource][]string{}
	}
	s.partial[gr] = namespaces
}

// SetSkippedNamespaces marks the namespaces whose objects konmon does not
// look into (--namespace, --exclude-namespace): they are not in the
// snapshot, so listing them finds nothing.
func (s *Snapshot) SetSkippedNamespaces(skip func(namespace string) bool) {
	s.skipNamespace = skip
}

// CoversNamespace reports whether the objects of a namespace are looked
// into: it is not skipped, see SetSkippedNamespaces.
func (s *Snapshot) CoversNamespace(namespace string) bool {
	return namespace == "" || s.skipNamespace == nil || !s.skipNamespace(namespace)
}

// covers returns an error if the objects of a type in a namespace are not
// known. all: every namespace.
func (s *Snapshot) covers(gr schema.GroupResource, namespace string, all bool) error {
	namespaces, ok := s.partial[gr]
	// Only namespaced types are partial: no object of them has the empty
	// namespace, so that answer is complete.
	if !ok || (!all && (namespace == "" || slices.Contains(namespaces, namespace))) {
		return nil
	}
	where := "in all namespaces"
	if !all {
		where = fmt.Sprintf("in namespace %q", namespace)
	}
	return fmt.Errorf("resource %s is only listed in namespace %s (not allowed to list it %s)",
		FormatResource(gr), strings.Join(namespaces, ", "), where)
}

func (s *Snapshot) get(gr schema.GroupResource, namespace, name string) *unstructured.Unstructured {
	return s.byName[nameKey{gr, namespace, name}]
}

type listOptions struct {
	namespace    string
	hasNamespace bool
	labels       map[string]string
	owner        string
	// ownerNamespace: of an owner given as object; "" for a cluster-scoped
	// owner or a UID.
	ownerNamespace string
}

func (s *Snapshot) list(gr schema.GroupResource, o listOptions) []*unstructured.Unstructured {
	candidates := s.byType[gr]
	if o.owner != "" {
		candidates = nil
		for _, it := range s.byOwner[o.owner] {
			if it.gr == gr {
				candidates = append(candidates, it.obj)
			}
		}
	}
	var result []*unstructured.Unstructured
	for _, obj := range candidates {
		if o.hasNamespace && obj.GetNamespace() != o.namespace {
			continue
		}
		if !labelsMatch(obj.GetLabels(), o.labels) {
			continue
		}
		result = append(result, obj)
	}
	return result
}

func labelsMatch(have, want map[string]string) bool {
	for k, v := range want {
		if hv, ok := have[k]; !ok || hv != v {
			return false
		}
	}
	return true
}
