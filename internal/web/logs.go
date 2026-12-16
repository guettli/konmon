package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/guettli/konmon/internal/podlogs"
)

// Limits of /api/objects/{uid}/logs.
const (
	defaultLogLines = 200
	maxLogLines     = 5000
	maxLogBytes     = 1 << 20
	logTimeout      = 10 * time.Second
	maxLogRequests  = 2
	logSlotWait     = 3 * time.Second
)

// Logs is the end of the logs of a container of a Pod, read from the
// cluster, with the containers of the Pod now.
type Logs struct {
	Containers []LogContainer `json:"containers"`
	Container  string         `json:"container"`
	Previous   bool           `json:"previous,omitempty"`
	Lines      int            `json:"lines"`
	// Timestamps: each line starts with the RFC3339 time the container
	// runtime received it.
	Timestamps bool `json:"timestamps,omitempty"`
	// Logs is empty with Message set: there are none (not started).
	Logs    string `json:"logs"`
	Message string `json:"message,omitempty"`
	// Truncated: longer than maxLogBytes, the front was cut.
	Truncated bool `json:"truncated,omitempty"`
}

// LogContainer is a container of the Pod in the cluster.
type LogContainer struct {
	Name string `json:"name"`
	// Type: init, sidecar, container, ephemeral.
	Type     string `json:"type"`
	Restarts int32  `json:"restarts"`
	// Started: it ran, so it has logs. Previous: it has a previous
	// instance (restarted), whose logs are kept until the next restart.
	Started  bool `json:"started"`
	Previous bool `json:"previous,omitempty"`
}

// isLogsPath: /api/objects/{uid}/logs, limited by logSlots, not by limit.
func isLogsPath(path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/objects/")
	return ok && strings.Count(rest, "/") == 1 && strings.HasSuffix(rest, "/logs")
}

