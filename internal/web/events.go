package web

import (
	"fmt"
	"net/http"
	"time"

	"github.com/guettli/konmon/internal/store"
)

// Event is something that happened in the cluster, for the timeline.
type Event struct {
	At time.Time `json:"at"`
	// Kind: condition, opened, resolved, deleted.
	Kind      string `json:"kind"`
	UID       string `json:"uid,omitempty"`
	Resource  string `json:"resource"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	Text      string `json:"text"`
	// Level of an opened or resolved finding.
	Level string `json:"level,omitempty"`
	Check string `json:"check,omitempty"`
}

// maxEvents is the number of events of each kind one request returns.
const maxEvents = 2000

// events serves the cluster timeline: ?from= and ?until= (RFC3339), or
// ?since= (a duration, default 1h); ?namespace=.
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
	list, err := s.Store.Events(r.Context(), from, until, v.Get("namespace"), maxEvents+1)
	if err != nil {
		s.fail(w, err)
		return
	}
	result := make([]Event, 0, len(list))
	for i := range list {
		e := &list[i]
		ev := Event{
			At: e.At, Kind: e.Kind, UID: e.UID, Resource: formatGR(e.GVR.Group, e.GVR.Resource),
			Namespace: e.Namespace, Name: e.Name,
		}
		switch {
		case e.Condition != nil:
			c := e.Condition
			ev.Text = fmt.Sprintf("condition %s=%s %s", c.Type, c.Status, c.Reason)
			if c.Message != "" {
				ev.Text += ": " + c.Message
			}
			if c.Change == "removed" {
				ev.Text = "condition " + c.Type + " removed"
			}
		case e.Finding != nil:
			f := &e.Finding.Finding
			if s.Config != nil && s.Config.Ignored(f, e.At) != nil {
				continue
			}
			ev.Level, ev.Check, ev.Text = f.Level(), f.Check, f.Message
		case e.Kind == "deleted":
			ev.Text = "deleted"
		}
		result = append(result, ev)
	}
	// truncated: some kind had more events than returned, the oldest
	// events of the window may be missing.
	s.writeJSON(w, map[string]any{"from": from, "until": until, "events": result, "truncated": truncated(list)})
}

// truncated reports whether one kind of events reached maxEvents+1.
func truncated(list []store.Event) bool {
	n := map[string]int{}
	for _, e := range list {
		n[e.Kind]++
	}
	for _, c := range n {
		if c > maxEvents {
			return true
		}
	}
	return false
}
