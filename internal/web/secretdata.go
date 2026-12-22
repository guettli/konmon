package web

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"filippo.io/age"
	corev1 "k8s.io/api/core/v1"

	"github.com/guettli/konmon/internal/certs"
	"github.com/guettli/konmon/internal/secretdata"
)

// maxSecretVersions: the newest stored versions of the data of a Secret
// shown (each is decrypted per request).
const maxSecretVersions = 100

// SecretData is what konmon stored of the data of a Secret (konmon run
// --secrets-age-recipient). Without identities (Decrypt false) only when:
// the key names are encrypted too (they show only in the slow request log
// of konmon web, local).
type SecretData struct {
	Decrypt bool `json:"decrypt"`
	// Versions: newest first; with Decrypt, a version whose data equals the
	// one before (stored again after a restart of konmon run) is left out.
	Versions []SecretVersion `json:"versions"`
	// Truncated: older versions are not shown.
	Truncated bool `json:"truncated,omitempty"`
}

// SecretVersion is a stored version of the data of a Secret.
type SecretVersion struct {
	ResourceVersion string    `json:"resourceVersion"`
	ObservedAt      time.Time `json:"observedAt"`
	Type            string    `json:"type,omitempty"`
	// Keys: the keys of the data with their size, sorted; Change says how
	// a key differs from the version before (empty for the oldest shown and
	// after one which could not be decrypted). nil if not decrypted.
	Keys []SecretKey `json:"keys"`
	// Removed: the keys of the version before which are gone.
	Removed []string `json:"removed,omitempty"`
	// Error: why the version could not be decrypted (another key).
	Error string `json:"error,omitempty"`
}

// SecretKey is a key of the data of a Secret, without its value.
type SecretKey struct {
	Name string `json:"name"`
	Size int    `json:"size"`
	// Binary: the value is not UTF-8 text.
	Binary bool `json:"binary,omitempty"`
	// Change: "added" or "changed" against the version before.
	Change string `json:"change,omitempty"`
	// Certs: the certificates in the value (PEM, base64 of PEM, DER):
	// public parts only.
	Certs []SecretCert `json:"certs,omitempty"`
	// MoreCerts: certificates after the first maxCerts (a CA bundle), not
	// in Certs; MoreExpire: the earliest expiry of them.
	MoreCerts  int       `json:"moreCerts,omitempty"`
	MoreExpire time.Time `json:"moreExpire,omitzero"`
	// PrivateKey: the value holds a PEM private key (its type, e.g. "RSA
	// PRIVATE KEY"; nothing of the key).
	PrivateKey string `json:"privateKey,omitempty"`
	// Registries: the registries of a docker config (.dockerconfigjson,
	// .dockercfg), sorted.
	Registries []string `json:"registries,omitempty"`
}

// SecretCert is a certificate in the value of a key.
type SecretCert struct {
	Subject   string    `json:"subject"`
	Issuer    string    `json:"issuer"`
	NotBefore time.Time `json:"notBefore"`
	NotAfter  time.Time `json:"notAfter"`
	IsCA      bool      `json:"isCA,omitempty"`
	DNSNames  []string  `json:"dnsNames,omitempty"`
}

// describe adds to key what can be shown of value without showing it:
// certificates, the type of a private key, the registries of a docker
// config.
func describe(key *SecretKey, value []byte) {
	for i, c := range certs.Parse(value) {
		if i >= maxCerts {
			key.MoreCerts++
			if key.MoreExpire.IsZero() || c.NotAfter.Before(key.MoreExpire) {
				key.MoreExpire = c.NotAfter
			}
			continue
		}
		key.Certs = append(key.Certs, SecretCert{
			Subject: c.Subject, Issuer: c.Issuer, NotBefore: c.NotBefore, NotAfter: c.NotAfter, IsCA: c.IsCA,
			DNSNames: c.DNSNames,
		})
	}
	for rest := value; ; {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			break
		}
		if strings.HasSuffix(block.Type, "PRIVATE KEY") {
			key.PrivateKey = block.Type
			break
		}
	}
	switch key.Name {
	case corev1.DockerConfigJsonKey:
		var cfg struct {
			Auths map[string]json.RawMessage `json:"auths"`
		}
		if json.Unmarshal(value, &cfg) == nil {
			key.Registries = registries(cfg.Auths)
		}
	case corev1.DockerConfigKey:
		var cfg map[string]json.RawMessage
		if json.Unmarshal(value, &cfg) == nil {
			key.Registries = registries(cfg)
		}
	}
}

// maxCerts: the certificates of a value listed; a CA bundle has many.
const maxCerts = 5

