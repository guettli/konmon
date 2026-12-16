package web

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/watch"
)

// Snippet is the part of a text around a match: Pre Match Post, built by
// the browser as text (Match highlighted). Path is where it is in the
// object (spec.containers[0].image), empty for findings and conditions.
type Snippet struct {
	Path  string `json:"path,omitempty"`
	Pre   string `json:"pre"`
	Match string `json:"match"`
	Post  string `json:"post"`
}

// SearchObject is an object which matches.
type SearchObject struct {
	Object
	Snippet Snippet `json:"snippet"`
}

// SearchFinding is a finding (open or resolved) which matches.
type SearchFinding struct {
	Finding
	Snippet Snippet `json:"snippet"`
}

// SearchCondition is a stored condition change (the Events page) which
// matches.
type SearchCondition struct {
	At        time.Time `json:"at"`
	UID       string    `json:"uid"`
	Resource  string    `json:"resource,omitempty"`
	Kind      string    `json:"kind,omitempty"`
	Namespace string    `json:"namespace,omitempty"`
	Name      string    `json:"name,omitempty"`
	Change    string    `json:"change"`
	Type      string    `json:"type"`
	Status    string    `json:"status"`
	Reason    string    `json:"reason,omitempty"`
	Snippet   Snippet   `json:"snippet"`
}

// SearchResult is the answer of /api/search: each group at most limit
// hits; Truncated names the groups with more.
type SearchResult struct {
	Objects    []SearchObject    `json:"objects"`
	Findings   []SearchFinding   `json:"findings"`
	Conditions []SearchCondition `json:"conditions"`
	Truncated  []string          `json:"truncated,omitempty"`
	TookMS     int64             `json:"tookMs"`
}

const (
	searchDefault = 50
	searchMax     = 500
	// searchTimeout bounds a search: it scans the database.
	searchTimeout = 20 * time.Second
	// snippetContext: runes before and after a match.
	snippetContext = 60
)

// searchSlotWait: how long a search waits for the one running (a var for
// the tests).
var searchSlotWait = 3 * time.Second

// search serves the full-text search over what konmon stored: the current
// objects (deleted ones too, after the live ones), the findings (open and
// resolved) and the condition changes. ?q= words, all of which must match
// (case-insensitive), "a phrase" as one; ?namespace=, ?kind=; ?limit= per
// group. No index: it scans, so it is meant for Enter, not each keystroke.
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	v := r.URL.Query()
	words := searchWords(v.Get("q"))
	if !slices.ContainsFunc(words, func(w string) bool { return utf8.RuneCountInString(w) >= 3 }) {
		http.Error(w, "q: a word of at least 3 characters", http.StatusBadRequest)
		return
	}
	limit := searchDefault
	if l := v.Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 {
			http.Error(w, "limit: a positive number", http.StatusBadRequest)
			return
		}
		limit = min(n, searchMax)
	}
	namespace, kind := v.Get("namespace"), v.Get("kind")
	// One at a time; wait a little for one the browser gave up on.
	wait := time.NewTimer(searchSlotWait)
	defer wait.Stop()
	select {
	case s.searchSlot <- struct{}{}:
		defer func() { <-s.searchSlot }()
	case <-wait.C:
		http.Error(w, "busy: another search is running, try again", http.StatusTooManyRequests)
		return
	case <-r.Context().Done():
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), searchTimeout)
	defer cancel()
	pre := prefilter(words)
	result := SearchResult{Objects: []SearchObject{}, Findings: []SearchFinding{}, Conditions: []SearchCondition{}}
	more := func(group string) { result.Truncated = append(result.Truncated, group) }

	err := s.Store.SearchObjects(ctx, pre, namespace, kind, func(row store.ObjectRow, data []byte) bool {
		var obj any
		if json.Unmarshal(data, &obj) != nil {
			return ctx.Err() == nil
		}
		var leaves []leaf
		walkJSON(obj, "", &leaves)
		// The name, namespace and kind match too (they are in the JSON).
		snip, ok := matchLeaves(leaves, words)
		if !ok {
			return ctx.Err() == nil
		}
		if len(result.Objects) == limit {
			more("objects")
			return false
		}
		result.Objects = append(result.Objects, SearchObject{Object: toObject(&row), Snippet: snip})
		return ctx.Err() == nil
	})
	if err == nil {
		now := s.now()
		err = s.Store.SearchFindings(ctx, pre, func(row store.FindingRow) bool {
			f := &row.Finding
			if !matchScope(namespace, kind, f.Namespace, f.Kind) {
				return true
			}
			leaves := []leaf{
				{text: f.Message},
				{text: f.Check},
				{text: f.Kind},
				{text: f.Namespace},
				{text: f.Name},
				{text: f.Container},
				{text: f.Condition},
				{text: f.Group},
			}
			for _, k := range slices.Sorted(maps.Keys(f.Details)) {
				leaves = append(leaves, leaf{text: f.Details[k]})
			}
			snip, ok := matchLeaves(leaves, words)
			if !ok {
				return ctx.Err() == nil
			}
			if len(result.Findings) == limit {
				more("findings")
				return false
			}
			result.Findings = append(result.Findings, SearchFinding{Finding: s.toFinding(&row, now), Snippet: snip})
			return ctx.Err() == nil
		})
	}
	if err == nil {
		err = s.Store.SearchConditions(ctx, pre, func(h store.ConditionHit) bool {
			if !matchScope(namespace, kind, h.Namespace, h.Kind) {
				return true
			}
			leaves := []leaf{
				{text: h.Message},
				{text: h.Reason},
				{text: h.Type},
				{text: h.Status},
				{text: h.Kind},
				{text: h.Namespace},
				{text: h.Name},
			}
			snip, ok := matchLeaves(leaves, words)
			if !ok {
				return ctx.Err() == nil
			}
			if len(result.Conditions) == limit {
				more("conditions")
				return false
			}
			resource := ""
			if h.GVR.Resource != "" {
				resource = formatGR(h.GVR.Group, h.GVR.Resource)
			}
			result.Conditions = append(result.Conditions, SearchCondition{
				At: h.ObservedAt, UID: h.UID, Resource: resource, Kind: h.Kind, Namespace: h.Namespace, Name: h.Name,
				Change: h.Change, Type: h.Type, Status: h.Status, Reason: h.Reason, Snippet: snip,
			})
			return ctx.Err() == nil
		})
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			http.Error(w, "the search took too long: narrow it (namespace, kind, more words)", http.StatusGatewayTimeout)
			return
		}
		s.fail(w, err)
		return
	}
	result.TookMS = time.Since(start).Milliseconds()
	s.writeJSON(w, result)
}

