// Package web serves a read-only web UI and a JSON API for the database of
// 'konmon run': findings, stored objects, their revisions and condition
// history. It never writes to the database; it talks to the cluster only
// to read the logs of a Pod (Server.Pods).
package web

import (
	"cmp"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/pmezard/go-difflib/difflib"
	"k8s.io/apimachinery/pkg/labels"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	"sigs.k8s.io/yaml"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/config"
	"github.com/guettli/konmon/internal/store"
)

//go:embed static
var static embed.FS

// Server serves the UI and the API.
type Server struct {
	Store *store.Store
	// Config holds ignore rules: findings they match are marked ignored.
	// nil: none.
	Config *config.Config
	// DB is the path of the database, shown in the UI.
	DB      string
	Version string
	// AllowAnyHost disables the check of the Host header (which blocks DNS
	// rebinding); set when listening on a non-loopback address on purpose.
	AllowAnyHost bool
	Log          *slog.Logger
	// Now returns the current time; time.Now if nil.
	Now func() time.Time
	// MaxConcurrent limits the API requests served at the same time (0:
	// no limit), so the UI inside konmon run cannot take its memory.
	MaxConcurrent int
	// Live: the server runs inside konmon run (the data is live).
	Live bool
	// Pods reads the logs of Pods from the cluster (and the Pods, to check
	// that they are the stored ones). nil: the UI shows no logs.
	Pods corev1client.PodsGetter

	// CrashLogs: show the stored crash logs (konmon run --store-crash-logs)
	// of Pods. konmon run shows them only with --web-logs: the UI is open
	// to whoever can port-forward to it.
	CrashLogs bool

	// SecretIdentities decrypt the stored data of Secrets (konmon web
	// --secrets-age-identity, loopback only). nil: the UI shows only when
	// the data changed, never keys or values; konmon run never has them.
	SecretIdentities []age.Identity

	// logSlots limits the log requests running at the same time; they do
	// not take the slots of MaxConcurrent (a slow cluster would block the
	// UI).
	logSlots chan struct{}
	// searchSlot: one search at a time (it scans the database, holding a
	// connection), not limited by limit, so pages stay responsive.
	searchSlot chan struct{}

	evidenceCache evidenceCache
}

// Handler returns the HTTP handler of the server.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	files, err := fs.Sub(static, "static")
	if err != nil {
		panic(err)
	}
	mux.Handle("GET /", http.FileServerFS(files))
	mux.HandleFunc("GET /api/summary", s.summary)
	mux.HandleFunc("GET /api/overview", s.overview)
	mux.HandleFunc("GET /api/findings", s.findings)
	mux.HandleFunc("GET /api/findings/history", s.findingsHistory)
	mux.HandleFunc("GET /api/resources", s.resources)
	mux.HandleFunc("GET /api/objects", s.objects)
	mux.HandleFunc("GET /api/objects/{uid}", s.object)
	mux.HandleFunc("GET /api/objects/{uid}/revisions/{rv}", s.revision)
	mux.HandleFunc("GET /api/objects/{uid}/at", s.objectAt)
	mux.HandleFunc("GET /api/changes", s.changes)
	mux.HandleFunc("GET /api/usage", s.usageReport)
	mux.HandleFunc("GET /api/usage/series", s.usageSeries)
	mux.HandleFunc("GET /api/volumes", s.volumes)
	mux.HandleFunc("GET /api/volumes/series", s.volumeSeries)
	mux.HandleFunc("GET /api/objects/{uid}/related", s.related)
	mux.HandleFunc("GET /api/objects/{uid}/usedby", s.usedBy)
	mux.HandleFunc("GET /api/objects/{uid}/bindings", s.bindings)
	mux.HandleFunc("GET /api/objects/{uid}/boundby", s.boundBy)
	mux.HandleFunc("GET /api/quotas", s.quotas)
	mux.HandleFunc("GET /api/objects/{uid}/referencedby", s.referencedBy)
	mux.HandleFunc("GET /api/objects/{uid}/volumes", s.statefulSetVolumes)
	mux.HandleFunc("GET /api/objects/{uid}/selectedby", s.selectedByHandler)
	mux.HandleFunc("GET /api/objects/{uid}/revisionpaths", s.revisionPaths)
	mux.HandleFunc("GET /api/findings/{id}/rules", s.rules)
	mux.HandleFunc("GET /api/evidence", s.evidence)
	mux.HandleFunc("GET /api/namespaces", s.namespaces)
	mux.HandleFunc("GET /api/pods", s.pods)
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("GET /api/images", s.images)
	mux.HandleFunc("GET /api/objects/{uid}/rollouts", s.rollouts)
	mux.HandleFunc("GET /api/nodes", s.nodes)
	mux.HandleFunc("GET /api/nodes/{name}", s.node)
	mux.HandleFunc("GET /api/nodes/{name}/drain", s.drainPods)
	mux.HandleFunc("GET /api/objects/{uid}/logs", s.podLogs)
	mux.HandleFunc("GET /api/objects/{uid}/crashlogs", s.crashLogs)
	mux.HandleFunc("GET /api/crashlogs", s.allCrashLogs)
	mux.HandleFunc("GET /api/search", s.search)
	mux.HandleFunc("GET /api/objects/{uid}/secretdata", s.secretData)
	mux.HandleFunc("GET /api/objects/{uid}/secretdata/{rv}", s.secretValue)
	s.logSlots = make(chan struct{}, maxLogRequests)
	s.searchSlot = make(chan struct{}, 1)
	return s.guard(s.limit(s.timed(mux)))
}