// registryHost: what a registry is shown as: a host with an optional
// port and path.
var registryHost = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._/-]*)?$`)

// registries returns the registries of the entries of a docker config,
// sorted: only the host (and path) of an entry; one which holds anything
// else (user:password@, a token as the name) is left out.
func registries(entries map[string]json.RawMessage) []string {
	var result []string
	for name := range entries {
		host := name
		for _, scheme := range []string{"https://", "http://"} {
			host = strings.TrimPrefix(host, scheme)
		}
		// A host name has a dot (or is localhost): a token or user:password
		// has not.
		hostname, _, _ := strings.Cut(host, "/")
		hostname, _, _ = strings.Cut(hostname, ":")
		if !registryHost.MatchString(host) || (!strings.Contains(hostname, ".") && hostname != "localhost") {
			continue
		}
		result = append(result, host)
	}
	slices.Sort(result)
	return slices.Compact(result)
}

// SecretValue is the value of one key of a stored version.
type SecretValue struct {
	Value string `json:"value"`
	// Base64: Value is base64, the value is not UTF-8 text.
	Base64 bool `json:"base64,omitempty"`
}

// openError says why a version could not be decrypted, without details of
// the ciphertext.
func openError(err error) string {
	var none *age.NoIdentityMatchError
	if errors.As(err, &none) {
		return "not encrypted for the identities of --secrets-age-identity"
	}
	return "cannot decrypt: " + err.Error()
}

// wipe overwrites the values of decrypted data, so they do not stay in
// memory until it is reused.
func wipe(p *secretdata.Plain) {
	if p == nil {
		return
	}
	for _, v := range p.Data {
		clear(v)
	}
}

// secretData serves the stored versions of the data of a Secret: with
// Server.SecretIdentities their keys and how they changed, never values.
func (s *Server) secretData(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	decrypt := len(s.SecretIdentities) > 0
	// One more: are there older ones?
	rows, err := s.Store.SecretDataHistory(r.Context(), uid, maxSecretVersions+1, decrypt)
	if err != nil {
		s.fail(w, err)
		return
	}
	result := SecretData{Decrypt: decrypt, Versions: []SecretVersion{}}
	if len(rows) > maxSecretVersions {
		rows, result.Truncated = rows[:maxSecretVersions], true
	}
	if !result.Decrypt {
		for i := range rows {
			result.Versions = append(result.Versions, SecretVersion{
				ResourceVersion: rows[i].ResourceVersion, ObservedAt: rows[i].ObservedAt,
			})
		}
		s.writeJSON(w, result)
		return
	}
	// Oldest first, each against the one before.
	var prev *secretdata.Plain
	defer func() { wipe(prev) }()
	// described: the keys of prev as described.
	var described map[string]SecretKey
	for i := len(rows) - 1; i >= 0; i-- {
		d := &rows[i]
		v := SecretVersion{ResourceVersion: d.ResourceVersion, ObservedAt: d.ObservedAt}
		p, err := secretdata.Open(d.Ciphertext, uid, d.ResourceVersion, s.SecretIdentities)
		if err != nil {
			v.Error = openError(err)
			result.Versions = append(result.Versions, v)
			// What changed is not known for the next one.
			wipe(prev)
			prev = nil
			continue
		}
		if prev != nil && prev.Type == p.Type && maps.EqualFunc(prev.Data, p.Data, bytes.Equal) {
			wipe(p)
			continue
		}
		v.Type, v.Keys = p.Type, []SecretKey{}
		for _, k := range slices.Sorted(maps.Keys(p.Data)) {
			key := SecretKey{Name: k, Size: len(p.Data[k]), Binary: !utf8.Valid(p.Data[k])}
			// The value unchanged: as described before (a CA bundle in
			// each version is parsed once).
			if was, ok := described[k]; ok && prev != nil && bytes.Equal(prev.Data[k], p.Data[k]) {
				key.Certs, key.MoreCerts, key.MoreExpire = was.Certs, was.MoreCerts, was.MoreExpire
				key.PrivateKey, key.Registries = was.PrivateKey, was.Registries
			} else {
				describe(&key, p.Data[k])
			}
			if prev != nil {
				if old, ok := prev.Data[k]; !ok {
					key.Change = "added"
				} else if !bytes.Equal(old, p.Data[k]) {
					key.Change = "changed"
				}
			}
			v.Keys = append(v.Keys, key)
		}
		if prev != nil {
			for _, k := range slices.Sorted(maps.Keys(prev.Data)) {
				if _, ok := p.Data[k]; !ok {
					v.Removed = append(v.Removed, k)
				}
			}
		}
		wipe(prev)
		prev = p
		described = map[string]SecretKey{}
		for _, k := range v.Keys {
			described[k.Name] = k
		}
		result.Versions = append(result.Versions, v)
	}
	slices.Reverse(result.Versions)
	s.writeJSON(w, result)
}

// secretValue serves the value of one key (?key=) of a stored version of
// the data of a Secret. Only with Server.SecretIdentities.
func (s *Server) secretValue(w http.ResponseWriter, r *http.Request) {
	if len(s.SecretIdentities) == 0 {
		http.Error(w, "the data of Secrets is shown only by konmon web --secrets-age-identity", http.StatusNotFound)
		return
	}
	uid, rv, key := r.PathValue("uid"), r.PathValue("rv"), r.URL.Query().Get("key")
	d, err := s.Store.SecretDataVersion(r.Context(), uid, rv)
	if err != nil {
		s.fail(w, err)
		return
	}
	p, err := secretdata.Open(d.Ciphertext, uid, rv, s.SecretIdentities)
	if err != nil {
		http.Error(w, openError(err), http.StatusUnprocessableEntity)
		return
	}
	defer wipe(p)
	b, ok := p.Data[key]
	if !ok {
		http.Error(w, "no such key in this version", http.StatusNotFound)
		return
	}
	v := SecretValue{Value: string(b)}
	if !utf8.Valid(b) {
		v = SecretValue{Value: base64.StdEncoding.EncodeToString(b), Base64: true}
	}
	s.writeJSON(w, v)
}
