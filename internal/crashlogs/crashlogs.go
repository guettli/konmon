// Package crashlogs keeps the last log lines of container instances which
// failed (konmon run --store-crash-logs): the kubelet keeps the logs of
// only the previous instance of a container, and none after the Pod is
// deleted, so "why did it crash at 03:00?" has no answer later. konmon
// reads them once, when it sees the instance end, and stores them.
//
// Pods are observed on the watch path (Observe, never blocking); the logs
// are read by Run, rate limited, from a bounded queue. What does not fit
// (a burst of crashes, a crash-looping container read less than
// perContainerEvery ago) waits as the newest instance per container and is
// queued later, so the last crash of a container is not lost.
package crashlogs

import (
	"context"
	"errors"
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
	"github.com/guettli/konmon/internal/usage"
)

// Defaults of Collector.
const (
	DefaultLines    = 100
	DefaultMaxBytes = 16 << 10
	DefaultRate     = 5
	// queueSize: crashes waiting to be read; more wait in pending.
	queueSize = 256
	// perContainerEvery: a container which crash-loops is read at most
	// this often (only its newest instance then).
	perContainerEvery = 10 * time.Minute
	fetchTimeout      = 10 * time.Second
	// attempts of a read which fails for a passing reason (the API server
	// or kubelet failed), retryAfter apart.
	attempts   = 3
	retryAfter = time.Minute
	// forget: entries of the in-memory maps older than this are dropped
	// (the database says whether an instance was read).
	forget = 24 * time.Hour
)

// sweepEvery: how often waiting instances are offered again (a variable
// for tests).
var sweepEvery = 10 * time.Second

// Collector reads and stores the logs of failed container instances.
type Collector struct {
	Client corev1client.PodsGetter
	Store  *store.Store
	// Lines and MaxBytes bound the logs of an instance.
	Lines, MaxBytes int
	// Rate: reads per second at most.
	Rate float64
	// MaxAge: instances which ended longer ago are not read (they would be
	// pruned at once). 0: no limit.
	MaxAge time.Duration
	Log    *slog.Logger
	// Now returns the current time; time.Now if nil.
	Now func() time.Time

	once  sync.Once
	queue chan job
	mu    sync.Mutex
	// seen: container IDs queued (or waiting in pending), when.
	seen map[string]time.Time
	// last: when a container (pod uid/name) was last queued.
	last map[string]time.Time
	// pending: the newest instance per container which waits for its turn
	// (crash loop, full queue, retry).
	pending map[string]job
	dropped int
}

type job struct {
	log store.CrashLog
	// tries: failed reads so far; notBefore: retry not before.
	tries     int
	notBefore time.Time
	// read: the logs (or why there are none) are read, only storing
	// them failed.
	read bool
}

func (c *Collector) init() {
	c.once.Do(func() {
		c.queue = make(chan job, queueSize)
		c.seen = map[string]time.Time{}
		c.last = map[string]time.Time{}
		c.pending = map[string]job{}
	})
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Collector) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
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
	now := c.now()
	for _, j := range failed(&pod) {
		if c.MaxAge > 0 && !j.log.FinishedAt.IsZero() && now.Sub(j.log.FinishedAt) > c.MaxAge {
			continue
		}
		c.enqueue(j, now)
	}
}

