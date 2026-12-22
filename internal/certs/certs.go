// Package certs reads X.509 certificates for expiry checks: only the
// public parts (subject, issuer, validity), never keys.
package certs

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"sync"
	"time"

	"golang.org/x/crypto/x509roots/fallback/bundle"
)

// Cert is what checks know of a certificate.
type Cert struct {
	Subject   string
	Issuer    string
	NotBefore time.Time
	NotAfter  time.Time
	IsCA      bool
	DNSNames  []string
	// PubliclyTrusted: a root of the Mozilla (NSS) trust store as konmon
	// ships it (golang.org/x/crypto/x509roots/fallback), also re-issued or
	// cross-signed (same subject and key), or a CA which such a root issued
	// (an intermediate of a public CA). A trust bundle with public roots
	// (trust-manager useDefaultCAs, a copy of ca-certificates) counts by
	// its private CAs.
	PubliclyTrusted bool
}

// publicSet is what makes a certificate publicly trusted.
type publicSet struct {
	der        map[[32]byte]bool // SHA-256 of the DER of a root
	subjectKey map[[32]byte]bool // SHA-256 of subject and public key of a root
	subject    map[string]bool   // raw subject of a root
}

var publicRoots = sync.OnceValue(func() publicSet {
	p := publicSet{der: map[[32]byte]bool{}, subjectKey: map[[32]byte]bool{}, subject: map[string]bool{}}
	for r := range bundle.Roots() {
		p.der[sha256.Sum256(r.Certificate)] = true
		c, err := x509.ParseCertificate(r.Certificate)
		if err != nil {
			continue
		}
		p.subjectKey[subjectKey(c)] = true
		p.subject[string(c.RawSubject)] = true
	}
	return p
})

func subjectKey(c *x509.Certificate) [32]byte {
	return sha256.Sum256(append(append([]byte{}, c.RawSubject...), c.RawSubjectPublicKeyInfo...))
}

// publiclyTrusted reports whether c is a root of the Mozilla trust store
// (by DER, or by subject and key: a re-issue or cross-sign), or a CA
// issued by one.
func publiclyTrusted(c *x509.Certificate) bool {
	p := publicRoots()
	if p.der[sha256.Sum256(c.Raw)] || p.subjectKey[subjectKey(c)] {
		return true
	}
	return c.IsCA && !bytes.Equal(c.RawIssuer, c.RawSubject) && p.subject[string(c.RawIssuer)]
}

// Parse returns the certificates in data: PEM (one or more CERTIFICATE
// blocks; other blocks, private keys included, are skipped), base64 of PEM
// (as in a caBundle or a kubeconfig's certificate-authority-data), or one
// DER certificate. Data which holds none, or more than 1 MiB, returns nil.
func Parse(data []byte) []Cert {
	if len(data) > 1<<20 {
		return nil
	}
	if certs := parsePEM(data); certs != nil {
		return certs
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && !bytes.Contains(trimmed, []byte("-----")) {
		if dec, err := base64.StdEncoding.DecodeString(string(trimmed)); err == nil {
			if certs := parsePEM(dec); certs != nil {
				return certs
			}
			if c, err := x509.ParseCertificate(dec); err == nil {
				return []Cert{from(c)}
			}
		}
	}
	if c, err := x509.ParseCertificate(data); err == nil {
		return []Cert{from(c)}
	}
	return nil
}

func parsePEM(data []byte) []Cert {
	var certs []Cert
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return certs
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		if c, err := x509.ParseCertificate(block.Bytes); err == nil {
			certs = append(certs, from(c))
		}
	}
}

func from(c *x509.Certificate) Cert {
	return Cert{
		Subject:         c.Subject.String(),
		Issuer:          c.Issuer.String(),
		NotBefore:       c.NotBefore.UTC(),
		NotAfter:        c.NotAfter.UTC(),
		IsCA:            c.IsCA,
		DNSNames:        c.DNSNames,
		PubliclyTrusted: publiclyTrusted(c),
	}
}
