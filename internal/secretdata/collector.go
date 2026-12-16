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

// maxAttempts: reads of a Secret which fail (not NotFound, not Forbidden)
// before konmon gives up on that version.
const maxAttempts = 3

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
	lastRV   map[string]string
	wake     chan struct{}
	disabled bool
	tracker  Tracker
	// stored and failed count the versions stored and the reads or writes
	// given up, for /metrics.
	stored, failed atomic.Int64
}

// WriteMetrics writes the metrics of the collector (Prometheus text).
func (c *Collector) WriteMetrics(w io.Writer) {
	c.mu.Lock()
	forbidden := 0
	if c.disabled {
		forbidden = 1
	}
	c.mu.Unlock()
	_, _ = fmt.Fprintf(w, "# HELP konmon_secret_versions_stored_total Versions of the data of Secrets stored, encrypted "+
		"(--secrets-age-recipient), since the start.\n# TYPE konmon_secret_versions_stored_total counter\n"+
		"konmon_secret_versions_stored_total %d\n"+
		"# HELP konmon_secret_reads_failed_total Versions of Secrets whose data could not be read or stored, since the start.\n"+
		"# TYPE konmon_secret_reads_failed_total counter\nkonmon_secret_reads_failed_total %d\n"+
		"# HELP konmon_secret_data_forbidden 1 if konmon may not read Secrets (get secrets): their data is not stored.\n"+
		"# TYPE konmon_secret_data_forbidden gauge\nkonmon_secret_data_forbidden %d\n",
		c.stored.Load(), c.failed.Load(), forbidden)
}

type pending struct {
	namespace, name, resourceVersion string
	attempts                         int
}

func (c *Collector) init() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil {
		c.pending, c.lastRV, c.wake = map[string]pending{}, map[string]string{}, make(chan struct{}, 1)
	}
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Observe notes a Secret (its metadata) to be read; it does not block.
func (c *Collector) Observe(obj *unstructured.Unstructured) {
	if Skipped(obj) {
		return
	}
	c.init()
	uid, rv := string(obj.GetUID()), obj.GetResourceVersion()
	c.mu.Lock()
	if c.disabled || c.lastRV[uid] == rv {
		c.mu.Unlock()
		return
	}
	c.pending[uid] = pending{namespace: obj.GetNamespace(), name: obj.GetName(), resourceVersion: rv}
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// next takes a Secret to read.
func (c *Collector) next() (string, pending, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for uid, p := range c.pending {
		delete(c.pending, uid)
		return uid, p, true
	}
	return "", pending{}, false
}

// Run reads the noted Secrets until ctx is done. Without permission to
// read Secrets it warns once and stops: Secrets stay metadata-only.
func (c *Collector) Run(ctx context.Context) error {
	c.init()
	rate := c.Rate
	if rate <= 0 {
		rate = DefaultRate
	}
	tick := time.NewTicker(time.Duration(float64(time.Second) / rate))
	defer tick.Stop()
	for {
		uid, p, ok := c.next()
		if !ok {
			select {
			case <-ctx.Done():
				return nil
			case <-c.wake:
			}
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		if forbidden := c.read(ctx, uid, p); forbidden {
			c.mu.Lock()
			c.disabled, c.pending = true, map[string]pending{}
			c.mu.Unlock()
			return nil
		}
	}
}

// read reads, seals and stores one Secret; true if konmon may not read
// Secrets.
func (c *Collector) read(ctx context.Context, uid string, p pending) (forbidden bool) {
	log := c.Log
	if log == nil {
		log = slog.Default()
	}
	s, err := c.Client.Secrets(p.namespace).Get(ctx, p.name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		c.tracker.Forget(uid)
		return false
	case apierrors.IsForbidden(err):
		log.Warn("--secrets-age-recipient: konmon may not read Secrets (get secrets): their data is not stored",
			"namespace", p.namespace, "error", err)
		return true
	case err != nil:
		if ctx.Err() == nil && p.attempts+1 < maxAttempts {
			p.attempts++
			c.retry(uid, p)
		} else {
			c.failed.Add(1)
			log.Warn("reading a Secret failed, its data is not stored", "namespace", p.namespace, "name", p.name,
				"error", err)
		}
		return false
	}
	// Another Secret of that name (deleted and created again): its own
	// event follows.
	if string(s.UID) != uid || skippedType(s.Type) {
		return false
	}
	c.mu.Lock()
	c.lastRV[uid] = s.ResourceVersion
	c.mu.Unlock()
	if !c.tracker.Changed(uid, string(s.Type), s.Data) {
		return false
	}
	sealed, err := Seal(&Plain{UID: uid, ResourceVersion: s.ResourceVersion, Type: string(s.Type), Data: s.Data},
		c.Recipients)
	// The data is not needed any more.
	s.Data, s.StringData = nil, nil
	if err == nil {
		err = c.Store.Update(ctx, func(tx *store.Tx) error {
			return tx.AddSecretData(&store.SecretData{
				UID: uid, Namespace: s.Namespace, Name: s.Name, ResourceVersion: s.ResourceVersion,
				ObservedAt: c.now(), Ciphertext: sealed,
			})
		})
	}
	if err == nil {
		c.stored.Add(1)
	} else {
		c.failed.Add(1)
		// Not stored: the next event reads it again.
		c.tracker.Forget(uid)
		c.mu.Lock()
		delete(c.lastRV, uid)
		c.mu.Unlock()
		log.Warn("storing the data of a Secret failed", "namespace", s.Namespace, "name", s.Name, "error", err)
	}
	return false
}

// retry notes p again, unless a newer event noted the Secret meanwhile.
func (c *Collector) retry(uid string, p pending) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.pending[uid]; !ok {
		c.pending[uid] = p
	}
}