// failed returns the failed instances of the containers of a Pod whose
// logs the kubelet may still have: the current instance if it ended, and
// the previous one (lastState). An instance without container ID never
// ran or is lost: no logs.
func failed(pod *corev1.Pod) []job {
	var result []job
	owner, controller := owners(pod)
	add := func(cs *corev1.ContainerStatus, t *corev1.ContainerStateTerminated) {
		if t == nil || t.ContainerID == "" || (t.ExitCode == 0 && t.Reason != "OOMKilled") {
			return
		}
		result = append(result, job{log: store.CrashLog{
			UID: string(pod.UID), Namespace: pod.Namespace, Pod: pod.Name, Container: cs.Name,
			ContainerID: t.ContainerID, RestartCount: cs.RestartCount, FinishedAt: t.FinishedAt.Time,
			Reason: t.Reason, ExitCode: t.ExitCode, Owner: owner, Controller: controller,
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

func (c *Collector) enqueue(j job, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.seen[j.log.ContainerID]; ok {
		return
	}
	c.seen[j.log.ContainerID] = now
	if c.offer(j, now) == full {
		c.dropped++
		if c.dropped == 1 || c.dropped%100 == 0 {
			c.log().Warn("many crashed containers at once: the logs of some are read later or not at all", "waiting", len(c.pending))
		}
	}
}

type offered int

const (
	queued offered = iota
	waiting
	full
)

// pendingKey: a new instance waits per container (a newer one replaces
// it: crash loop), a retry per instance (it is not replaced).
func pendingKey(j *job) string {
	if j.tries > 0 {
		return "retry/" + j.log.ContainerID
	}
	return j.log.UID + "/" + j.log.Container
}

// offer queues j if its turn has come (a new instance: its container was
// not read for perContainerEvery; a retry: after notBefore) and the queue
// has room; else it waits in pending. Under mu.
func (c *Collector) offer(j job, now time.Time) offered {
	key := j.log.UID + "/" + j.log.Container
	pk := pendingKey(&j)
	turn := !now.Before(j.notBefore)
	if j.tries == 0 {
		t, ok := c.last[key]
		turn = !ok || now.Sub(t) >= perContainerEvery
	}
	result := waiting
	if turn {
		select {
		case c.queue <- j:
			if j.tries == 0 {
				c.last[key] = now
			}
			// It, or an older instance of the container (skipped).
			if p, ok := c.pending[pk]; ok && !p.log.FinishedAt.After(j.log.FinishedAt) {
				delete(c.pending, pk)
			}
			return queued
		default:
			result = full
		}
	}
	if p, ok := c.pending[pk]; ok && p.log.FinishedAt.After(j.log.FinishedAt) {
		return result
	}
	c.pending[pk] = j
	return result
}

// sweep queues the pending instances whose turn has come and forgets old
// entries.
func (c *Collector) sweep(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, j := range c.pending {
		c.offer(j, now)
	}
	for id, t := range c.seen {
		if now.Sub(t) > forget {
			delete(c.seen, id)
		}
	}
	for key, t := range c.last {
		if now.Sub(t) > forget {
			delete(c.last, key)
		}
	}
}

// retry offers j again after a failure which may pass, up to attempts
// reads; false if it had its attempts.
func (c *Collector) retry(j job) bool {
	if j.tries+1 >= attempts {
		return false
	}
	j.tries++
	now := c.now()
	j.notBefore = now.Add(retryAfter)
	c.mu.Lock()
	c.offer(j, now)
	c.mu.Unlock()
	return true
}

// Run reads the queued logs until ctx ends.
func (c *Collector) Run(ctx context.Context) error {
	c.init()
	rate := c.Rate
	if rate <= 0 {
		rate = DefaultRate
	}
	tick := time.NewTicker(time.Duration(float64(time.Second) / rate))
	defer tick.Stop()
	sweep := time.NewTicker(sweepEvery)
	defer sweep.Stop()
	for {
		var j job
		select {
		case <-ctx.Done():
			return nil
		case <-sweep.C:
			c.sweep(c.now())
			continue
		case j = <-c.queue:
		}
		// Read before (by an earlier konmon, or kept in seen no more).
		stored, err := c.Store.HasCrashLog(ctx, j.log.UID, j.log.Container, j.log.ContainerID)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			if !c.retry(j) {
				c.log().Warn("cannot read crash logs", "err", err)
			}
			continue
		case stored:
			continue
		}
		var passing error
		if !j.read {
			passing = c.read(ctx, &j)
		}
		if ctx.Err() != nil {
			return nil
		}
		if passing == nil || !c.retry(j) {
			if passing != nil {
				j.log.Error = passing.Error()
			}
			j.read = true
			err := c.Store.Update(ctx, func(tx *store.Tx) error { return tx.AddCrashLog(&j.log) })
			if err != nil && ctx.Err() == nil && !c.retry(j) {
				c.log().Warn("cannot store crash logs", "namespace", j.log.Namespace, "pod", j.log.Pod, "container", j.log.Container, "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// errMoved: the instance moved while its logs were read.
var errMoved = errors.New("the container restarted while its logs were read")

// read fills the logs of j, or j.log.Error with why there are none for
// good. passing is an error which may pass (the API server or kubelet
// failed, or the container restarted meanwhile): try again. Where the
// instance is now is looked up in the Pod, before and after reading: it
// may have restarted since it was queued, then its logs are those of the
// previous instance, or gone.
func (c *Collector) read(ctx context.Context, j *job) (passing error) {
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
	previous, err := c.locate(ctx, j)
	if err != nil || j.log.Error != "" {
		return err
	}
	n := int64(lines)
	text, cut, err := podlogs.Tail(ctx, c.Client, j.log.Namespace, j.log.Pod,
		&corev1.PodLogOptions{Container: j.log.Container, Previous: previous, TailLines: &n, Timestamps: true}, maxBytes)
	if err != nil {
		if apierrors.IsForbidden(err) {
			j.log.Error = err.Error()
			return nil
		}
		return err
	}
	// The slot read must still hold the instance: else a newer one may
	// have been read. A Pod deleted meanwhile: what was read is its.
	pod, err := c.Client.Pods(j.log.Namespace).Get(ctx, j.log.Pod, metav1.GetOptions{})
	switch {
	case err != nil && !apierrors.IsNotFound(err):
		return err
	case err == nil && string(pod.UID) == j.log.UID && !stillThere(pod, j.log.Container, j.log.ContainerID, previous):
		return errMoved
	}
	j.log.Logs = podlogs.Truncate(text, maxBytes, cut)
	return nil
}

// stillThere tells whether the logs of the slot read (previous or
// current) are still those of the instance with containerID: the
// previous slot still holds it, or the current one does or no newer
// instance started yet (it moved to lastState while the container waits,
// as in CrashLoopBackOff).
func stillThere(pod *corev1.Pod, container, containerID string, previous bool) bool {
	for _, list := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for i := range list {
			cs := &list[i]
			if cs.Name != container {
				continue
			}
			last := cs.LastTerminationState.Terminated
			if previous {
				return last != nil && last.ContainerID == containerID
			}
			if t := cs.State.Terminated; t != nil {
				return t.ContainerID == containerID
			}
			return cs.State.Running == nil && last != nil && last.ContainerID == containerID
		}
	}
	return false
}

// locate finds the instance of j in its Pod: the current one (previous
// false) or the previous one. If it is gone for good, j.log.Error says
// why.
func (c *Collector) locate(ctx context.Context, j *job) (previous bool, passing error) {
	pod, err := c.Client.Pods(j.log.Namespace).Get(ctx, j.log.Pod, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err) || (err == nil && string(pod.UID) != j.log.UID):
		j.log.Error = "the Pod was gone before konmon could read the logs"
		return false, nil
	case err != nil:
		return false, err
	}
	previous, ok := where(pod, j.log.Container, j.log.ContainerID)
	if !ok {
		j.log.Error = "the kubelet no longer had the logs (the container restarted again)"
	}
	return previous, nil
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

// owners returns the workload of a Pod (a Deployment, not its ReplicaSet)
// and its direct controller, as Kind/name; empty without.
func owners(pod *corev1.Pod) (owner, controller string) {
	var meta unstructured.Unstructured
	meta.SetName(pod.Name)
	meta.SetLabels(pod.Labels)
	meta.SetOwnerReferences(pod.OwnerReferences)
	if kind, name := usage.Owner(&meta, pod.Name); kind != "Pod" {
		owner = kind + "/" + name
	}
	if ref := metav1.GetControllerOf(pod); ref != nil && ref.Kind != "Node" {
		controller = ref.Kind + "/" + ref.Name
	}
	return owner, controller
}