// slowRequest: API requests which take longer are logged.
var slowRequest = time.Second

// timed logs API requests slower than slowRequest: slow pages on big
// clusters show in the log. Inside limit: waiting for a slot is not
// counted.
func (s *Server) timed(next http.Handler) http.Handler {
	if s.Log == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		if d := time.Since(start); d > slowRequest && strings.HasPrefix(r.URL.Path, "/api/") {
			query := r.URL.RawQuery
			// The name of a key of a Secret.
			if strings.Contains(r.URL.Path, "/secretdata/") {
				query = ""
			}
			s.Log.Info("slow web request", "path", r.URL.Path, "query", query, "duration", d.Round(time.Millisecond))
		}
	})
}

// limitWait is how long an API request waits for a free slot before it
// fails with 503.
const limitWait = 30 * time.Second

// limit lets at most MaxConcurrent API requests run at a time; the others
// wait up to limitWait (or end when the client goes).
func (s *Server) limit(next http.Handler) http.Handler {
	if s.MaxConcurrent <= 0 {
		return next
	}
	slots := make(chan struct{}, s.MaxConcurrent)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") || isLogsPath(r.URL.Path) || r.URL.Path == "/api/search" {
			next.ServeHTTP(w, r)
			return
		}
		t := time.NewTimer(limitWait)
		defer t.Stop()
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			next.ServeHTTP(w, r)
		case <-t.C:
			http.Error(w, "busy: other requests are running, try again", http.StatusServiceUnavailable)
		case <-r.Context().Done():
		}
	})
}

