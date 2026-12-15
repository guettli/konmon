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
// revisions), ?before= (the cursor of the last row), ?limit=.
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

	result := []Change{}
	scanned := 0
	next := ""
	for len(result) < limit && scanned < maxScan {
		q.Limit = min(limit, maxScan-scanned)
		batch, err := s.Store.Changes(r.Context(), q)
		if err != nil {
			s.fail(w, err)
			return
		}
		for i := range batch {
			c := &batch[i]
			scanned++
			q.Before = c.Cursor
			next = formatCursor(c.Cursor)
			if c.First && !withFirst {
				continue
			}
			ch := Change{Object: toObject(&c.ObjectRow), ResourceVersion: c.ResourceVersion, ObservedAt: c.ObservedAt, First: c.First}
			if !c.First {
				cur, prev, err := s.Store.RevisionPair(r.Context(), c.UID, c.Cursor.RowID)
				if err != nil {
					s.fail(w, err)
					return
				}
				if prev != nil {
					ch.Paths, ch.StatusOnly = changedPaths(prev.Object, cur.Object)
				}
			}
			if ch.StatusOnly && !withStatus {
				continue
			}
			result = append(result, ch)
			if len(result) == limit {
				break
			}
		}
		if len(batch) < q.Limit {
			next = "" // no more revisions
			break
		}
	}
	if len(result) < limit && scanned >= maxScan {
		// Stopped scanning: more may follow.
		s.writeJSON(w, map[string]any{"changes": result, "next": next, "scanned": scanned, "partial": true})
		return
	}
	if len(result) < limit {
		next = ""
	}
	s.writeJSON(w, map[string]any{"changes": result, "next": next, "scanned": scanned})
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
// and whether only status changed.
func changedPaths(a, b []byte) ([]string, bool) {
	var x, y map[string]any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return nil, false
	}
	for _, m := range []map[string]any{x, y} {
		if md, ok := m["metadata"].(map[string]any); ok {
			for _, f := range noisyFields {
				delete(md, f)
			}
		}
	}
	var paths []string
	diffMaps("", x, y, &paths)
	slices.Sort(paths)
	statusOnly := len(paths) > 0 && !slices.ContainsFunc(paths, func(p string) bool {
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
