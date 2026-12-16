package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/guettli/konmon/internal/store"
)

// Change is a stored revision of an object, with the fields which changed
// since the revision before.
type Change struct {
	Object
	ResourceVersion string    `json:"resourceVersion"`
	ObservedAt      time.Time `json:"observedAt"`
	// First: the first stored revision of the object, not a change.
	First bool `json:"first,omitempty"`
	// Paths are the changed fields ("spec.replicas"); a list counts as one
	// field. Empty for the first revision.
	Paths []string `json:"paths,omitempty"`
	// StatusOnly: only status (and noisy metadata) changed.
	StatusOnly bool `json:"statusOnly,omitempty"`
	// PreviousPruned: the revision before was pruned (--retention), the
	// change is not known.
	PreviousPruned bool `json:"previousPruned,omitempty"`
}

const (
	maxChanges = 500
	// maxScan bounds the revisions read for one page when filters drop
	// most of them (status-only changes, first revisions).
	maxScan = 5000
)

// changes lists stored revisions, newest first: ?resource=, ?namespace=,
// ?q=, ?since= (a duration, default 24h) or ?from= (RFC3339), ?until=
// (RFC3339), ?status=1 (also status-only changes), ?first=1 (also first
// revisions), ?cluster=1 (with namespace: also cluster-scoped objects),
// ?before= (the cursor of the last row), ?limit=.
func (s *Server) changes(w http.ResponseWriter, r *http.Request) {
	v := r.URL.Query()
	now := s.now()
	q := store.ChangeQuery{Namespace: v.Get("namespace"), Search: v.Get("q"), Since: now.Add(-24 * time.Hour)}
	if res := v.Get("resource"); res != "" {
		q.Resource, q.Group, _ = strings.Cut(res, ".")
	}
	if d := v.Get("since"); d != "" {
		dur, err := time.ParseDuration(d)
		if err != nil || dur < 0 {
			http.Error(w, "since: a duration like 24h", http.StatusBadRequest)
			return
		}
		q.Since = now.Add(-dur)
	}
	for name, dst := range map[string]*time.Time{"from": &q.Since, "until": &q.Until} {
		if t := v.Get(name); t != "" {
			parsed, err := time.Parse(time.RFC3339, t)
			if err != nil {
				http.Error(w, name+": an RFC3339 time", http.StatusBadRequest)
				return
			}
			*dst = parsed
		}
	}
	if b := v.Get("before"); b != "" {
		c, err := parseCursor(b)
		if err != nil {
			http.Error(w, "before: "+err.Error(), http.StatusBadRequest)
			return
		}
		q.Before = c
	}
	limit := 200
	if l, err := strconv.Atoi(v.Get("limit")); err == nil && l > 0 {
		limit = min(l, maxChanges)
	}
	withStatus, withFirst := v.Get("status") == "1", v.Get("first") == "1"
	q.ClusterScoped = v.Get("cluster") == "1"

	page, err := s.changePage(r, q, limit, withStatus, withFirst)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.writeJSON(w, page)
}

type changePage struct {
	Changes []Change `json:"changes"`
	// Next is the cursor to continue with; "" if there are no more.
	Next string `json:"next"`
	// Scanned revisions; Partial: the page is not full because maxScan
	// revisions were read (most were filtered out), Next continues.
	Scanned int  `json:"scanned"`
	Partial bool `json:"partial,omitempty"`
}

// changeBatch is the number of revisions read at once: the revision
// before a change is often in the same batch.
const changeBatch = 1000

// changePage reads batches of revisions until limit of them pass the
// filters, maxScan were read, or there are no more.
func (s *Server) changePage(r *http.Request, q store.ChangeQuery, limit int, withStatus, withFirst bool) (changePage, error) {
	ctx := r.Context()
	page := changePage{Changes: []Change{}}
	// Small pages read small batches first, more when filters drop rows.
	batchSize := min(changeBatch, max(2*limit, 100))
	for {
		q.Limit = min(batchSize, maxScan-page.Scanned)
		batchSize = min(2*batchSize, changeBatch)
		batch, err := s.Store.Changes(ctx, q)
		if err != nil {
			return page, err
		}
		// The next older revision of the same object in the batch is
		// the one before; only otherwise it is read on its own.
		prevIndex := make([]int, len(batch))
		next := map[string]int{}
		for i := len(batch) - 1; i >= 0; i-- {
			prevIndex[i] = -1
			if j, ok := next[batch[i].UID]; ok {
				prevIndex[i] = j
			}
			next[batch[i].UID] = i
		}
		// Each revision is decompressed and parsed once: it is the
		// current one of a change and the previous one of the next.
		parsed := map[int]map[string]any{}
		object := func(i int) (map[string]any, error) {
			if m, ok := parsed[i]; ok {
				return m, nil
			}
			b, err := batch[i].Object()
			if err != nil {
				return nil, fmt.Errorf("revision %s of %s/%s: %w", batch[i].ResourceVersion, batch[i].Namespace, batch[i].Name, err)
			}
			m := parseQuiet(b)
			parsed[i] = m
			return m, nil
		}
		for i := range batch {
			c := &batch[i]
			page.Scanned++
			q.Before = c.Cursor
			page.Next = formatCursor(c.Cursor)
			if c.First && !withFirst {
				continue
			}
			ch := Change{Object: toObject(&c.ObjectRow), ResourceVersion: c.ResourceVersion, ObservedAt: c.ObservedAt, First: c.First}
			if !c.First {
				cur, err := object(i)
				if err != nil {
					return page, err
				}
				var prev map[string]any
				known := false
				if j := prevIndex[i]; j >= 0 {
					if prev, err = object(j); err != nil {
						return page, err
					}
					known = true
				} else {
					rev, _, err := s.Store.PreviousRevision(ctx, c.UID, c.Cursor)
					if err != nil {
						return page, err
					}
					if rev != nil {
						prev, known = parseQuiet(rev.Object), true
					}
				}
				if known {
					ch.Paths, ch.StatusOnly = changedMapPaths(prev, cur)
				} else {
					ch.PreviousPruned = true
				}
				// Its last use: the newer change which needed it as the
				// one before came earlier.
				delete(parsed, i)
			}
			if ch.StatusOnly && !withStatus {
				continue
			}
			page.Changes = append(page.Changes, ch)
			if len(page.Changes) == limit {
				if i == len(batch)-1 && len(batch) < q.Limit {
					page.Next = "" // the last revision
				}
				return page, nil
			}
		}
		if len(batch) < q.Limit {
			page.Next = "" // no more revisions
			return page, nil
		}
		if page.Scanned >= maxScan {
			page.Partial = true
			return page, nil
		}
	}
}