// guard allows only GET and HEAD, and with a loopback listener only Host
// headers of loopback names: a web page of another site cannot read the
// API through DNS rebinding.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "read-only", http.StatusMethodNotAllowed)
			return
		}
		if !s.AllowAnyHost && !loopbackHost(r.Host) {
			http.Error(w, "konmon web answers only requests to localhost", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// loopbackHost reports whether the Host header names this machine.
func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// IsLoopbackAddr reports whether a listener's address is a loopback IP.
func IsLoopbackAddr(addr net.Addr) bool {
	tcp, ok := addr.(*net.TCPAddr)
	return ok && tcp.IP.IsLoopback()
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	if err := enc.Encode(v); err != nil && s.Log != nil {
		s.Log.Debug("write response", "err", err)
	}
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	// A request the client left (another page opened) is no failure.
	if s.Log != nil && !errors.Is(err, context.Canceled) {
		s.Log.Warn("web request failed", "err", err)
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

// Finding is a finding of the API.
type Finding struct {
	ID        int64             `json:"id"`
	Level     string            `json:"level"`
	Check     string            `json:"check"`
	Severity  string            `json:"severity"`
	Resource  string            `json:"resource,omitempty"`
	Kind      string            `json:"kind,omitempty"`
	Namespace string            `json:"namespace,omitempty"`
	Name      string            `json:"name,omitempty"`
	UID       string            `json:"uid,omitempty"`
	Key       string            `json:"key,omitempty"`
	Message   string            `json:"message"`
	Condition string            `json:"condition,omitempty"`
	Container string            `json:"container,omitempty"`
	Details   map[string]string `json:"details,omitempty"`
	Group     string            `json:"group,omitempty"`
	Since     time.Time         `json:"since,omitzero"`
	FirstSeen time.Time         `json:"firstSeen"`
	LastSeen  time.Time         `json:"lastSeen"`
	Resolved  time.Time         `json:"resolved,omitzero"`
	// Ignored names the ignore rule of --config which matches it.
	Ignored string `json:"ignored,omitempty"`
	// Opened7d: how often it was opened in the 7 days before (flapping);
	// only in the findings list.
	Opened7d int `json:"opened7d,omitempty"`
	// OpenedAt: the hours it was opened in, if more than once in the 7
	// days (at most 168: one flapping each minute is not 10k times); the
	// Findings page draws them as a strip.
	OpenedAt []time.Time `json:"openedAt,omitempty"`
}

func (s *Server) toFinding(r *store.FindingRow, now time.Time) Finding {
	f := &r.Finding
	j := Finding{
		ID: r.ID, Level: f.Level(), Check: f.Check, Severity: f.Severity,
		Kind: f.Kind, Namespace: f.Namespace, Name: f.Name, UID: f.UID, Key: f.Key,
		Message: f.Message, Condition: f.Condition, Container: f.Container, Details: f.Details,
		Group: f.Group, Since: f.Since, FirstSeen: r.FirstSeen, LastSeen: r.LastSeen, Resolved: r.ResolvedAt,
	}
	if f.GVR.Resource != "" {
		j.Resource = checks.FormatResource(f.GVR.GroupResource())
	}
	if s.Config != nil {
		if rule := s.Config.Ignored(f, now); rule != nil {
			j.Ignored = ruleText(rule)
		}
	}
	return j
}

func ruleText(r *config.IgnoreRule) string {
	if r.Source == "" {
		return r.Comment
	}
	return r.Source + ": " + r.Comment
}

type summary struct {
	DB      string    `json:"db"`
	Version string    `json:"version"`
	Now     time.Time `json:"now"`
	// Levels counts the open findings by level.
	Levels  map[string]int `json:"levels"`
	Objects int            `json:"objects"`
	Deleted int            `json:"deleted"`
	Types   int            `json:"types"`
	// LastSeen is the newest last_seen of a finding: when 'konmon run'
	// evaluated last (zero if there are no findings).
	LastSeen time.Time `json:"lastSeen,omitzero"`
	// LastWrite: when konmon run last stored a change (zero: never).
	LastWrite time.Time `json:"lastWrite,omitzero"`
	// Live: the UI runs inside konmon run.
	Live bool `json:"live,omitempty"`
	// Logs: the UI can show the logs of Pods (read from the cluster).
	Logs bool `json:"logs,omitempty"`
	// CrashLogs: the UI shows the stored crash logs (/api/crashlogs).
	CrashLogs bool `json:"crashLogs,omitempty"`
}

func (s *Server) summary(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	rows, err := s.Store.FindingsAt(r.Context(), now)
	if err != nil {
		s.fail(w, err)
		return
	}
	sum := summary{
		DB: s.DB, Version: s.Version, Now: now, Levels: map[string]int{}, Live: s.Live, Logs: s.Pods != nil,
		CrashLogs: s.CrashLogs,
	}
	for i := range rows {
		if s.Config != nil && s.Config.Ignored(&rows[i].Finding, now) != nil {
			continue
		}
		sum.Levels[rows[i].Finding.Level()]++
		if rows[i].LastSeen.After(sum.LastSeen) {
			sum.LastSeen = rows[i].LastSeen
		}
	}
	if sum.LastWrite, err = s.Store.LastWrite(r.Context()); err != nil {
		s.fail(w, err)
		return
	}
	counts, err := s.Store.ResourceCounts(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, c := range counts {
		sum.Objects += c.Objects
		sum.Deleted += c.Deleted
		if c.Objects > 0 {
			sum.Types++
		}
	}
	s.writeJSON(w, sum)
}

// findings returns the open findings, with ?since= (a duration like 24h)
// also those resolved since then, with ?at= (RFC3339, or a duration ago)
// those open at that time.
func (s *Server) findings(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	var rows []store.FindingRow
	var err error
	at := now
	if v := r.URL.Query().Get("at"); v != "" {
		var ok bool
		if at, ok = parseAt(v, now); !ok || at.After(now) {
			http.Error(w, "at: an RFC3339 time or a duration ago like 2h, not in the future", http.StatusBadRequest)
			return
		}
		rows, err = s.Store.FindingsAt(r.Context(), at)
	} else if v := r.URL.Query().Get("since"); v != "" {
		d, perr := time.ParseDuration(v)
		if perr != nil || d < 0 {
			http.Error(w, "since: a duration like 24h", http.StatusBadRequest)
			return
		}
		rows, err = s.Store.FindingsSince(r.Context(), now.Add(-d))
	} else {
		rows, err = s.Store.FindingsAt(r.Context(), now)
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	// ?q= (the header search, on each keystroke): only the findings with
	// every word in one of the fields the Findings page searches; ?limit= at
	// most so many. Without the 7-day counts then.
	words := strings.Fields(strings.ToLower(r.URL.Query().Get("q")))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	var opened map[string]int
	var openedHours map[string][]time.Time
	if len(words) == 0 {
		if opened, openedHours, err = s.Store.OpeningHours(r.Context(), at.Add(-7*24*time.Hour), at); err != nil {
			s.fail(w, err)
			return
		}
	}
	// ?uids=: only the findings of these objects (comma-separated).
	var uids map[string]bool
	if v := r.URL.Query().Get("uids"); v != "" {
		uids = map[string]bool{}
		for u := range strings.SplitSeq(v, ",") {
			uids[u] = true
		}
	}
	result := make([]Finding, 0, len(rows))
	stripped := map[string]bool{}
	for i := range rows {
		if uids != nil && !uids[rows[i].Finding.UID] {
			continue
		}
		if len(words) > 0 {
			fd := &rows[i].Finding
			// The fields the Findings page searches.
			text := strings.ToLower(strings.Join([]string{
				fd.Level(), fd.Check, fd.Namespace, fd.GVR.Resource + "." + fd.GVR.Group, fd.Kind, fd.Name, fd.Message, fd.Container, fd.Condition, fd.Key,
			}, "\x00"))
			if !allWords(text, words) {
				continue
			}
		}
		f := s.toFinding(&rows[i], at)
		// The search shows what needs attention, not what rules hide.
		if len(words) > 0 && f.Ignored != "" {
			continue
		}
		f.Opened7d = opened[rows[i].Key]
		// Once per key: with since= a key has a row per opening.
		if f.Opened7d > 1 && !stripped[rows[i].Key] {
			f.OpenedAt = openedHours[rows[i].Key]
			stripped[rows[i].Key] = true
		}
		result = append(result, f)
	}
	sortFindings(result)
	if limit > 0 && len(result) > limit {
		result = result[:limit]
	}
	oldest, err := s.Store.Oldest(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	// oldest: konmon has no data before it.
	s.writeJSON(w, map[string]any{"now": now, "at": at, "oldest": oldest, "findings": result})
}

// parseAt parses an RFC3339 time or a duration ago (2h).
func parseAt(v string, now time.Time) (time.Time, bool) {
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return now.Add(-d), true
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// Resource is a stored type with its number of objects.
type Resource struct {
	Resource string `json:"resource"` // resource.group
	Group    string `json:"group"`
	Name     string `json:"name"` // plural name
	Kind     string `json:"kind"`
	Objects  int    `json:"objects"`
	Deleted  int    `json:"deleted"`
}

func (s *Server) resources(w http.ResponseWriter, r *http.Request) {
	counts, err := s.Store.ResourceCounts(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	result := make([]Resource, 0, len(counts))
	for _, c := range counts {
		result = append(result, Resource{
			Resource: formatGR(c.Group, c.Resource), Group: c.Group, Name: c.Resource, Kind: c.Kind,
			Objects: c.Objects, Deleted: c.Deleted,
		})
	}
	s.writeJSON(w, result)
}

func formatGR(group, resource string) string {
	if group == "" {
		return resource
	}
	return resource + "." + group
}

// Object is a stored object without content.
type Object struct {
	UID        string    `json:"uid"`
	Resource   string    `json:"resource"`
	APIVersion string    `json:"apiVersion"`
	Kind       string    `json:"kind"`
	Namespace  string    `json:"namespace,omitempty"`
	Name       string    `json:"name"`
	FirstSeen  time.Time `json:"firstSeen"`
	UpdatedAt  time.Time `json:"updatedAt"`
	DeletedAt  time.Time `json:"deletedAt,omitzero"`
}

func toObject(o *store.ObjectRow) Object {
	apiVersion := o.GVR.Version
	if o.GVR.Group != "" {
		apiVersion = o.GVR.Group + "/" + o.GVR.Version
	}
	return Object{
		UID: o.UID, Resource: formatGR(o.GVR.Group, o.GVR.Resource), APIVersion: apiVersion, Kind: o.Kind,
		Namespace: o.Namespace, Name: o.Name, FirstSeen: o.FirstSeen, UpdatedAt: o.UpdatedAt, DeletedAt: o.DeletedAt,
	}
}

// objects lists stored objects: ?resource=resource.group, ?namespace=,
// ?q= (substring of name, namespace or kind), ?labels= (a label selector),
// ?contains= (text in the stored JSON), ?deleted=1, ?limit=.
func (s *Server) objects(w http.ResponseWriter, r *http.Request) {
	v := r.URL.Query()
	q := store.ObjectQuery{
		Namespace: v.Get("namespace"), Search: v.Get("q"), Deleted: v.Get("deleted") == "1",
		Sort: v.Get("sort"), Desc: v.Get("dir") == "desc", Contains: v.Get("contains"),
	}
	if l := v.Get("labels"); l != "" {
		sel, err := labels.Parse(l)
		if err != nil {
			http.Error(w, "labels: "+err.Error(), http.StatusBadRequest)
			return
		}
		q.Labels = sel
	}
	if res := v.Get("resource"); res != "" {
		q.Resource, q.Group, _ = strings.Cut(res, ".")
	}
	if l, err := strconv.Atoi(v.Get("limit")); err == nil && l > 0 {
		q.Limit = min(l, 20000)
	}
	rows, total, err := s.Store.ListObjects(r.Context(), q)
	if err != nil {
		s.fail(w, err)
		return
	}
	result := make([]Object, 0, len(rows))
	for i := range rows {
		result = append(result, toObject(&rows[i]))
	}
	s.writeJSON(w, map[string]any{"objects": result, "total": total, "totalCapped": total > store.MaxObjectCount})
}

// ConditionChange is a recorded change of a condition.
// CurrentCondition is a condition an object has now.
type CurrentCondition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason,omitempty"`
	Message            string `json:"message,omitempty"`
	LastTransitionTime string `json:"lastTransitionTime,omitempty"`
}

type ConditionChange struct {
	ObservedAt         time.Time `json:"observedAt"`
	Change             string    `json:"change"`
	Type               string    `json:"type"`
	Status             string    `json:"status"`
	Reason             string    `json:"reason,omitempty"`
	Message            string    `json:"message,omitempty"`
	LastTransitionTime string    `json:"lastTransitionTime,omitempty"`
}

// RevisionInfo is a stored revision without content.
type RevisionInfo struct {
	ResourceVersion string    `json:"resourceVersion"`
	ObservedAt      time.Time `json:"observedAt"`
}

type objectDetail struct {
	Object
	// Labels of the object; Selector: the Pods a Service,
	// PodDisruptionBudget or NetworkPolicy selects, as a label selector; "" for others.
	Labels   map[string]string `json:"labels,omitempty"`
	Selector string            `json:"selector,omitempty"`
	// SelectsAll: the (empty) selector selects every Pod of the namespace.
	SelectsAll bool `json:"selectsAll,omitempty"`
	// CreatedAt is metadata.creationTimestamp; zero if not known.
	CreatedAt  time.Time         `json:"createdAt,omitzero"`
	YAML       string            `json:"yaml"`
	Findings   []Finding         `json:"findings"`
	Conditions []ConditionChange `json:"conditions"`
	// Revisions are the newest maxRevisions, newest first, of
	// RevisionCount.
	Revisions     []RevisionInfo `json:"revisions"`
	RevisionCount int            `json:"revisionCount"`
	// Workload: the status line of a Deployment, StatefulSet or
	// DaemonSet; Containers: those of a Pod.
	Workload   *WorkloadStatus   `json:"workload,omitempty"`
	Job        *JobStatus        `json:"job,omitempty"`
	Autoscaler *AutoscalerStatus `json:"autoscaler,omitempty"`
	Budget     *DisruptionBudget `json:"budget,omitempty"`
	Binding    *BindingInfo      `json:"binding,omitempty"`
	CRD        *CRDInfo          `json:"crd,omitempty"`
	Quota      *QuotaInfo        `json:"quota,omitempty"`
	Limits     []LimitItem       `json:"limits,omitempty"`
	Webhooks   []Webhook         `json:"webhooks,omitempty"`
	APIService *APIServiceInfo   `json:"apiService,omitempty"`
	Claims     *StatefulClaims   `json:"claims,omitempty"`
	Route      *RouteInfo        `json:"route,omitempty"`
	Gateway    *GatewayInfo      `json:"gateway,omitempty"`
	Ingress    []IngressRule     `json:"ingress,omitempty"`
	Volume     *VolumeClaim      `json:"volume,omitempty"`
	Service    *ServicePorts     `json:"service,omitempty"`
	Containers []ContainerInfo   `json:"containers,omitempty"`
	// Logs: the logs of the (live) Pod can be read, /api/objects/{uid}/logs.
	Logs        bool         `json:"logs,omitempty"`
	Pod         *PodInfo     `json:"pod,omitempty"`
	ServiceInfo *ServiceInfo `json:"serviceInfo,omitempty"`
	// ConditionsNow: the conditions it has now (not pruned like the
	// history in Conditions).
	ConditionsNow []CurrentCondition `json:"conditionsNow,omitempty"`
}

// maxRevisions is the number of revisions the object page lists.
const maxRevisions = 200

func (s *Server) object(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := r.PathValue("uid")
	row, data, err := s.Store.ObjectByUID(ctx, uid)
	if err != nil {
		s.fail(w, err)
		return
	}
	now := s.now()
	d := objectDetail{Object: toObject(&row), Findings: []Finding{}, Conditions: []ConditionChange{}, Revisions: []RevisionInfo{}}
	d.YAML = toYAML(data)
	// A deleted StatefulSet's PVCs stay (whenDeleted Retain).
	d.Claims = statefulClaims(d.Resource, data)
	if d.DeletedAt.IsZero() {
		d.Workload = workloadStatus(d.Resource, data)
		d.Job = jobStatus(d.Resource, data)
		d.Autoscaler = autoscalerStatus(d.Resource, data)
		d.Budget = disruptionBudget(d.Resource, data)
		d.Quota = quotaInfo(d.Resource, data)
		d.Limits = limitRange(d.Resource, data)
		d.ServiceInfo = serviceInfo(d.Resource, data)
		if d.Volume, err = s.volumeClaim(ctx, d.Resource, data); err != nil {
			s.fail(w, err)
			return
		}
		if d.Resource == "services" {
			if d.Service, err = s.servicePorts(ctx, d.Namespace, data); err != nil {
				s.fail(w, err)
				return
			}
		}
		if d.Resource == "ingresses.networking.k8s.io" {
			if d.Ingress, err = s.ingressRules(ctx, d.Namespace, data); err != nil {
				s.fail(w, err)
				return
			}
		}
		if d.Binding, err = s.bindingInfo(ctx, d.Resource, d.Namespace, data); err != nil {
			s.fail(w, err)
			return
		}
		if d.CRD, err = s.crdInfo(ctx, d.Resource, data); err != nil {
			s.fail(w, err)
			return
		}
		if d.Webhooks, err = s.webhooks(ctx, d.Resource, data); err != nil {
			s.fail(w, err)
			return
		}
		if d.APIService, err = s.apiServiceInfo(ctx, d.Resource, data); err != nil {
			s.fail(w, err)
			return
		}
		if d.Route, err = s.routeInfo(ctx, d.Resource, d.Namespace, data); err != nil {
			s.fail(w, err)
			return
		}
		if d.Gateway, err = s.gatewayInfo(ctx, d.Resource, d.Namespace, data); err != nil {
			s.fail(w, err)
			return
		}
		if d.Resource == "pods" {
			d.Containers = podContainers(data)
			d.Logs = s.Pods != nil
			if d.Pod, err = s.podInfo(ctx, data); err != nil {
				s.fail(w, err)
				return
			}
		}
		now, err := s.Store.CurrentConditions(ctx, uid)
		if err != nil {
			s.fail(w, err)
			return
		}
		for _, c := range now {
			d.ConditionsNow = append(d.ConditionsNow, CurrentCondition{
				Type: c.Type, Status: c.Status, Reason: c.Reason, Message: c.Message, LastTransitionTime: c.LastTransitionTime,
			})
		}
	}
	var meta struct {
		Metadata struct {
			CreationTimestamp time.Time         `json:"creationTimestamp"`
			Labels            map[string]string `json:"labels"`
		} `json:"metadata"`
	}
	if json.Unmarshal(data, &meta) == nil {
		d.CreatedAt, d.Labels = meta.Metadata.CreationTimestamp, meta.Metadata.Labels
	}
	if sel, all, ok := podSelector(d.Resource, data); ok {
		d.Selector, d.SelectsAll = sel, all
	}
	findings, err := s.Store.FindingsOfObject(ctx, uid, time.Time{})
	if err != nil {
		s.fail(w, err)
		return
	}
	for i := range findings {
		d.Findings = append(d.Findings, s.toFinding(&findings[i], now))
	}
	history, err := s.Store.ConditionHistory(ctx, uid, time.Time{})
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, h := range history {
		d.Conditions = append(d.Conditions, ConditionChange{
			ObservedAt: h.ObservedAt, Change: h.Change, Type: h.Type, Status: h.Status,
			Reason: h.Reason, Message: h.Message, LastTransitionTime: h.LastTransitionTime,
		})
	}
	revs, total, err := s.Store.RevisionTimes(ctx, uid, maxRevisions)
	if err != nil {
		s.fail(w, err)
		return
	}
	d.RevisionCount = total
	for _, rv := range revs {
		d.Revisions = append(d.Revisions, RevisionInfo{ResourceVersion: rv.ResourceVersion, ObservedAt: rv.ObservedAt})
	}
	s.writeJSON(w, d)
}

func toYAML(data []byte) string {
	y, err := yaml.JSONToYAML(data)
	if err != nil {
		return string(data)
	}
	return string(y)
}

type revisionDetail struct {
	RevisionInfo
	YAML string `json:"yaml"`
	// Previous is the revision before; empty for the first one.
	Previous string `json:"previous,omitempty"`
	// Diff is a unified diff from the previous revision (from the older of
	// the two with ?base=).
	Diff string `json:"diff,omitempty"`
	// DeletedAt: for an object as of a time, the object is deleted since;
	// the diff goes to its last state.
	DeletedAt time.Time `json:"deletedAt,omitzero"`
}

// objectAt serves the stored revision of an object at ?t= (RFC3339): the
// newest observed at or before then, with a diff to the current object.
func (s *Server) objectAt(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := r.PathValue("uid")
	t, err := time.Parse(time.RFC3339, r.URL.Query().Get("t"))
	if err != nil {
		http.Error(w, "t: an RFC3339 time", http.StatusBadRequest)
		return
	}
	obj, current, err := s.Store.ObjectByUID(ctx, uid)
	if err != nil {
		s.fail(w, err)
		return
	}
	rowid, err := s.Store.RevisionBefore(ctx, uid, t)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "no revision stored at or before then (not seen yet, pruned, or the type keeps no revisions)", http.StatusNotFound)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	rev, err := s.Store.RevisionAt(ctx, uid, rowid)
	if err != nil {
		s.fail(w, err)
		return
	}
	d := revisionDetail{RevisionInfo: RevisionInfo{ResourceVersion: rev.ResourceVersion, ObservedAt: rev.ObservedAt}, YAML: toYAML(rev.Object)}
	target := "now"
	if !obj.DeletedAt.IsZero() {
		// The stored object is its last state.
		target = "deleted " + obj.DeletedAt.UTC().Format(time.RFC3339)
		d.DeletedAt = obj.DeletedAt
	}
	if d.Diff, err = diff(rev.Object, current, "resourceVersion "+rev.ResourceVersion, target); err != nil {
		s.fail(w, err)
		return
	}
	s.writeJSON(w, d)
}

// noisyFields change on every write and hide the real change in a diff.
var noisyFields = []string{"resourceVersion", "managedFields", "generation"}

// revision serves a revision with a diff to the one before, or with
// ?base= (a resource version) to that one.
func (s *Server) revision(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid, rv := r.PathValue("uid"), r.PathValue("rv")
	var cur, prev *store.Revision
	var err error
	if base := r.URL.Query().Get("base"); base != "" {
		rowid, err := s.Store.RevisionRowID(ctx, uid, rv)
		if err != nil {
			s.fail(w, err)
			return
		}
		baseRow, err := s.Store.RevisionRowID(ctx, uid, base)
		if err != nil {
			s.fail(w, err)
			return
		}
		if cur, err = s.Store.RevisionAt(ctx, uid, rowid); err != nil {
			s.fail(w, err)
			return
		}
		if prev, err = s.Store.RevisionAt(ctx, uid, baseRow); err != nil {
			s.fail(w, err)
			return
		}
	} else if cur, prev, err = s.Store.RevisionWithPrevious(ctx, uid, rv); err != nil {
		s.fail(w, err)
		return
	}
	d := revisionDetail{RevisionInfo: RevisionInfo{ResourceVersion: rv, ObservedAt: cur.ObservedAt}, YAML: toYAML(cur.Object)}
	if prev != nil {
		d.Previous = prev.ResourceVersion
		// Always from the older to the newer one.
		older, newer := prev, cur
		if prev.ObservedAt.After(cur.ObservedAt) {
			older, newer = cur, prev
		}
		d.Diff, err = diff(older.Object, newer.Object, "resourceVersion "+older.ResourceVersion, "resourceVersion "+newer.ResourceVersion)
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	s.writeJSON(w, d)
}

// diff returns a unified diff of two versions of an object as YAML,
// without the fields which change on every write; nameA and nameB label
// them.
func diff(a, b []byte, nameA, nameB string) (string, error) {
	ya, err := quietYAML(a)
	if err != nil {
		return "", err
	}
	yb, err := quietYAML(b)
	if err != nil {
		return "", err
	}
	return difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A: difflib.SplitLines(ya), B: difflib.SplitLines(yb),
		FromFile: nameA, ToFile: nameB, Context: 3,
	})
}

func quietYAML(data []byte) (string, error) {
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return "", fmt.Errorf("decode revision: %w", err)
	}
	if md, ok := obj["metadata"].(map[string]any); ok {
		for _, f := range noisyFields {
			delete(md, f)
		}
	}
	y, err := yaml.Marshal(obj)
	return string(y), err
}

// sortFindings orders findings like the text output: by level (CRIT
// first), then namespace, resource, name.
func sortFindings(fs []Finding) {
	rank := map[string]int{"CRIT": 0, "UNKNOWN": 1, "WARN": 2, "INFO": 3}
	slices.SortFunc(fs, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(rank[a.Level], rank[b.Level]), cmp.Compare(a.Namespace, b.Namespace),
			cmp.Compare(a.Resource, b.Resource), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Check, b.Check))
	})
}

// HistoryPoint is the number of open findings per level at a time.
type HistoryPoint struct {
	At     time.Time      `json:"at"`
	Levels map[string]int `json:"levels"`
}

// findingsHistory serves the number of open findings per level (not those
// of ignore rules) over ?since= (default 24h), in 60 steps.
func (s *Server) findingsHistory(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	window := 24 * time.Hour
	if v := r.URL.Query().Get("since"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 || d > 31*24*time.Hour {
			http.Error(w, "since: a duration up to 744h", http.StatusBadRequest)
			return
		}
		window = d
	}
	from := now.Add(-window)
	rows, err := s.Store.FindingsSince(r.Context(), from)
	if err != nil {
		s.fail(w, err)
		return
	}
	// Rules without until match at all times: they are evaluated once per
	// finding, not at every step.
	timed := false
	if s.Config != nil {
		for _, rule := range s.Config.Ignore {
			timed = timed || rule.Until != ""
		}
	}
	ignoredNow := make([]bool, len(rows))
	if s.Config != nil && !timed {
		for j := range rows {
			ignoredNow[j] = s.Config.Ignored(&rows[j].Finding, now) != nil
		}
	}
	const steps = 60
	points := make([]HistoryPoint, 0, steps+1)
	for i := range steps + 1 {
		at := from.Add(window * time.Duration(i) / steps)
		p := HistoryPoint{At: at, Levels: map[string]int{}}
		for j := range rows {
			f := &rows[j]
			if f.FirstSeen.After(at) || !f.ResolvedAt.IsZero() && !f.ResolvedAt.After(at) || ignoredNow[j] {
				continue
			}
			if timed && s.Config.Ignored(&f.Finding, at) != nil {
				continue
			}
			p.Levels[f.Finding.Level()]++
		}
		points = append(points, p)
	}
	oldest, err := s.Store.Oldest(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	// oldest: no data before it (the counts there are not known).
	s.writeJSON(w, map[string]any{"points": points, "oldest": oldest})
}

// allWords: every word is in text.
func allWords(text string, words []string) bool {
	for _, w := range words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}
