package web

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/guettli/konmon/internal/store"
)

// Event is something that happened in the cluster, for the timeline.
type Event struct {
	At time.Time `json:"at"`
	// Kind: condition, opened, resolved, deleted, changed (not of status
	// only).
	Kind      string `json:"kind"`
	UID       string `json:"uid,omitempty"`
	Resource  string `json:"resource"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	Text      string `json:"text"`
	// Level of an opened or resolved finding.
	Level string `json:"level,omitempty"`
	Check string `json:"check,omitempty"`
	// Ignored: an ignore rule of --config hides the finding (only with
	// ?ignored=1).
	Ignored bool `json:"ignored,omitempty"`
}

// maxEvents is the number of events of each kind one request returns.
const maxEvents = 2000

// events serves the cluster timeline: ?from= and ?until= (RFC3339), or
// ?since= (a duration, default 1h); ?namespace=; ?initial=1 also the
// conditions objects had when konmon first saw them; ?ignored=1 also the
// findings of ignore rules; ?changes=0 without the changes of objects.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	v := r.URL.Query()
	now := s.now()
	from, until := now.Add(-time.Hour), time.Time{}
	if d := v.Get("since"); d != "" {
		dur, err := time.ParseDuration(d)
		if err != nil || dur <= 0 {
			http.Error(w, "since: a duration like 1h", http.StatusBadRequest)
			return
		}
		from = now.Add(-dur)
	}
	for name, dst := range map[string]*time.Time{"from": &from, "until": &until} {
		if t := v.Get(name); t != "" {
			parsed, err := time.Parse(time.RFC3339, t)
			if err != nil {
				http.Error(w, name+": an RFC3339 time", http.StatusBadRequest)
				return
			}
			*dst = parsed
		}
	}
	list, err := s.Store.Events(r.Context(), from, until, v.Get("namespace"), v.Get("initial") == "1", maxEvents+1)
	if err != nil {
		s.fail(w, err)
		return
	}
	// A kind with more events than returned is complete only after its
	// oldest one returned: drop everything up to then, of all kinds, so
	// the list is complete from there on.
	cutoff := truncatedAt(list)
	// Changes of objects (not of status only), unless ?changes=0. They
	// have their own cutoff: status-only noise may stop the scan early,
	// that must not cut the other kinds.
	var changed []Event
	var changesCutoff time.Time
	if v.Get("changes") != "0" {
		page, err := s.changePage(r, store.ChangeQuery{Namespace: v.Get("namespace"), Since: from, Until: until}, maxEvents+1, false, false)
		if err != nil {
			s.fail(w, err)
			return
		}
		changesCutoff = changesCompleteFrom(page)
		for _, c := range page.Changes {
			changed = append(changed, Event{
				At: c.ObservedAt, Kind: "changed", UID: c.UID, Resource: c.Resource,
				Namespace: c.Namespace, Name: c.Name, Text: changeText(&c),
			})
		}
	}
	withIgnored := v.Get("ignored") == "1"
	result := make([]Event, 0, len(list))
	for i := range list {
		e := &list[i]
		if !cutoff.IsZero() && !e.At.After(cutoff) {
			continue
		}
		ev := Event{
			At: e.At, Kind: e.Kind, UID: e.UID, Resource: formatGR(e.GVR.Group, e.GVR.Resource),
			Namespace: e.Namespace, Name: e.Name,
		}
		switch {
		case e.Condition != nil:
			c := e.Condition
			ev.Text = fmt.Sprintf("condition %s=%s", c.Type, c.Status)
			if c.Reason != "" {
				ev.Text += " " + c.Reason
			}
			if c.Message != "" {
				ev.Text += ": " + c.Message
			}
			if c.Change == "removed" {
				ev.Text = "condition " + c.Type + " removed"
			}
		case e.Finding != nil:
			f := &e.Finding.Finding
			if s.Config != nil && s.Config.Ignored(f, e.At) != nil {
				if !withIgnored {
					continue
				}
				ev.Ignored = true
			}
			ev.Level, ev.Check, ev.Text = f.Level(), f.Check, f.Message
		case e.Kind == "deleted":
			ev.Text = "deleted"
		}
		result = append(result, ev)
	}
	for _, e := range changed {
		if (cutoff.IsZero() || e.At.After(cutoff)) && (changesCutoff.IsZero() || e.At.After(changesCutoff)) {
			result = append(result, e)
		}
	}
	slices.SortStableFunc(result, func(a, b Event) int { return b.At.Compare(a.At) })
	resp := eventsResponse{From: from, Until: until, Events: result, CompleteFrom: cutoff}
	if changesCutoff.After(cutoff) {
		resp.ChangesCompleteFrom = changesCutoff
	}
	s.writeJSON(w, resp)
}

type eventsResponse struct {
	From   time.Time `json:"from"`
	Until  time.Time `json:"until,omitzero"`
	Events []Event   `json:"events"`
	// CompleteFrom: there were more events than returned; the list is
	// complete after this time only (zero: complete).
	CompleteFrom time.Time `json:"completeFrom,omitzero"`
	// ChangesCompleteFrom: the changes of objects are listed after this
	// time only (more than maxEvents, or the scan stopped in status-only
	// changes); the other kinds are not cut by it.
	ChangesCompleteFrom time.Time `json:"changesCompleteFrom,omitzero"`
}

// changesCompleteFrom returns the time after which a page of changes,
// read with limit maxEvents+1, is complete: the time of its last change
// when it is full (that one is dropped), the cursor when the scan
// stopped early; zero if all were read.
func changesCompleteFrom(page changePage) time.Time {
	if len(page.Changes) > maxEvents {
		return page.Changes[len(page.Changes)-1].ObservedAt
	}
	if page.Partial && page.Next != "" {
		if c, err := parseCursor(page.Next); err == nil {
			return c.At
		}
	}
	return time.Time{}
}

// truncatedAt returns the newest time up to which some kind of events is
// incomplete: the time of its last (oldest) event when it reached
// maxEvents+1; zero if every kind is complete. list is newest first.
func truncatedAt(list []store.Event) time.Time {
	n := map[string]int{}
	var cutoff time.Time
	for _, e := range list {
		n[e.Kind]++
		if n[e.Kind] == maxEvents+1 && e.At.After(cutoff) {
			cutoff = e.At
		}
	}
	return cutoff
}

// changeText describes a change: its changed fields, the first few.
func changeText(c *Change) string {
	if c.PreviousPruned {
		return "changed (the revision before is pruned)"
	}
	const shown = 6
	text := "changed: " + strings.Join(c.Paths[:min(len(c.Paths), shown)], ", ")
	if len(c.Paths) > shown {
		text += fmt.Sprintf(" and %d more", len(c.Paths)-shown)
	}
	return text
}
