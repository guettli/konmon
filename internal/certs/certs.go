// Package certs reads X.509 certificates for expiry checks: only the
// public parts (subject, issuer, validity), never keys.
package certs

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"time"
)

// Cert is what checks know of a certificate.
type Cert struct {
	Subject   string
	Issuer    string
	NotBefore time.Time
	NotAfter  time.Time
	IsCA      bool
	DNSNames  []string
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
		Subject:   c.Subject.String(),
		Issuer:    c.Issuer.String(),
		NotBefore: c.NotBefore.UTC(),
		NotAfter:  c.NotAfter.UTC(),
		IsCA:      c.IsCA,
		DNSNames:  c.DNSNames,
	}
}
