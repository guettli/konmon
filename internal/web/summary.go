package web

import (
	"encoding/json"
	"time"

	corev1 "k8s.io/api/core/v1"
)

// WorkloadStatus is the state of a Deployment, StatefulSet or DaemonSet
// in one line: how many Pods are wanted, ready, updated, available.
type WorkloadStatus struct {
	Desired   int32 `json:"desired"`
	Ready     int32 `json:"ready"`
	Updated   int32 `json:"updated"`
	Available int32 `json:"available"`
	// Stale: the controller has not seen the newest spec yet
	// (observedGeneration < generation): the numbers are of the old one.
	Stale bool `json:"stale,omitempty"`
	// Problems: conditions which are not as they should be, e.g.
	// "Progressing=False ProgressDeadlineExceeded: ...".
	Problems []string `json:"problems,omitempty"`
}

// ContainerInfo is one container of a Pod, like kubectl describe shows it.
type ContainerInfo struct {
	Name string `json:"name"`
	// Type: init, sidecar (an init container which keeps running) or
	// container.
	Type     string `json:"type"`
	Image    string `json:"image"`
	Ready    bool   `json:"ready"`
	Restarts int32  `json:"restarts"`
	// State now: "running", "waiting: CrashLoopBackOff", "terminated:
	// Completed (exit 0)"; Since: when it entered it.
	State string `json:"state"`
	// Problem: the state is not as it should be: waiting for a bad reason
	// (not ContainerCreating or PodInitializing), terminated with an exit
	// code other than 0, a sidecar terminated.
	Problem bool      `json:"problem,omitempty"`
	Since   time.Time `json:"since,omitzero"`
	// Last: the last termination (reason, exit code) and when.
	Last   string    `json:"last,omitempty"`
	LastAt time.Time `json:"lastAt,omitzero"`
	// Requests and limits as in the spec ("" if none).
	CPURequest    string `json:"cpuRequest,omitempty"`
	MemoryRequest string `json:"memoryRequest,omitempty"`
	CPULimit      string `json:"cpuLimit,omitempty"`
	MemoryLimit   string `json:"memoryLimit,omitempty"`
}

// workloadStatus summarizes a stored Deployment, StatefulSet or DaemonSet;
// nil for other kinds.
func workloadStatus(resource string, data []byte) *WorkloadStatus {
	var obj struct {
		Metadata struct {
			Generation int64 `json:"generation"`
		} `json:"metadata"`
		Spec struct {
			Replicas *int32 `json:"replicas"`
		} `json:"spec"`
		Status struct {
			ObservedGeneration int64 `json:"observedGeneration"`
			Replicas           int32 `json:"replicas"`
			ReadyReplicas      int32 `json:"readyReplicas"`
			UpdatedReplicas    int32 `json:"updatedReplicas"`
			AvailableReplicas  int32 `json:"availableReplicas"`
			// DaemonSet
			DesiredNumberScheduled int32 `json:"desiredNumberScheduled"`
			NumberReady            int32 `json:"numberReady"`
			UpdatedNumberScheduled int32 `json:"updatedNumberScheduled"`
			NumberAvailable        int32 `json:"numberAvailable"`
			Conditions             []struct {
				Type    string `json:"type"`
				Status  string `json:"status"`
				Reason  string `json:"reason"`
				Message string `json:"message"`
			} `json:"conditions"`
		} `json:"status"`
	}
	if json.Unmarshal(data, &obj) != nil {
		return nil
	}
	st := obj.Status
	ws := &WorkloadStatus{Stale: st.ObservedGeneration < obj.Metadata.Generation}
	switch resource {
	case "deployments.apps", "statefulsets.apps":
		ws.Desired = 1
		if obj.Spec.Replicas != nil {
			ws.Desired = *obj.Spec.Replicas
		}
		ws.Ready, ws.Updated, ws.Available = st.ReadyReplicas, st.UpdatedReplicas, st.AvailableReplicas
	case "daemonsets.apps":
		ws.Desired, ws.Ready, ws.Updated, ws.Available = st.DesiredNumberScheduled, st.NumberReady, st.UpdatedNumberScheduled, st.NumberAvailable
	default:
		return nil
	}
	for _, c := range st.Conditions {
		// Healthy: Available and Progressing True; ReplicaFailure False.
		// A paused Deployment is Progressing=Unknown on purpose.
		bad := (c.Type == "ReplicaFailure" && c.Status == "True") ||
			((c.Type == "Available" || c.Type == "Progressing") && c.Status != "True" && c.Reason != "DeploymentPaused")
		if bad {
			p := c.Type + "=" + c.Status
			if c.Reason != "" {
				p += " " + c.Reason
			}
			if c.Message != "" {
				p += ": " + c.Message
			}
			ws.Problems = append(ws.Problems, p)
		}
	}
	return ws
}

