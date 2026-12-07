package certs

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func jwt(t *testing.T, claims map[string]any) string {
	t.Helper()
	enc := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return enc(map[string]string{"alg": "RS256", "typ": "JWT"}) + "." + enc(claims) + ".c2ln"
}

func whats(creds []Credential) string {
	s := make([]string, 0, len(creds))
	for _, c := range creds {
		s = append(s, c.Key+": "+c.What)
	}
	return strings.Join(s, "; ")
}

func TestFromSecret(t *testing.T) {
	at := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	cert, key := newPEM(t, "web.example", at)
	ca, _ := newPEM(t, "ca.example", at.Add(24*time.Hour))
	token := jwt(t, map[string]any{"sub": "deployer", "iss": "https://issuer", "exp": at.Unix(), "iat": at.Add(-time.Hour).Unix()})
	b64 := base64.StdEncoding.EncodeToString

	kubeconfig := `apiVersion: v1
kind: Config
clusters:
- name: prod
  cluster: {server: "https://prod:6443", certificate-authority-data: ` + b64(ca) + `}
users:
- name: admin
  user: {client-certificate-data: ` + b64(cert) + `, client-key-data: ` + b64(key) + `}
- name: robot
  user: {token: ` + token + `}
contexts: [{name: prod, context: {cluster: prod, user: admin}}]
`
	creds := FromSecret(nil, map[string][]byte{
		"tls.crt":    cert,
		"tls.key":    key,
		"ca.crt":     append(append([]byte{}, cert...), ca...),
		"value":      []byte(kubeconfig),
		"token":      []byte(token + "\n"),
		"password":   []byte("hunter2"),
		"no-exp.jwt": []byte(jwt(t, map[string]any{"sub": "x"})),
	})
	want := "ca.crt: certificate; tls.crt: certificate; token: token; " +
		"value: client certificate of user admin in the kubeconfig; value: token of user robot in the kubeconfig; " +
		"value: CA of cluster prod in the kubeconfig"
	if got := whats(creds); got != want {
		t.Errorf("FromSecret =\n%s\nwant\n%s", got, want)
	}
	tok := creds[2].Token
	if tok == nil || tok.Subject != "deployer" || tok.Issuer != "https://issuer" || !tok.NotAfter.Equal(at) || !tok.IssuedAt.Equal(at.Add(-time.Hour)) {
		t.Errorf("token = %+v", tok)
	}
	if c := creds[3].Certificates; len(c) != 1 || c[0].Subject != "CN=web.example" {
		t.Errorf("kubeconfig client certificate = %+v", c)
	}
}

func TestFromSecretArgoCD(t *testing.T) {
	at := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	cert, key := newPEM(t, "argocd-manager", at)
	ca, _ := newPEM(t, "ca", at.Add(time.Hour))
	cfg, err := json.Marshal(map[string]any{
		"bearerToken":     jwt(t, map[string]any{"exp": at.Unix()}),
		"tlsClientConfig": map[string]any{"certData": cert, "keyData": key, "caData": ca},
	})
	if err != nil {
		t.Fatal(err)
	}
	data := map[string][]byte{"name": []byte("prod"), "server": []byte("https://prod:6443"), "config": cfg}
	creds := FromSecret(map[string]string{"argocd.argoproj.io/secret-type": "cluster"}, data)
	want := "config: client certificate of Argo CD cluster prod; config: CA of Argo CD cluster prod; config: bearer token of Argo CD cluster prod"
	if got := whats(creds); got != want {
		t.Errorf("FromSecret =\n%s\nwant\n%s", got, want)
	}
	delete(data, "name")
	if got := whats(FromSecret(map[string]string{"argocd.argoproj.io/secret-type": "cluster"}, data)); !strings.Contains(got, "cluster https://prod:6443") {
		t.Errorf("without a name: %s", got)
	}
	// An exec or AWS login has nothing which expires.
	data["config"] = []byte(`{"execProviderConfig": {"command": "argocd-k8s-auth"}, "tlsClientConfig": {"insecure": false}}`)
	if got := FromSecret(map[string]string{"argocd.argoproj.io/secret-type": "cluster"}, data); got != nil {
		t.Errorf("exec: %+v", got)
	}
}

func TestParseJWT(t *testing.T) {
	for _, s := range []string{"", "a.b.c", "hunter2", "eyJhbGciOiJub25lIn0.e30.", jwt(t, map[string]any{"iat": 1}), jwt(t, map[string]any{"exp": 1e14}), jwt(t, map[string]any{"exp": -5})} {
		if got := ParseJWT(s); got != nil {
			t.Errorf("ParseJWT(%q) = %+v", s, got)
		}
	}
	if got := ParseJWT(jwt(t, map[string]any{"exp": 2, "nbf": 1})); got == nil || got.IssuedAt.Unix() != 1 || got.NotAfter.Unix() != 2 {
		t.Errorf("nbf: %+v", got)
	}
}
