package web

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/secretdata"
	"github.com/guettli/konmon/internal/store"
)

func TestSecretData(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	other, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	const sentinel = "hunter2-sentinel"
	versions := []struct {
		rv   string
		data map[string][]byte
		to   *age.HybridIdentity
	}{
		{"1", map[string][]byte{"user": []byte("admin"), "password": []byte("old-" + sentinel)}, id},
		{"2", map[string][]byte{"user": []byte("admin"), "password": []byte(sentinel)}, id},
		// Stored again after a restart: left out.
		{"3", map[string][]byte{"user": []byte("admin"), "password": []byte(sentinel)}, id},
		{"4", map[string][]byte{"password": []byte(sentinel), "tls.key": {0xff, 0x00}}, id},
		// Another key (rotated): not decrypted.
		{"5", map[string][]byte{"password": []byte(sentinel)}, other},
		// The same as 4, after one not decrypted: not left out, changes not known.
		{"6", map[string][]byte{"password": []byte(sentinel), "tls.key": {0xff, 0x00}}, id},
		// Empty.
		{"7", map[string][]byte{}, id},
	}
	ref := store.ObjectRef{
		GVR: schema.GroupVersionResource{Version: "v1", Resource: "secrets"}, Kind: "Secret",
		Namespace: "shop", Name: "db", UID: "uid-db",
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		if _, err := tx.UpsertObject(ref, "5", "h", []byte(`{"kind":"Secret","metadata":{"name":"db"}}`), false, t0); err != nil {
			return err
		}
		for i, v := range versions {
			sealed, err := secretdata.Seal(&secretdata.Plain{UID: "uid-db", ResourceVersion: v.rv, Type: "Opaque", Data: v.data},
				[]age.Recipient{v.to.Recipient()})
			if err != nil {
				return err
			}
			if _, err := tx.AddSecretData(&store.SecretData{
				UID: "uid-db", Namespace: "shop", Name: "db",
				ResourceVersion: v.rv, ObservedAt: t0.Add(time.Duration(i) * time.Minute), Ciphertext: sealed,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Without identities: when, no keys, no values.
	h := (&Server{Store: st}).Handler()
	rec := get(t, h, "/api/objects/uid-db/secretdata", nil)
	if strings.Contains(rec.Body.String(), "password") {
		t.Errorf("keys without identity: %s", rec.Body)
	}
	var d SecretData
	get(t, h, "/api/objects/uid-db/secretdata", &d)
	if d.Decrypt || len(d.Versions) != 7 || d.Versions[0].ResourceVersion != "7" || d.Versions[0].Keys != nil {
		t.Errorf("without identity: %+v", d)
	}
	if rec := get(t, h, "/api/objects/uid-db/secretdata/2?key=password", nil); rec.Code != http.StatusNotFound {
		t.Errorf("value without identity: %d", rec.Code)
	}

	h = (&Server{Store: st, SecretIdentities: []age.Identity{id}}).Handler()
	for _, path := range []string{
		"/api/objects/uid-db/secretdata", "/api/objects/uid-db", "/api/search?q=hunter2",
		"/api/objects?resource=secrets",
	} {
		if rec := get(t, h, path, nil); strings.Contains(rec.Body.String(), "hunter2") || strings.Contains(rec.Body.String(), "admin") {
			t.Errorf("%s: a value: %s", path, rec.Body)
		}
	}
	d = SecretData{}
	get(t, h, "/api/objects/uid-db/secretdata", &d)
	rvs := make([]string, 0, len(d.Versions))
	for _, v := range d.Versions {
		rvs = append(rvs, v.ResourceVersion)
	}
	if !d.Decrypt || strings.Join(rvs, ",") != "7,6,5,4,2,1" {
		t.Fatalf("versions %v: %+v", rvs, d)
	}
	if v7 := d.Versions[0]; v7.Keys == nil || len(v7.Keys) != 0 || strings.Join(v7.Removed, ",") != "password,tls.key" {
		t.Errorf("empty: %+v", v7)
	}
	if v6 := d.Versions[1]; len(v6.Keys) != 2 || v6.Keys[0].Change != "" || v6.Keys[1].Change != "" || v6.Removed != nil {
		t.Errorf("after not decrypted: %+v", v6)
	}
	if d.Versions[2].Error == "" || d.Versions[2].Keys != nil {
		t.Errorf("other key: %+v", d.Versions[2])
	}
	d.Versions = d.Versions[2:]
	v4 := d.Versions[1]
	if len(v4.Keys) != 2 || !reflect.DeepEqual(v4.Keys[0], SecretKey{Name: "password", Size: len(sentinel)}) ||
		!reflect.DeepEqual(v4.Keys[1], SecretKey{Name: "tls.key", Size: 2, Binary: true, Change: "added"}) ||
		strings.Join(v4.Removed, ",") != "user" {
		t.Errorf("version 4: %+v", v4)
	}
	if k := d.Versions[2].Keys; len(k) != 2 || k[0].Change != "changed" || k[1].Change != "" {
		t.Errorf("version 2: %+v", d.Versions[2])
	}
	if k := d.Versions[3].Keys; len(k) != 2 || k[0].Change != "" || d.Versions[3].Type != "Opaque" {
		t.Errorf("version 1: %+v", d.Versions[3])
	}

	var val SecretValue
	get(t, h, "/api/objects/uid-db/secretdata/2?key=password", &val)
	if val.Value != sentinel || val.Base64 {
		t.Errorf("value: %+v", val)
	}
	if rec := get(t, h, "/api/objects/uid-db/secretdata/2?key=password", nil); rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("cache: %q", rec.Header().Get("Cache-Control"))
	}
	get(t, h, "/api/objects/uid-db/secretdata/4?key=tls.key", &val)
	if val.Value != "/wA=" || !val.Base64 {
		t.Errorf("binary: %+v", val)
	}
	for path, code := range map[string]int{
		"/api/objects/uid-db/secretdata/2?key=nope":     http.StatusNotFound,
		"/api/objects/uid-db/secretdata/9?key=password": http.StatusNotFound,
		"/api/objects/uid-db/secretdata/5?key=password": http.StatusUnprocessableEntity,
	} {
		if rec := get(t, h, path, nil); rec.Code != code {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	// Another Secret: nothing.
	if rec := get(t, h, "/api/objects/uid-other/secretdata/2?key=password", nil); rec.Code != http.StatusNotFound {
		t.Errorf("other uid: %d", rec.Code)
	}
}

func TestSecretDataTruncated(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	err = st.Update(ctx, func(tx *store.Tx) error {
		for i := range maxSecretVersions + 5 {
			if _, err := tx.AddSecretData(&store.SecretData{
				UID: "u", Namespace: "n", Name: "s",
				ResourceVersion: strconv.Itoa(i), ObservedAt: t0.Add(time.Duration(i) * time.Minute),
				Ciphertext: []byte("x"),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var d SecretData
	get(t, (&Server{Store: st}).Handler(), "/api/objects/u/secretdata", &d)
	if !d.Truncated || len(d.Versions) != maxSecretVersions || d.Versions[0].ResourceVersion != strconv.Itoa(maxSecretVersions+4) {
		t.Errorf("truncated %t, %d versions, newest %+v", d.Truncated, len(d.Versions), d.Versions[0])
	}
}

func TestDescribeSecretKey(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "shop.example.com"},
		NotBefore: t0, NotAfter: t0.Add(90 * 24 * time.Hour), DNSNames: []string{"shop.example.com"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	crt := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})

	k := SecretKey{Name: "tls.crt"}
	describe(&k, crt)
	if len(k.Certs) != 1 || k.Certs[0].Subject != "CN=shop.example.com" || !k.Certs[0].NotAfter.Equal(tmpl.NotAfter) ||
		k.Certs[0].DNSNames[0] != "shop.example.com" || k.PrivateKey != "" {
		t.Errorf("tls.crt: %+v", k)
	}
	k = SecretKey{Name: "tls.key"}
	describe(&k, keyPEM)
	if k.Certs != nil || k.PrivateKey != "PRIVATE KEY" {
		t.Errorf("tls.key: %+v", k)
	}
	// Combined: both.
	k = SecretKey{Name: "tls-combined.pem"}
	describe(&k, append(append([]byte{}, keyPEM...), crt...))
	if len(k.Certs) != 1 || k.PrivateKey != "PRIVATE KEY" {
		t.Errorf("combined: %+v", k)
	}
	k = SecretKey{Name: ".dockerconfigjson"}
	describe(&k, []byte(`{"auths":{"ghcr.io":{"auth":"c2VjcmV0"},"docker.io":{"auth":"c2VjcmV0"}}}`))
	if strings.Join(k.Registries, ",") != "docker.io,ghcr.io" {
		t.Errorf("dockerconfigjson: %+v", k)
	}
	k = SecretKey{Name: ".dockercfg"}
	describe(&k, []byte(`{"quay.io":{"auth":"c2VjcmV0"}}`))
	if strings.Join(k.Registries, ",") != "quay.io" {
		t.Errorf("dockercfg: %+v", k)
	}
	// Credentials in the names: left out.
	k = SecretKey{Name: ".dockerconfigjson"}
	userinfo := "https://user" + ":" + "x@ghcr.io"
	describe(&k, []byte(`{"auths":{"`+userinfo+`":{},"https://index.docker.io/v1/":{},"tokenvalue123":{},"admin:123456":{},"localhost:5000":{}}}`))
	if strings.Join(k.Registries, ",") != "index.docker.io/v1/,localhost:5000" {
		t.Errorf("credentials in names: %+v", k)
	}
	// A CA bundle: the first 5, the others counted.
	bundle := bytes.Repeat(crt, 7)
	k = SecretKey{Name: "ca.crt"}
	describe(&k, bundle)
	if len(k.Certs) != 5 || k.MoreCerts != 2 || !k.MoreExpire.Equal(tmpl.NotAfter) {
		t.Errorf("bundle: %d certs, %d more, %v", len(k.Certs), k.MoreCerts, k.MoreExpire)
	}
	k = SecretKey{Name: "password"}
	describe(&k, []byte("hunter2"))
	if !reflect.DeepEqual(k, SecretKey{Name: "password"}) {
		t.Errorf("password: %+v", k)
	}
}

func TestSecretDataDescribedOnce(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	cfg := []byte(`{"auths":{"ghcr.io":{}}}`)
	err = st.Update(ctx, func(tx *store.Tx) error {
		for i, pw := range []string{"a", "b"} {
			rv := strconv.Itoa(i + 1)
			sealed, err := secretdata.Seal(&secretdata.Plain{
				UID: "u", ResourceVersion: rv,
				Data: map[string][]byte{".dockerconfigjson": cfg, "pw": []byte(pw)},
			}, []age.Recipient{id.Recipient()})
			if err != nil {
				return err
			}
			if _, err := tx.AddSecretData(&store.SecretData{
				UID: "u", Namespace: "n", Name: "s", ResourceVersion: rv,
				ObservedAt: t0.Add(time.Duration(i) * time.Minute), Ciphertext: sealed,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var d SecretData
	get(t, (&Server{Store: st, SecretIdentities: []age.Identity{id}}).Handler(), "/api/objects/u/secretdata", &d)
	for _, v := range d.Versions {
		if len(v.Keys) != 2 || strings.Join(v.Keys[0].Registries, ",") != "ghcr.io" {
			t.Errorf("version %s: %+v", v.ResourceVersion, v.Keys)
		}
	}
}
