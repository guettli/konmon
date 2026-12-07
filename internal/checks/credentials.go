package checks

import "github.com/guettli/konmon/internal/certs"

// SecretKey names a Secret.
type SecretKey struct {
	Namespace string
	Name      string
}

// SecretCredentials are the certificates and tokens konmon found in the
// data of one Secret. The data itself is never kept.
type SecretCredentials struct {
	Credentials []certs.Credential
	// Stale: the Secrets could not be read for a while; these are the last
	// known credentials.
	Stale bool
}

// SetCredentials gives checks which use "credentials" what was found in
// the data of Secrets. A Secret without an entry has none. complete: the
// Secrets were read successfully. Without SetCredentials, for a Secret
// without an entry if not complete, or for stale entries,
// ctx.credentials throws and the previous findings stay.
func (s *Snapshot) SetCredentials(creds map[SecretKey]SecretCredentials, complete bool) {
	if creds == nil {
		creds = map[SecretKey]SecretCredentials{}
	}
	s.credentials = creds
	s.credentialsComplete = complete
}
