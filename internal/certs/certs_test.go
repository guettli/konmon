package certs

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"testing"
	"time"
)

// NewPEM makes a self-signed certificate for tests: PEM of the certificate
// and of its key.
func newPEM(t *testing.T, cn string, notAfter time.Time) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn},
		NotBefore: notAfter.Add(-90 * 24 * time.Hour), NotAfter: notAfter,
		DNSNames: []string{cn}, IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder})
}

func TestParse(t *testing.T) {
	at := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	a, key := newPEM(t, "a.example", at)
	b, _ := newPEM(t, "b.example", at.Add(time.Hour))
	bundle := append(append(append([]byte{}, key...), a...), b...)

	got := Parse(bundle)
	if len(got) != 2 || got[0].Subject != "CN=a.example" || got[1].Subject != "CN=b.example" {
		t.Fatalf("Parse(bundle) = %+v", got)
	}
	if !got[0].NotAfter.Equal(at) || !got[0].IsCA || got[0].DNSNames[0] != "a.example" {
		t.Errorf("cert = %+v", got[0])
	}
	if got := Parse([]byte(base64.StdEncoding.EncodeToString(a))); len(got) != 1 {
		t.Errorf("Parse(base64 PEM) = %+v", got)
	}
	block, _ := pem.Decode(a)
	if got := Parse(block.Bytes); len(got) != 1 {
		t.Errorf("Parse(DER) = %+v", got)
	}
	if got := Parse([]byte(base64.StdEncoding.EncodeToString(block.Bytes))); len(got) != 1 {
		t.Errorf("Parse(base64 DER) = %+v", got)
	}
	for _, s := range []string{"", "hello", "aGVsbG8=", string(key)} {
		if got := Parse([]byte(s)); got != nil {
			t.Errorf("Parse(%q) = %+v", s, got)
		}
	}
}