// matchScope: namespace and kind (case-insensitive; "" any) match.
func matchScope(namespace, kind, ns, k string) bool {
	return (namespace == "" || ns == namespace) && (kind == "" || strings.EqualFold(k, kind))
}

// searchWords splits q into lowercase words; "a phrase" is one.
func searchWords(q string) []string {
	var words []string
	for i, part := range strings.Split(q, `"`) {
		part = strings.ToLower(part)
		if i%2 == 1 {
			if p := strings.Join(strings.Fields(part), " "); p != "" {
				words = append(words, p)
			}
			continue
		}
		words = append(words, strings.Fields(part)...)
	}
	return words
}

// prefilter returns the longest word which the database can look for
// in the raw JSON: ASCII (SQLite's lower() is ASCII only) without the
// characters JSON escapes; "" if none.
func prefilter(words []string) string {
	best := ""
	for _, w := range words {
		ok := true
		for i := range len(w) {
			if c := w[i]; c >= utf8.RuneSelf || c < ' ' || strings.IndexByte(`"\<>&`, c) >= 0 {
				ok = false
				break
			}
		}
		if ok && len(w) > len(best) {
			best = w
		}
	}
	return best
}

// leaf is a text of an object (a value or a key) and where it is.
type leaf struct {
	path, text string
}

// walkJSON collects the keys and the values of v, without the annotations
// which hold a copy of the whole object (they would match everything
// twice).
func walkJSON(v any, path string, leaves *[]leaf) {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if path == "metadata.annotations" && slices.Contains(watch.CopyAnnotations, k) ||
				path == "metadata" && k == "managedFields" {
				continue
			}
			p := k
			if path != "" {
				p = path + "." + k
			}
			*leaves = append(*leaves, leaf{path: p, text: k})
			walkJSON(t[k], p, leaves)
		}
	case []any:
		for i, e := range t {
			walkJSON(e, path+"["+strconv.Itoa(i)+"]", leaves)
		}
	case string:
		*leaves = append(*leaves, leaf{path: path, text: t})
	case float64:
		*leaves = append(*leaves, leaf{path: path, text: strconv.FormatFloat(t, 'f', -1, 64)})
	case bool:
		*leaves = append(*leaves, leaf{path: path, text: strconv.FormatBool(t)})
	}
}

// matchLeaves reports whether every word is in a leaf (not necessarily
// the same), and a snippet of the leaf with the most words.
func matchLeaves(leaves []leaf, words []string) (Snippet, bool) {
	found := make([]bool, len(words))
	var l leaf
	bestN := 0
	for _, x := range leaves {
		if x.text == "" {
			continue
		}
		lower := strings.ToLower(x.text)
		n := 0
		for j, w := range words {
			if strings.Contains(lower, w) {
				found[j] = true
				n++
			}
		}
		if n > bestN {
			l, bestN = x, n
		}
	}
	for _, f := range found {
		if !f {
			return Snippet{}, false
		}
	}
	// No words (the handler needs some): nothing to show.
	if bestN == 0 {
		return Snippet{}, len(words) == 0
	}
	for _, w := range words {
		if s, ok := snippet(l.text, w); ok {
			s.Path = l.path
			return s, true
		}
	}
	return Snippet{Path: l.path, Pre: cut(l.text, 2*snippetContext)}, true
}

// snippet cuts text around the first case-insensitive match of word
// (lowercase): snippetContext runes before and after, newlines as ⏎.
func snippet(text, word string) (Snippet, bool) {
	lower := strings.ToLower(text)
	// Lowercasing changed the byte length (some non-ASCII letters): the
	// index does not fit text.
	if len(lower) != len(text) {
		return Snippet{}, false
	}
	i := strings.Index(lower, word)
	if i < 0 {
		return Snippet{}, false
	}
	pre, match, post := text[:i], text[i:i+len(word)], text[i+len(word):]
	if n := utf8.RuneCountInString(pre); n > snippetContext {
		r := []rune(pre)
		pre = "…" + string(r[n-snippetContext:])
	}
	post = cut(post, snippetContext)
	nl := strings.NewReplacer("\r\n", " ⏎ ", "\n", " ⏎ ")
	return Snippet{Pre: nl.Replace(pre), Match: nl.Replace(match), Post: nl.Replace(post)}, true
}

// cut returns the first n runes of s, with … if there were more.
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}