// podContainers lists the containers of a stored Pod with their state.
func podContainers(data []byte) []ContainerInfo {
	var p corev1.Pod
	if json.Unmarshal(data, &p) != nil {
		return nil
	}
	statusOf := map[string]corev1.ContainerStatus{}
	for _, cs := range p.Status.InitContainerStatuses {
		statusOf["init/"+cs.Name] = cs
	}
	for _, cs := range p.Status.ContainerStatuses {
		statusOf["main/"+cs.Name] = cs
	}
	var result []ContainerInfo
	add := func(c *corev1.Container, typ, key string) {
		ci := ContainerInfo{Name: c.Name, Type: typ, Image: c.Image, State: "not started"}
		if q, ok := c.Resources.Requests[corev1.ResourceCPU]; ok {
			ci.CPURequest = q.String()
		}
		if q, ok := c.Resources.Requests[corev1.ResourceMemory]; ok {
			ci.MemoryRequest = q.String()
		}
		if q, ok := c.Resources.Limits[corev1.ResourceCPU]; ok {
			ci.CPULimit = q.String()
		}
		if q, ok := c.Resources.Limits[corev1.ResourceMemory]; ok {
			ci.MemoryLimit = q.String()
		}
		if cs, ok := statusOf[key]; ok {
			ci.Ready, ci.Restarts = cs.Ready, cs.RestartCount
			switch s := cs.State; {
			case s.Running != nil:
				ci.State, ci.Since = "running", s.Running.StartedAt.Time
			case s.Waiting != nil:
				ci.Problem = s.Waiting.Reason != "" && s.Waiting.Reason != "ContainerCreating" && s.Waiting.Reason != "PodInitializing"
				ci.State = "waiting"
				if s.Waiting.Reason != "" {
					ci.State += ": " + s.Waiting.Reason
				}
			case s.Terminated != nil:
				ci.State, ci.Since = "terminated: "+termination(s.Terminated), s.Terminated.FinishedAt.Time
				ci.Problem = s.Terminated.ExitCode != 0 || typ == "sidecar"
			}
			if t := cs.LastTerminationState.Terminated; t != nil {
				ci.Last, ci.LastAt = termination(t), t.FinishedAt.Time
			}
		}
		result = append(result, ci)
	}
	for i := range p.Spec.InitContainers {
		c := &p.Spec.InitContainers[i]
		typ := "init"
		if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			typ = "sidecar"
		}
		add(c, typ, "init/"+c.Name)
	}
	for i := range p.Spec.Containers {
		add(&p.Spec.Containers[i], "container", "main/"+p.Spec.Containers[i].Name)
	}
	return result
}

// termination: "OOMKilled (exit 137)", "Completed (exit 0)".
func termination(t *corev1.ContainerStateTerminated) string {
	reason := t.Reason
	if reason == "" {
		reason = "terminated"
	}
	return reason + " (exit " + itoa(t.ExitCode) + ")"
}

// JobStatus is the state of a Job or CronJob in one line.
type JobStatus struct {
	// Job: Pods running, succeeded and failed, of Completions.
	Active      int32 `json:"active"`
	Succeeded   int32 `json:"succeeded"`
	Failed      int32 `json:"failed"`
	Completions int32 `json:"completions,omitempty"`
	// Done: "Complete" or "Failed" with the reason ("" while it runs).
	Done string `json:"done,omitempty"`
	// CronJob: the schedule, suspended, when it last started a Job and
	// when one last succeeded.
	Schedule       string    `json:"schedule,omitempty"`
	Suspended      bool      `json:"suspended,omitempty"`
	LastSchedule   time.Time `json:"lastSchedule,omitzero"`
	LastSuccessful time.Time `json:"lastSuccessful,omitzero"`
}

// jobStatus summarizes a stored Job or CronJob; nil for other kinds.
func jobStatus(resource string, data []byte) *JobStatus {
	var obj struct {
		Spec struct {
			Completions *int32 `json:"completions"`
			Schedule    string `json:"schedule"`
			Suspend     *bool  `json:"suspend"`
		} `json:"spec"`
		Status struct {
			Active             json.RawMessage `json:"active"`
			Succeeded          int32           `json:"succeeded"`
			Failed             int32           `json:"failed"`
			LastScheduleTime   time.Time       `json:"lastScheduleTime"`
			LastSuccessfulTime time.Time       `json:"lastSuccessfulTime"`
			Conditions         []struct {
				Type   string `json:"type"`
				Status string `json:"status"`
				Reason string `json:"reason"`
			} `json:"conditions"`
		} `json:"status"`
	}
	if json.Unmarshal(data, &obj) != nil {
		return nil
	}
	js := &JobStatus{Suspended: obj.Spec.Suspend != nil && *obj.Spec.Suspend}
	switch resource {
	case "jobs.batch":
		// status.active of a Job is a number.
		_ = json.Unmarshal(obj.Status.Active, &js.Active)
		js.Succeeded, js.Failed = obj.Status.Succeeded, obj.Status.Failed
		if obj.Spec.Completions != nil {
			js.Completions = *obj.Spec.Completions
		}
		// Since 1.30 SuccessCriteriaMet and FailureTarget come first,
		// Complete and Failed once the Pods have terminated.
		final := map[string]string{"Complete": "Complete", "Failed": "Failed", "SuccessCriteriaMet": "Complete", "FailureTarget": "Failed"}
		for _, c := range obj.Status.Conditions {
			if word, ok := final[c.Type]; ok && c.Status == "True" && (js.Done == "" || c.Type == "Complete" || c.Type == "Failed") {
				js.Done = word
				if c.Reason != "" {
					js.Done += " (" + c.Reason + ")"
				}
			}
		}
	case "cronjobs.batch":
		// status.active of a CronJob is a list of Jobs.
		var active []json.RawMessage
		_ = json.Unmarshal(obj.Status.Active, &active)
		js.Active = int32(len(active)) //nolint:gosec // a handful of Jobs
		js.Schedule = obj.Spec.Schedule
		js.LastSchedule, js.LastSuccessful = obj.Status.LastScheduleTime, obj.Status.LastSuccessfulTime
	default:
		return nil
	}
	return js
}
