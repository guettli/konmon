package secretdata

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filippo.io/age"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/guettli/konmon/internal/store"
)

// DefaultRate: Secrets read per second at most.
const DefaultRate = 20

// maxAttempts: reads or writes of a Secret version which fail (not
// NotFound, not Forbidden) before konmon gives up on that version; they
// are tried again after retryAfter times the attempts.
const maxAttempts = 4

var (
	retryAfter = 30 * time.Second
	// forbiddenPause: how long the Secrets of a namespace where reading
	// them is forbidden wait before the next try (RBAC may be fixed).
	forbiddenPause = 10 * time.Minute
)

// Skipped reports whether the data of a Secret is never stored: Helm
// release Secrets (large; their values often hold secrets of other
// Secrets) and service account token Secrets (tokens which do not
// expire). Decided from the metadata, before reading the data.
func Skipped(obj metav1.Object) bool {
	return strings.HasPrefix(obj.GetName(), "sh.helm.release.v1.") ||
		obj.GetAnnotations()[corev1.ServiceAccountNameKey] != ""
}

// skippedType: the types of Skipped, checked again on the data.
func skippedType(t corev1.SecretType) bool {
	return t == corev1.SecretTypeServiceAccountToken || t == "helm.sh/release.v1"
}

// Collector stores the data of the Secrets the watch reports, encrypted,
// once per change. Observe is called with the metadata of each Secret (the
// watch stays metadata-only); Run reads the changed ones one by one.
type Collector struct {
	Client     corev1client.SecretsGetter
	Store      *store.Store
	Recipients []age.Recipient
	// Rate: reads per second at most (DefaultRate if 0).
	Rate float64
	Log  *slog.Logger
	Now  func() time.Time

	mu sync.Mutex
	// pending: the Secrets to read, by uid.
	pending map[string]pending
	// lastRV: the resourceVersion last read of each Secret: a repeated
	// event of the same version is not read again.
	lastRV map[string]string
	// forbidden: namespaces where konmon may not read Secrets, until when
	// it does not try again.
	forbidden map[string]time.Time
	wake      chan struct{}
	tracker   Tracker
	// stored and failed count the versions stored and the versions given
	// up, for /metrics.
	stored, failed atomic.Int64
}

type pending struct {
	namespace, name, resourceVersion string
	attempts                         int
	// notBefore: not read before (a retry, a forbidden namespace).
	notBefore time.Time
}

func (c *Collector) init() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil {
		c.pending, c.lastRV, c.forbidden = map[string]pending{}, map[string]string{}, map[string]time.Time{}
		c.wake = make(chan struct{}, 1)
	}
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

// WriteMetrics writes the metrics of the collector (Prometheus text).
func (c *Collector) WriteMetrics(w io.Writer) {
	c.init()
	now := c.now()
	c.mu.Lock()
	forbidden := 0
	for _, until := range c.forbidden {
		if now.Before(until) {
			forbidden++
		}
	}
	c.mu.Unlock()
	_, _ = fmt.Fprintf(w, "# HELP konmon_secret_versions_stored_total Versions of the data of Secrets stored, encrypted "+
		"(--secrets-age-recipient), since the start.\n# TYPE konmon_secret_versions_stored_total counter\n"+
		"konmon_secret_versions_stored_total %d\n"+
		"# HELP konmon_secret_reads_failed_total Versions of Secrets whose data could not be read or stored, since the start.\n"+
		"# TYPE konmon_secret_reads_failed_total counter\nkonmon_secret_reads_failed_total %d\n"+
		"# HELP konmon_secret_data_forbidden_namespaces Namespaces where konmon may not read Secrets (get secrets): "+
		"their data is not stored; tried again every 10 minutes.\n"+
		"# TYPE konmon_secret_data_forbidden_namespaces gauge\nkonmon_secret_data_forbidden_namespaces %d\n",
		c.stored.Load(), c.failed.Load(), forbidden)
}

// Observe notes a Secret (its metadata) to be read; it does not block.
func (c *Collector) Observe(obj *unstructured.Unstructured) {
	if Skipped(obj) {
		return
	}
	c.init()
	uid, rv := string(obj.GetUID()), obj.GetResourceVersion()
	c.mu.Lock()
	if c.lastRV[uid] == rv {
		c.mu.Unlock()
		return
	}
	// In a forbidden namespace it waits for the next try.
	c.pending[uid] = pending{
		namespace: obj.GetNamespace(), name: obj.GetName(), resourceVersion: rv,
		notBefore: c.forbidden[obj.GetNamespace()],
	}
	c.mu.Unlock()
	c.signal()
}

