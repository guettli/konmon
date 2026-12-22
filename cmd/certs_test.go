package cmd

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/guettli/konmon/internal/certs"
)

func testCA(t *testing.T, cn string, notAfter time.Time) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn},
		NotBefore: notAfter.Add(-24 * time.Hour), NotAfter: notAfter, IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestCertRows(t *testing.T) {
	at := time.Date(2027, 1, 2, 3, 4, 0, 0, time.UTC)
	ca := testCA(t, "op-ca", at)
	webhooks := func(kind, name string, hooks ...string) *unstructured.Unstructured {
		list := make([]any, 0, len(hooks))
		for _, h := range hooks {
			list = append(list, map[string]any{"name": h, "clientConfig": map[string]any{"caBundle": ca}})
		}
		return &unstructured.Unstructured{Object: map[string]any{"kind": kind, "metadata": map[string]any{"name": name}, "webhooks": list}}
	}
	crd := func(name string) *unstructured.Unstructured {
		clientConfig := map[string]any{"caBundle": ca}
		return &unstructured.Unstructured{Object: map[string]any{
			"kind":     "CustomResourceDefinition",
			"metadata": map[string]any{"name": name},
			"spec":     map[string]any{"conversion": map[string]any{"webhook": map[string]any{"clientConfig": clientConfig}}},
		}}
	}
	insecure := &unstructured.Unstructured{Object: map[string]any{
		"kind": "APIService", "metadata": map[string]any{"name": "v1.x"},
		"spec": map[string]any{"caBundle": ca, "insecureSkipTLSVerify": true},
	}}
	rows := make([]certRow, 0, 8)
	for _, o := range []*unstructured.Unstructured{webhooks("ValidatingWebhookConfiguration", "op", "a.op", "b.op"), crd("b.op.io"), crd("a.op.io"), insecure} {
		rows = append(rows, caBundleRows(o)...)
	}
	got := groupSameCert(rows)
	if len(got) != 2 || got[0].What != "2 CA bundles" || got[0].Name != "op" ||
		got[1].Name != "a.op.io" || got[0].Whats[0] != "op: CA bundle of webhook a.op" || len(got[1].Objects) != 2 || !got[1].NotAfter.Equal(at) || !got[1].IsCA {
		t.Fatalf("rows = %+v", got)
	}

	cert := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "web", "namespace": "app"},
		"spec":     map[string]any{"secretName": "web-tls", "dnsNames": []any{"a.example", "b.example"}, "issuerRef": map[string]any{"kind": "ClusterIssuer", "name": "le"}},
		"status": map[string]any{
			"notAfter": "2027-01-02T03:04:00Z", "notBefore": "2026-10-04T03:04:00Z",
			"conditions": []any{map[string]any{"type": "Ready", "status": "False", "reason": "Failed"}},
		},
	}}
	row, ok := certificateRow(cert)
	if !ok || row.Subject != "a.example,b.example" || row.Issuer != "ClusterIssuer le" || row.What != "Secret web-tls" || row.Note != "Ready=False Failed" {
		t.Errorf("certificate row = %+v", row)
	}
	unstructured.RemoveNestedField(cert.Object, "status", "notAfter")
	if _, ok := certificateRow(cert); ok {
		t.Error("a Certificate which is not issued yet has a row")
	}

	tok := credentialRows("ns", "s", certs.Credential{
		Key: "config", What: "bearer token of Argo CD cluster prod",
		Token: &certs.Token{Subject: "argocd-manager", NotAfter: at},
	})
	if len(tok) != 1 || tok[0].What != "config: bearer token of Argo CD cluster prod" || tok[0].NotBefore != nil {
		t.Errorf("token rows = %+v", tok)
	}

	now := at.Add(-10 * 24 * time.Hour)
	r := certReport{Certificates: append(got, tok...)}
	r.keepWithin(now.Add(5 * 24 * time.Hour))
	if len(r.Certificates) != 0 || r.Hidden != 3 {
		t.Errorf("within 5 days: %+v", r)
	}
	var out bytes.Buffer
	if err := printCerts(&out, certReport{Certificates: got}, now); err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(strings.Fields(out.String()), " "); !strings.Contains(text,
		"2027-01-02 03:04 10d - ValidatingWebhookConfiguration/op 2 CA bundles CN=op-ca (CA) 2027-01-02 03:04 10d - CustomResourceDefinition/a.op.io (+1 more)") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestParseWithin(t *testing.T) {
	for in, want := range map[string]time.Duration{"30d": 30 * 24 * time.Hour, "12h": 12 * time.Hour, "0d": 0} {
		if got, err := parseWithin(in); err != nil || got != want {
			t.Errorf("parseWithin(%q) = %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "x", "-1h", "-3d"} {
		if _, err := parseWithin(in); err == nil {
			t.Errorf("parseWithin(%q): no error", in)
		}
	}
	if got := left(time.Unix(0, 0), time.Unix(3*86400, 0)); got != "expired 3d ago" {
		t.Errorf("left = %q", got)
	}
}

// A CA and a serving certificate with the same subject, issuer and expiry
// are two rows.
func TestGroupSameCertKeepsCAApart(t *testing.T) {
	at := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := groupSameCert([]certRow{
		{Kind: "APIService", Name: "a", Subject: "CN=x", Issuer: "CN=x", NotAfter: at, IsCA: true},
		{Kind: "APIService", Name: "a", Subject: "CN=x", Issuer: "CN=x", NotAfter: at},
	})
	if len(rows) != 2 {
		t.Errorf("rows = %+v", rows)
	}
}

// isrgRootX2 is a root of the Mozilla trust store.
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

func TestConfigMapRows(t *testing.T) {
	at := time.Date(2027, 1, 2, 3, 4, 0, 0, time.UTC)
	pemOf := func(cn string) string {
		b, err := base64.StdEncoding.DecodeString(testCA(t, cn, at))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	cluster := pemOf("cluster-ca")
	block, _ := pem.Decode([]byte(pemOf("der-ca")))
	cm := func(ns, name string, data map[string]string, bin map[string][]byte) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}, Data: data, BinaryData: bin}
	}
	rows := make([]certRow, 0, 5)
	for _, c := range []*corev1.ConfigMap{
		cm("default", "kube-root-ca.crt", map[string]string{"ca.crt": cluster}, nil),
		cm("kube-system", "kube-root-ca.crt", map[string]string{"ca.crt": cluster}, nil),
		cm("apps", "kube-root-ca.crt", map[string]string{"ca.crt": cluster}, nil),
		// A trust store: the public root is left out, the private CA stays.
		cm("apps", "trust", map[string]string{"bundle.pem": isrgRootX2 + "\n" + pemOf("corp-ca"), "config.yaml": "a: b"},
			map[string][]byte{"ca.der": block.Bytes}),
	} {
		rows = append(rows, configMapRows(c)...)
	}
	got := groupConfigMapCopies(rows)
	if len(got) != 3 {
		t.Fatalf("rows = %+v", got)
	}
	root := got[0]
	if root.Name != "kube-root-ca.crt" || root.Namespace != "kube-system" || root.What != "ca.crt: certificate" ||
		strings.Join(root.Objects, ",") != "kube-system/kube-root-ca.crt,apps/kube-root-ca.crt,default/kube-root-ca.crt" {
		t.Errorf("copies = %+v", root)
	}
	if got[1].Name != "trust" || got[1].What != "bundle.pem: certificate" || got[1].Subject != "CN=corp-ca" || got[1].Objects != nil {
		t.Errorf("trust store = %+v", got[1])
	}
	if got[2].What != "ca.der: certificate" || got[2].Subject != "CN=der-ca" {
		t.Errorf("binaryData = %+v", got[2])
	}
	var out bytes.Buffer
	if err := printCerts(&out, certReport{Certificates: got[:1]}, at.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(strings.Fields(out.String()), " "); !strings.Contains(text,
		"kube-system ConfigMap/kube-root-ca.crt (+2 more) ca.crt: certificate CN=cluster-ca (CA)") {
		t.Errorf("output:\n%s", out.String())
	}
}