func formatCursor(c store.Cursor) string {
	return strconv.FormatInt(c.At.UnixMilli(), 10) + ":" + strconv.FormatInt(c.RowID, 10)
}

func parseCursor(s string) (store.Cursor, error) {
	at, rowid, ok := strings.Cut(s, ":")
	t, err1 := strconv.ParseInt(at, 10, 64)
	id, err2 := strconv.ParseInt(rowid, 10, 64)
	if !ok || err1 != nil || err2 != nil {
		return store.Cursor{}, fmt.Errorf("not a cursor: %q", s)
	}
	return store.Cursor{At: time.UnixMilli(t).UTC(), RowID: id}, nil
}

// changedPaths returns the paths of the fields which differ between two
// versions of an object (a list is one field), without the noisy metadata,
// and whether only status (or only noisy metadata) changed.
func changedPaths(a, b []byte) ([]string, bool) {
	return changedMapPaths(parseQuiet(a), parseQuiet(b))
}

// parseQuiet parses a revision without the noisy metadata; nil if it is
// not JSON.
func parseQuiet(data []byte) map[string]any {
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return nil
	}
	if md, ok := m["metadata"].(map[string]any); ok {
		for _, f := range noisyFields {
			delete(md, f)
		}
	}
	return m
}

// changedMapPaths is changedPaths of parsed revisions (see parseQuiet).
func changedMapPaths(x, y map[string]any) ([]string, bool) {
	if x == nil || y == nil {
		return nil, false
	}
	var paths []string
	diffMaps("", x, y, &paths)
	slices.Sort(paths)
	// No path: only noisy metadata changed; noise like status-only.
	statusOnly := !slices.ContainsFunc(paths, func(p string) bool {
		return p != "status" && !strings.HasPrefix(p, "status.")
	})
	return paths, statusOnly
}

func diffMaps(prefix string, a, b map[string]any, paths *[]string) {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	for k := range keys {
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		va, vb := a[k], b[k]
		ma, okA := va.(map[string]any)
		mb, okB := vb.(map[string]any)
		switch {
		case okA && okB:
			diffMaps(p, ma, mb, paths)
		case !reflect.DeepEqual(va, vb):
			*paths = append(*paths, p)
		}
	}
}

// RevisionPaths: what a revision changed against the one before.
type RevisionPaths struct {
	ResourceVersion string   `json:"resourceVersion"`
	Paths           []string `json:"paths"`
	// StatusOnly: only status (or noisy metadata) changed; First: the
	// oldest revision the database holds (older ones may have been
	// pruned), nothing to compare with.
	StatusOnly bool `json:"statusOnly,omitempty"`
	First      bool `json:"first,omitempty"`
}

// maxRevisionPaths is the number of revisions revisionPaths compares:
// each is decompressed and parsed.
const maxRevisionPaths = 50

// maxRevisionPathBytes caps the decompressed revisions revisionPaths
// holds at once.
const maxRevisionPathBytes = 16 << 20

// revisionPaths serves the changed fields of the newest revisions of an
// object (?limit=, at most maxRevisionPaths), newest first: the revision
// list of the object page shows them.
func (s *Server) revisionPaths(w http.ResponseWriter, r *http.Request) {
	limit := maxRevisionPaths
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n < limit {
		limit = n
	}
	// One more: the oldest listed is compared with the one before.
	revs, err := s.Store.LatestRevisions(r.Context(), r.PathValue("uid"), limit+1)
	if err != nil {
		s.fail(w, err)
		return
	}
	// Big objects (a ConfigMap of a MB): as many as fit in the budget.
	size := 0
	for i := range revs {
		size += len(revs[i].Object)
		if size > maxRevisionPathBytes && i > 1 {
			revs = revs[:i]
			limit = min(limit, i-1)
			break
		}
	}
	result := []RevisionPaths{}
	parsed := make([]map[string]any, len(revs))
	for i := range revs {
		parsed[i] = parseQuiet(revs[i].Object)
	}
	for i := 0; i < len(revs) && i < limit; i++ {
		rp := RevisionPaths{ResourceVersion: revs[i].ResourceVersion, Paths: []string{}}
		if i+1 < len(revs) {
			paths, statusOnly := changedMapPaths(parsed[i+1], parsed[i])
			rp.Paths = append(rp.Paths, paths...)
			rp.StatusOnly = statusOnly
		} else {
			rp.First = true
		}
		result = append(result, rp)
	}
	s.writeJSON(w, result)
}
