// Package credentials reads the data of Secrets and keeps only the
// certificates and tokens in them (their expiry times, subjects and
// issuers), for checks which use "credentials". The data itself is
// dropped right after a Secret is read: it never reaches a check, the
// database or a log.
package credentials

import (
	"context"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/guettli/konmon/internal/certs"
	"github.com/guettli/konmon/internal/checks"
)

// skipped are not read: Helm release Secrets are large and hold no
// credentials of their own; service account token Secrets hold the
// cluster's CA (in each of them) and tokens which do not expire.
const skipped = "type!=helm.sh/release.v1,type!=kubernetes.io/service-account-token"

// Collector keeps the credentials of all Secrets. It is safe for
// concurrent use.
type Collector struct {
	Client corev1client.CoreV1Interface
	// Namespaces to read; empty: all.
	Namespaces []string
	// Skip drops the Secrets of a namespace before their data is looked
	// at (--exclude-namespace, -n with glob patterns); nil keeps all.
	Skip func(namespace string) bool
	// MaxAge: credentials which were not read for this long (listing the
	// Secrets fails) are stale.
	MaxAge time.Duration

	mu      sync.Mutex
	secrets map[checks.SecretKey]secret
	at      time.Time
	err     error
	fetched bool
}

// secret is what is kept of one Secret.
type secret struct {
	resourceVersion string
	creds           []certs.Credential
}

// Update reads all Secrets once. On an error the last credentials are
// kept (they become stale after MaxAge).
func (c *Collector) Update(ctx context.Context, now time.Time) error {
	namespaces := c.Namespaces
	if len(namespaces) == 0 {
		namespaces = []string{metav1.NamespaceAll}
	}
	found := map[checks.SecretKey]secret{}
	var err error
	for _, ns := range namespaces {
		if err = c.read(ctx, ns, found); err != nil {
			break
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.err = err
	if err != nil {
		return err
	}
	c.secrets, c.at, c.fetched = found, now, true
	return nil
}

// read lists the Secrets of a namespace in pages, so that only one page of
// data is in memory at a time.
func (c *Collector) read(ctx context.Context, namespace string, found map[checks.SecretKey]secret) error {
	opts := metav1.ListOptions{FieldSelector: skipped, Limit: 100}
	for {
		list, err := c.Client.Secrets(namespace).List(ctx, opts)
		if err != nil {
			return err
		}
		for i := range list.Items {
			s := &list.Items[i]
			if c.Skip != nil && c.Skip(s.Namespace) {
				continue
			}
			// Also without credentials: the check must know that the
			// Secret was read in this version.
			found[checks.SecretKey{Namespace: s.Namespace, Name: s.Name}] = secret{
				resourceVersion: s.ResourceVersion, creds: certs.FromSecret(s.Labels, s.Data),
			}
		}
		if list.Continue == "" {
			return nil
		}
		opts.Continue = list.Continue
	}
}

// Err is the error of the last read; nil if it worked or nothing was read
// yet.
func (c *Collector) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Credentials returns the credentials of all Secrets which were read; nil
// before the first read (an empty map if it failed). They are stale if they
// were not read for MaxAge. complete is false if the last read failed.
func (c *Collector) Credentials(now time.Time) (map[checks.SecretKey]checks.SecretCredentials, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.fetched {
		if c.err != nil {
			return map[checks.SecretKey]checks.SecretCredentials{}, false
		}
		return nil, false
	}
	stale := now.Sub(c.at) > c.MaxAge
	out := make(map[checks.SecretKey]checks.SecretCredentials, len(c.secrets))
	for k, s := range c.secrets {
		out[k] = checks.SecretCredentials{ResourceVersion: s.resourceVersion, Credentials: s.creds, Stale: stale}
	}
	return out, c.err == nil
}
