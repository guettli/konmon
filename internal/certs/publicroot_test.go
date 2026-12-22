package certs

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"
)

// ISRG Root X2, a root of the Mozilla trust store.
const isrgRootX2 = `-----BEGIN CERTIFICATE-----
MIICGzCCAaGgAwIBAgIQQdKd0XLq7qeAwSxs6S+HUjAKBggqhkjOPQQDAzBPMQsw
CQYDVQQGEwJVUzEpMCcGA1UEChMgSW50ZXJuZXQgU2VjdXJpdHkgUmVzZWFyY2gg
R3JvdXAxFTATBgNVBAMTDElTUkcgUm9vdCBYMjAeFw0yMDA5MDQwMDAwMDBaFw00
MDA5MTcxNjAwMDBaME8xCzAJBgNVBAYTAlVTMSkwJwYDVQQKEyBJbnRlcm5ldCBT
ZWN1cml0eSBSZXNlYXJjaCBHcm91cDEVMBMGA1UEAxMMSVNSRyBSb290IFgyMHYw
EAYHKoZIzj0CAQYFK4EEACIDYgAEzZvVn4CDCuwJSvMWSj5cz3es3mcFDR0HttwW
+1qLFNvicWDEukWVEYmO6gbf9yoWHKS5xcUy4APgHoIYOIvXRdgKam7mAHf7AlF9
ItgKbppbd9/w+kHsOdx1ymgHDB/qo0IwQDAOBgNVHQ8BAf8EBAMCAQYwDwYDVR0T
AQH/BAUwAwEB/zAdBgNVHQ4EFgQUfEKWrt5LSDv6kviejM9ti6lyN5UwCgYIKoZI
zj0EAwMDaAAwZQIwe3lORlCEwkSHRhtFcP9Ymd70/aTSVaYgLXTWNLxBo1BfASdW
tL4ndQavEi51mI38AjEAi/V3bNTIZargCyzuFJ0nN6T5U6VR5CmD1/iQMVtCnwr1
/q4AaOeMSQ+2b1tbFfLn
-----END CERTIFICATE-----`

func TestPubliclyTrusted(t *testing.T) {
	got := Parse([]byte(isrgRootX2))
	if len(got) != 1 || !got[0].PubliclyTrusted || !strings.Contains(got[0].Subject, "ISRG Root X2") {
		t.Fatalf("ISRG Root X2: %+v, want publicly trusted", got)
	}
	block, _ := pem.Decode([]byte(isrgRootX2))
	root, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Other Root"},
		NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
	}
	issue := func(tmpl, parent *x509.Certificate, pub any) Cert {
		t.Helper()
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, key)
		if err != nil {
			t.Fatal(err)
		}
		c, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		return from(c)
	}
	// The root cross-signed by another CA: same subject and key.
	cross := &x509.Certificate{
		SerialNumber: big.NewInt(2), RawSubject: root.RawSubject,
		NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
	}
	if c := issue(cross, other, root.PublicKey); !c.PubliclyTrusted {
		t.Errorf("cross-signed root: %+v", c)
	}
	// An intermediate which the root issued (signed with another key here:
	// the signature is not checked).
	parent := *root
	parent.PublicKey = key.Public()
	inter := &x509.Certificate{
		SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "Public Intermediate"},
		NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
	}
	if c := issue(inter, &parent, key.Public()); !c.PubliclyTrusted || c.Issuer != root.Subject.String() {
		t.Errorf("intermediate of a public root: %+v", c)
	}
	// A leaf of the root is no CA: not public, it counts like any leaf.
	leaf := &x509.Certificate{SerialNumber: big.NewInt(4), Subject: pkix.Name{CommonName: "example.com"}, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	if c := issue(leaf, &parent, key.Public()); c.PubliclyTrusted {
		t.Errorf("leaf: %+v", c)
	}
	// A private CA.
	if c := issue(other, other, key.Public()); c.PubliclyTrusted {
		t.Errorf("private CA: %+v", c)
	}
}
