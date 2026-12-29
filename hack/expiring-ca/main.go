// Command expiring-ca prints a self-signed CA certificate (PEM) which was
// issued -age ago and expires in -left, for hack/e2e.sh: openssl before 3.4
// cannot set a notBefore in the past.
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"flag"
	"log"
	"math/big"
	"os"
	"time"
)

func main() {
	cn := flag.String("cn", "konmon e2e private CA", "common name")
	age := flag.Duration("age", 365*24*time.Hour, "time since notBefore")
	left := flag.Duration("left", 3*24*time.Hour, "time until notAfter")
	flag.Parse()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(now.UnixNano()),
		Subject:               pkix.Name{CommonName: *cn},
		NotBefore:             now.Add(-*age),
		NotAfter:              now.Add(*left),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		log.Fatal(err)
	}
	if err := pem.Encode(os.Stdout, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
		log.Fatal(err)
	}
}