// Delete forgets a deleted Secret.
func (c *Collector) Delete(uid string) {
	c.init()
	c.mu.Lock()
	delete(c.pending, uid)
	delete(c.lastRV, uid)
	c.mu.Unlock()
	c.tracker.Forget(uid)
}

func (c *Collector) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// next takes a Secret which is due; else when the next one is (zero if
// none waits).
func (c *Collector) next(now time.Time) (string, pending, time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var due time.Time
	for uid, p := range c.pending {
		if !p.notBefore.After(now) {
			delete(c.pending, uid)
			return uid, p, time.Time{}, true
		}
		if due.IsZero() || p.notBefore.Before(due) {
			due = p.notBefore
		}
	}
	return "", pending{}, due, false
}

// Run reads the noted Secrets until ctx is done.
func (c *Collector) Run(ctx context.Context) error {
	c.init()
	rate := c.Rate
	if rate <= 0 {
		rate = DefaultRate
	}
	tick := time.NewTicker(time.Duration(float64(time.Second) / rate))
	defer tick.Stop()
	for {
		uid, p, due, ok := c.next(c.now())
		if !ok {
			var later <-chan time.Time
			var t *time.Timer
			if !due.IsZero() {
				t = time.NewTimer(due.Sub(c.now()))
				later = t.C
			}
			select {
			case <-ctx.Done():
			case <-c.wake:
			case <-later:
			}
			if t != nil {
				t.Stop()
			}
			if ctx.Err() != nil {
				return nil
			}
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		c.read(ctx, uid, p)
	}
}

// read reads, seals and stores one Secret.
func (c *Collector) read(ctx context.Context, uid string, p pending) {
	s, err := c.Client.Secrets(p.namespace).Get(ctx, p.name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		c.Delete(uid)
		return
	case apierrors.IsForbidden(err):
		until := c.now().Add(forbiddenPause)
		c.mu.Lock()
		_, known := c.forbidden[p.namespace]
		c.forbidden[p.namespace] = until
		// The others of the namespace wait too.
		for u, q := range c.pending {
			if q.namespace == p.namespace {
				q.notBefore = until
				c.pending[u] = q
			}
		}
		p.notBefore = until
		if _, ok := c.pending[uid]; !ok {
			c.pending[uid] = p
		}
		c.mu.Unlock()
		if !known {
			c.log().Warn("--secrets-age-recipient: konmon may not read the Secrets of a namespace (get secrets): "+
				"their data is not stored; trying again every 10 minutes", "namespace", p.namespace, "error", err)
		}
		return
	case err != nil:
		c.retry(ctx, uid, p, err)
		return
	}
	c.mu.Lock()
	delete(c.forbidden, p.namespace)
	c.mu.Unlock()
	// Another Secret of that name (deleted and created again): its own
	// event follows.
	if string(s.UID) != uid || skippedType(s.Type) {
		return
	}
	changed := c.tracker.Changed(uid, string(s.Type), s.Data)
	if !changed {
		c.mu.Lock()
		c.lastRV[uid] = s.ResourceVersion
		c.mu.Unlock()
		return
	}
	sealed, err := Seal(&Plain{UID: uid, ResourceVersion: s.ResourceVersion, Type: string(s.Type), Data: s.Data},
		c.Recipients)
	// Not needed any more (the garbage collector frees it later).
	s.Data, s.StringData = nil, nil
	inserted := false
	if err == nil {
		err = c.Store.Update(ctx, func(tx *store.Tx) error {
			var err error
			inserted, err = tx.AddSecretData(&store.SecretData{
				UID: uid, Namespace: s.Namespace, Name: s.Name, ResourceVersion: s.ResourceVersion,
				ObservedAt: c.now(), Ciphertext: sealed,
			})
			return err
		})
	}
	if err != nil {
		// Not stored: read again later.
		c.tracker.Forget(uid)
		c.retry(ctx, uid, p, err)
		return
	}
	c.mu.Lock()
	c.lastRV[uid] = s.ResourceVersion
	c.mu.Unlock()
	if inserted {
		c.stored.Add(1)
	}
}

// retry notes p again for a later try, unless a newer event noted the
// Secret meanwhile; after maxAttempts it gives up on that version.
func (c *Collector) retry(ctx context.Context, uid string, p pending, err error) {
	p.attempts++
	if ctx.Err() != nil {
		return
	}
	if p.attempts >= maxAttempts {
		c.failed.Add(1)
		c.log().Warn("reading or storing the data of a Secret failed, this version is not stored", "namespace", p.namespace,
			"name", p.name, "error", err)
		return
	}
	p.notBefore = c.now().Add(time.Duration(p.attempts) * retryAfter)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.pending[uid]; !ok {
		c.pending[uid] = p
	}
}