// podLogs serves the last ?lines= lines of the logs of ?container= (default:
// the one which failed, else the first) of a live Pod, ?previous=1: of its
// previous instance, ?timestamps=1: with the time of each line. They are
// read from the cluster: konmon does not store logs. Only with Server.Pods.
func (s *Server) podLogs(w http.ResponseWriter, r *http.Request) {
	if s.Pods == nil {
		http.Error(w, "logs are off: start konmon web with --logs (konmon run with --web-logs)", http.StatusNotFound)
		return
	}
	ctx := r.Context()
	row, _, err := s.Store.ObjectByUID(ctx, r.PathValue("uid"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if row.GVR.Group != "" || row.GVR.Resource != "pods" {
		http.Error(w, "logs: not a Pod", http.StatusNotFound)
		return
	}
	if !row.DeletedAt.IsZero() {
		http.Error(w, "the Pod is gone; konmon does not store logs", http.StatusNotFound)
		return
	}
	q := r.URL.Query()
	lines := defaultLogLines
	if v := q.Get("lines"); v != "" {
		if lines, err = strconv.Atoi(v); err != nil || lines < 1 || lines > maxLogLines {
			http.Error(w, "lines: 1 to "+strconv.Itoa(maxLogLines), http.StatusBadRequest)
			return
		}
	}
	// Wait a little: a request the browser aborted (another container
	// chosen) may still hold its slot.
	wait := time.NewTimer(logSlotWait)
	defer wait.Stop()
	select {
	case s.logSlots <- struct{}{}:
		defer func() { <-s.logSlots }()
	case <-wait.C:
		http.Error(w, "busy: other logs are being read, try again", http.StatusTooManyRequests)
		return
	case <-ctx.Done():
		return
	}
	ctx, cancel := context.WithTimeout(ctx, logTimeout)
	defer cancel()
	// The Pod in the cluster must be this one: not one recreated with the
	// same name, nor one of another cluster (a copied database).
	pod, err := s.Pods.Pods(row.Namespace).Get(ctx, row.Name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		http.Error(w, "the Pod is gone from the cluster; konmon does not store logs", http.StatusNotFound)
		return
	case err != nil:
		s.logFail(w, err)
		return
	case string(pod.UID) != row.UID:
		http.Error(w, "the Pod "+row.Namespace+"/"+row.Name+" in the cluster is another one (UID "+string(pod.UID)+
			"): it was recreated, or the database is of another cluster", http.StatusConflict)
		return
	}
	result := Logs{Containers: logContainers(pod), Lines: lines, Previous: q.Get("previous") == "1", Timestamps: q.Get("timestamps") == "1"}
	result.Container = q.Get("container")
	if result.Container == "" {
		result.Container = defaultContainer(pod, result.Containers)
	}
	var c *LogContainer
	for i := range result.Containers {
		if result.Containers[i].Name == result.Container {
			c = &result.Containers[i]
		}
	}
	switch {
	case c == nil:
		http.Error(w, "logs: the Pod has no container "+strconv.Quote(result.Container), http.StatusNotFound)
		return
	case result.Previous && !c.Previous:
		result.Message = "The container has no previous instance: it did not restart."
	case !result.Previous && !c.Started:
		result.Message = "The container has not started: it has no logs."
	default:
		n := int64(lines)
		opts := &corev1.PodLogOptions{Container: result.Container, Previous: result.Previous, TailLines: &n, Timestamps: result.Timestamps}
		text, cut, err := podlogs.Tail(ctx, s.Pods, row.Namespace, row.Name, opts, maxLogBytes)
		if err != nil {
			s.logFail(w, err)
			return
		}
		result.Truncated = cut || len(text) > maxLogBytes
		result.Logs = podlogs.Truncate(text, maxLogBytes, cut)
	}
	s.writeJSON(w, result)
}

// logContainers lists the containers of a Pod: init and sidecar containers
// first (they start first), then the main and ephemeral ones.
func logContainers(pod *corev1.Pod) []LogContainer {
	status := map[string]corev1.ContainerStatus{}
	for _, list := range [][]corev1.ContainerStatus{
		pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses, pod.Status.EphemeralContainerStatuses,
	} {
		for _, cs := range list {
			status[cs.Name] = cs
		}
	}
	var result []LogContainer
	add := func(name, typ string) {
		c := LogContainer{Name: name, Type: typ}
		if cs, ok := status[name]; ok {
			c.Restarts = cs.RestartCount
			// A terminated state without a container ID (the status of a
			// lost Pod, ContainerStatusUnknown) has no logs.
			c.Previous = ran(cs.LastTerminationState.Terminated)
			c.Started = cs.State.Running != nil || ran(cs.State.Terminated) || c.Previous
		}
		result = append(result, c)
	}
	for i := range pod.Spec.InitContainers {
		c := &pod.Spec.InitContainers[i]
		typ := "init"
		if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			typ = "sidecar"
		}
		add(c.Name, typ)
	}
	for i := range pod.Spec.Containers {
		add(pod.Spec.Containers[i].Name, "container")
	}
	for i := range pod.Spec.EphemeralContainers {
		add(pod.Spec.EphemeralContainers[i].Name, "ephemeral")
	}
	return result
}

func ran(t *corev1.ContainerStateTerminated) bool {
	return t != nil && t.ContainerID != ""
}

// defaultContainer: the one which failed (like the logs annotation of
// alerts), else the first main container.
func defaultContainer(pod *corev1.Pod, containers []LogContainer) string {
	if name := podlogs.PickContainer(pod); name != "" {
		return name
	}
	for _, c := range containers {
		if c.Type == "container" {
			return c.Name
		}
	}
	return ""
}

// logFail answers an error of the API server with its status (403: no get
// on pods/log) and message; 502 for its server errors, 400 and 401.
func (s *Server) logFail(w http.ResponseWriter, err error) {
	var status apierrors.APIStatus
	if errors.As(err, &status) && status.Status().Code >= 400 {
		code := int(status.Status().Code)
		// 400: the kubelet has no such logs (the previous instance was
		// removed); 401: the kubelet refused the API server (not this
		// client); 5xx: the cluster failed. None is the fault of the
		// request, which was checked against the Pod.
		if code >= 500 || code == http.StatusUnauthorized || code == http.StatusBadRequest {
			code = http.StatusBadGateway
		}
		http.Error(w, err.Error(), code)
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		http.Error(w, "logs: the cluster did not answer in "+logTimeout.String(), http.StatusGatewayTimeout)
		return
	}
	s.fail(w, err)
}

// CrashLog is the end of the logs of a container instance which failed,
// stored by konmon run --store-crash-logs.
type CrashLog struct {
	Container    string    `json:"container"`
	RestartCount int32     `json:"restartCount"`
	FinishedAt   time.Time `json:"finishedAt,omitzero"`
	Reason       string    `json:"reason,omitempty"`
	ExitCode     int32     `json:"exitCode"`
	FetchedAt    time.Time `json:"fetchedAt"`
	Logs         string    `json:"logs"`
	// Error: why the logs could not be read.
	Error string `json:"error,omitempty"`
}

// crashLogs serves the stored crash logs of a Pod (also of a deleted one),
// newest first. Only with Server.CrashLogs.
func (s *Server) crashLogs(w http.ResponseWriter, r *http.Request) {
	if !s.CrashLogs {
		http.Error(w, "crash logs are not shown: konmon run shows them only with --web-logs", http.StatusNotFound)
		return
	}
	rows, err := s.Store.CrashLogs(r.Context(), r.PathValue("uid"))
	if err != nil {
		s.fail(w, err)
		return
	}
	result := make([]CrashLog, 0, len(rows))
	for i := range rows {
		c := &rows[i]
		result = append(result, CrashLog{
			Container: c.Container, RestartCount: c.RestartCount, FinishedAt: c.FinishedAt, Reason: c.Reason,
			ExitCode: c.ExitCode, FetchedAt: c.FetchedAt, Logs: c.Logs, Error: c.Error,
		})
	}
	s.writeJSON(w, result)
}

// CrashLogEntry is a stored crash log in the list of all, without its logs
// (they may hold secrets; the Pod page shows them one by one).
type CrashLogEntry struct {
	UID          string    `json:"uid"`
	Namespace    string    `json:"namespace"`
	Pod          string    `json:"pod"`
	Container    string    `json:"container"`
	RestartCount int32     `json:"restartCount"`
	FinishedAt   time.Time `json:"finishedAt,omitzero"`
	Reason       string    `json:"reason,omitempty"`
	ExitCode     int32     `json:"exitCode"`
	FetchedAt    time.Time `json:"fetchedAt"`
	// Owner: the workload of the Pod (Kind/name), empty if unknown.
	Owner string `json:"owner,omitempty"`
	// HasLogs: the logs were read; else Error says why not.
	HasLogs bool   `json:"hasLogs"`
	Error   string `json:"error,omitempty"`
}

// crashLogsList limits: the default and the most rows of /api/crashlogs.
const (
	crashLogsDefault = 500
	crashLogsMax     = 5000
)

// allCrashLogs serves the newest stored crash logs of all Pods (or of
// ?namespace=, of the Pods of the workload or controller ?owner=Kind/name
// in it), at most ?limit=, without their logs. Only with
// Server.CrashLogs.
func (s *Server) allCrashLogs(w http.ResponseWriter, r *http.Request) {
	if !s.CrashLogs {
		http.Error(w, "crash logs are not shown: konmon run shows them only with --web-logs", http.StatusNotFound)
		return
	}
	limit := crashLogsDefault
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			http.Error(w, "limit: a positive number", http.StatusBadRequest)
			return
		}
		limit = min(n, crashLogsMax)
	}
	namespace, owner := r.URL.Query().Get("namespace"), r.URL.Query().Get("owner")
	if owner != "" && namespace == "" {
		http.Error(w, "owner needs namespace", http.StatusBadRequest)
		return
	}
	rows, err := s.Store.ListCrashLogs(r.Context(), namespace, owner, limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	result := make([]CrashLogEntry, 0, len(rows))
	for i := range rows {
		c := &rows[i]
		result = append(result, CrashLogEntry{
			UID: c.UID, Namespace: c.Namespace, Pod: c.Pod, Container: c.Container, RestartCount: c.RestartCount,
			FinishedAt: c.FinishedAt, Reason: c.Reason, ExitCode: c.ExitCode, FetchedAt: c.FetchedAt,
			HasLogs: c.HasLogs, Error: c.Error, Owner: c.Owner,
		})
	}
	s.writeJSON(w, result)
}
