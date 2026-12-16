// Package crashlogs keeps the last log lines of container instances which
// failed (konmon run --store-crash-logs): the kubelet keeps the logs of
// only the previous instance of a container, and none after the Pod is
// deleted, so "why did it crash at 03:00?" has no answer later. konmon
// reads them once, when it sees the instance end, and stores them.
//
// Pods are observed on the watch path (Observe, never blocking); the logs
// are read by Run, rate limited, from a bounded queue: a burst of crashes
// (a broken rollout on a big cluster) drops reads instead of piling up
// API requests.
package crashlogs

import (
	"context"
	"log/slog"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/guettli/konmon/internal/podlogs"
	"github.com/guettli/konmon/internal/store"
)

// Defaults of Collector.
const (
	DefaultLines    = 100
	DefaultMaxBytes = 16 << 10
	DefaultRate     = 5
	// queueSize: crashes waiting to be read; more are dropped.
	queueSize = 256
	// perContainerEvery: a container which crash-loops is read at most
	// this often (its instances in between are skipped).
	perContainerEvery = 10 * time.Minute
	fetchTimeout      = 10 * time.Second
)

// Collector reads and stores the logs of failed container instances.
type Collector struct {
	Client corev1client.PodsGetter
	Store  *store.Store
	// Lines and MaxBytes bound the logs of an instance.
	Lines, MaxBytes int
	// Rate: reads per second at most.
	Rate float64
	Log  *slog.Logger
	// Now returns the current time; time.Now if nil.
	Now func() time.Time

	once  sync.Once
	queue chan job
	mu    sync.Mutex
	// seen: container IDs queued or stored; last: when a container
	// (pod uid/name) was last queued.
	seen    map[string]bool
	last    map[string]time.Time
	dropped int
}

type job struct {
	log store.CrashLog
}

func (c *Collector) init() {
	c.once.Do(func() {
		c.queue = make(chan job, queueSize)
		c.seen = map[string]bool{}
		c.last = map[string]time.Time{}
	})
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Observe looks at a Pod of the watch and queues the reading of the logs
// of its failed container instances which are not read yet. It does not
// block.
func (c *Collector) Observe(obj *unstructured.Unstructured) {
	c.init()
	var pod corev1.Pod
	if runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &pod) != nil {
		return
	}
	for _, j := range failed(&pod) {
		c.enqueue(j)
	}
}

// failed returns the failed instances of the containers of a Pod whose
// logs the kubelet still has: the previous instance of a restarted
// container (lastState), or the current one if it ended (a Pod which does
// not restart it, like a failed Job's). An instance without container ID
// never ran or is lost: no logs.
func failed(pod *corev1.Pod) []job {
	var result []job
	add := func(cs *corev1.ContainerStatus, t *corev1.ContainerStateTerminated) {
		if t == nil || t.ContainerID == "" || (t.ExitCode == 0 && t.Reason != "OOMKilled") {
			return
		}
		result = append(result, job{log: store.CrashLog{
			UID: string(pod.UID), Namespace: pod.Namespace, Pod: pod.Name, Container: cs.Name,
			ContainerID: t.ContainerID, RestartCount: cs.RestartCount, FinishedAt: t.FinishedAt.Time,
			Reason: t.Reason, ExitCode: t.ExitCode,
		}})
	}
	for _, list := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for i := range list {
			cs := &list[i]
			add(cs, cs.State.Terminated)
			add(cs, cs.LastTerminationState.Terminated)
		}
	}
	return result
}

func (c *Collector) enqueue(j job) {
	now := c.now()
	key := j.log.UID + "/" + j.log.Container
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen[j.log.ContainerID] {
		return
	}
	if t, ok := c.last[key]; ok && now.Sub(t) < perContainerEvery {
		// Crash loop: this instance is skipped (not marked seen: a later
		// look may still read it, if it is still the previous one).
		return
	}
	select {
	case c.queue <- j:
		c.seen[j.log.ContainerID] = true
		c.last[key] = now
	default:
		c.dropped++
		if c.dropped == 1 || c.dropped%100 == 0 {
			c.log().Warn("too many crashed containers at once: their logs are not stored", "dropped", c.dropped)
		}
	}
}

func (c *Collector) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

// Run reads the queued logs until ctx ends. It loads the container IDs
// stored already first, so a restart of konmon does not read them again.
func (c *Collector) Run(ctx context.Context) error {
	c.init()
	ids, err := c.Store.CrashLogIDs(ctx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	for id := range ids {
		c.seen[id] = true
	}
	c.mu.Unlock()
	rate := c.Rate
	if rate <= 0 {
		rate = DefaultRate
	}
	tick := time.NewTicker(time.Duration(float64(time.Second) / rate))
	defer tick.Stop()
	for {
		var j job
		select {
		case <-ctx.Done():
			return nil
		case j = <-c.queue:
		}
		if ids[j.log.ContainerID] {
			// Queued before the stored ones were loaded.
			continue
		}
		c.read(ctx, &j)
		err := c.Store.Update(ctx, func(tx *store.Tx) error { return tx.AddCrashLog(&j.log) })
		if err != nil && ctx.Err() == nil {
			c.log().Warn("cannot store crash logs", "namespace", j.log.Namespace, "pod", j.log.Pod, "container", j.log.Container, "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// read fills the logs (or the error) of j. Where the instance is now is
// looked up in the Pod first: it may have restarted since it was queued,
// then its logs are those of the previous instance, or gone.
func (c *Collector) read(ctx context.Context, j *job) {
	lines, maxBytes := c.Lines, c.MaxBytes
	if lines <= 0 {
		lines = DefaultLines
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	defer func() { j.log.FetchedAt = c.now() }()
	pod, err := c.Client.Pods(j.log.Namespace).Get(ctx, j.log.Pod, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err) || (err == nil && string(pod.UID) != j.log.UID):
		j.log.Error = "the Pod was gone before konmon could read the logs"
		return
	case err != nil:
		j.log.Error = err.Error()
		return
	}
	previous, ok := where(pod, j.log.Container, j.log.ContainerID)
	if !ok {
		j.log.Error = "the kubelet no longer had the logs (the container restarted again)"
		return
	}
	n := int64(lines)
	text, cut, err := podlogs.Tail(ctx, c.Client, j.log.Namespace, j.log.Pod,
		&corev1.PodLogOptions{Container: j.log.Container, Previous: previous, TailLines: &n, Timestamps: true}, maxBytes)
	if err != nil {
		j.log.Error = err.Error()
		return
	}
	j.log.Logs = podlogs.Truncate(text, maxBytes, cut)
}

// where finds the instance with containerID of a container: the current
// one (previous false) or the previous one; ok false if it is neither.
func where(pod *corev1.Pod, container, containerID string) (previous, ok bool) {
	for _, list := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for i := range list {
			cs := &list[i]
			if cs.Name != container {
				continue
			}
			if t := cs.State.Terminated; t != nil && t.ContainerID == containerID {
				return false, true
			}
			if t := cs.LastTerminationState.Terminated; t != nil && t.ContainerID == containerID {
				return true, true
			}
		}
	}
	return false, false
}
