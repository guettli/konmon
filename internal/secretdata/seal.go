// Package secretdata stores the data of Secrets encrypted with age (konmon
// run --secrets-age-recipient): konmon run only has the recipients (public
// keys), so it can write the data but never read it; konmon web decrypts
// with an identity which stays on the laptop of whoever looks at it.
//
// The plaintext never reaches the database, a log, a check or the watch
// cache: each changed Secret is read once, sealed and dropped.
package secretdata

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"

	"filippo.io/age"
)

// Plain is what is sealed: the data of a Secret with what identifies the
// version, checked when opened (age has no associated data: a row copied
// to another Secret or version is detected).
type Plain struct {
	UID             string            `json:"uid"`
	ResourceVersion string            `json:"resourceVersion"`
	Type            string            `json:"type"`
	Data            map[string][]byte `json:"data"`
}

// minPadded: the smallest sealed plaintext. Plaintexts are padded to a
// power of two (at least this), so the size of a row tells little about
// the size of the data (a single short password).
const minPadded = 512

// Seal encrypts p to the recipients.
func Seal(p *Plain, recipients []age.Recipient) ([]byte, error) {
	if len(recipients) == 0 {
		return nil, errors.New("no recipients")
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	size := minPadded
	for size < len(b) {
		size *= 2
	}
	// JSON ignores trailing whitespace.
	b = append(b, bytes.Repeat([]byte(" "), size-len(b))...)
	var out bytes.Buffer
	w, err := age.Encrypt(&out, recipients...)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(b); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Open decrypts a sealed version of the Secret with uid at
// resourceVersion with one of the identities; an error if it was sealed
// for another one.
func Open(ciphertext []byte, uid, resourceVersion string, identities []age.Identity) (*Plain, error) {
	r, err := age.Decrypt(bytes.NewReader(ciphertext), identities...)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	var p Plain
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	if p.UID != uid || p.ResourceVersion != resourceVersion {
		return nil, fmt.Errorf("sealed for Secret %s version %s, stored as %s version %s", p.UID, p.ResourceVersion,
			uid, resourceVersion)
	}
	return &p, nil
}

// Tracker tells whether the data of a Secret changed since it was last
// seen, without keeping the data: an HMAC with a key of this process only
// (never stored: a plain hash would allow guessing weak secrets). After a
// restart each Secret counts as changed once.
type Tracker struct {
	mu   sync.Mutex
	key  []byte
	seen map[string][]byte
}

// Changed reports whether type and data of the Secret with uid differ
// from the last call (true the first time).
func (t *Tracker) Changed(uid, typ string, data map[string][]byte) bool {
	sum := t.sum(typ, data)
	t.mu.Lock()
	defer t.mu.Unlock()
	if old, ok := t.seen[uid]; ok && hmac.Equal(old, sum) {
		return false
	}
	t.seen[uid] = sum
	return true
}

// Forget drops what is known of a Secret (deleted, or not stored after
// all: the next look counts as a change).
func (t *Tracker) Forget(uid string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.seen, uid)
}

func (t *Tracker) sum(typ string, data map[string][]byte) []byte {
	t.mu.Lock()
	if t.key == nil {
		t.key = make([]byte, 32)
		_, _ = rand.Read(t.key)
		t.seen = map[string][]byte{}
	}
	key := t.key
	t.mu.Unlock()
	h := hmac.New(sha256.New, key)
	// Unambiguous: lengths before each part.
	write := func(b []byte) {
		_, _ = fmt.Fprintf(h, "%d:", len(b))
		_, _ = h.Write(b)
	}
	write([]byte(typ))
	for _, k := range slices.Sorted(maps.Keys(data)) {
		write([]byte(k))
		write(data[k])
	}
	return h.Sum(nil)
}
