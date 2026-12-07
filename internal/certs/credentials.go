package certs

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"k8s.io/client-go/tools/clientcmd"
)

// Credential is a certificate or a token found in the data of a Secret:
// only what expiry checks need, never the secret values.
type Credential struct {
	// Key of the Secret's data which holds it.
	Key string
	// What it is: "certificate", "client certificate of user admin in the
	// kubeconfig", "bearer token of Argo CD cluster prod", ...
	What string
	// Certificates, in the order of the data; nil for a token.
	Certificates []Cert
	// Token; nil for certificates.
	Token *Token
}

// Token is a JWT with an expiry time (exp).
type Token struct {
	Subject, Issuer string
	// IssuedAt is iat, or nbf; zero if the token has neither.
	IssuedAt time.Time
	NotAfter time.Time
}

// argoCDClusterLabel marks the Secrets of the clusters Argo CD deploys to.
const argoCDClusterLabel = "argocd.argoproj.io/secret-type"

// FromSecret finds the certificates and tokens in the data of a Secret:
// PEM or DER certificates (also base64 of them) in any key, kubeconfigs
// (client certificates, tokens and CAs), the config of an Argo CD cluster
// Secret, and JWTs with an expiry time. Keys, passwords and other values
// are not kept.
func FromSecret(labels map[string]string, data map[string][]byte) []Credential {
	var out []Credential
	for _, key := range slices.Sorted(maps.Keys(data)) {
		v := data[key]
		if labels[argoCDClusterLabel] == "cluster" && key == "config" {
			out = append(out, argoCD(key, clusterName(data), v)...)
			continue
		}
		if creds, ok := kubeconfig(key, v); ok {
			out = append(out, creds...)
			continue
		}
		if c := Parse(v); c != nil {
			out = append(out, Credential{Key: key, What: "certificate", Certificates: c})
			continue
		}
		if t := ParseJWT(string(v)); t != nil {
			out = append(out, Credential{Key: key, What: "token", Token: t})
		}
	}
	return out
}

// clusterName names an Argo CD cluster: its name, or its server.
func clusterName(data map[string][]byte) string {
	if n := strings.TrimSpace(string(data["name"])); n != "" {
		return n
	}
	return strings.TrimSpace(string(data["server"]))
}

// argoCD reads the config of an Argo CD cluster Secret
// (https://argo-cd.readthedocs.io/en/stable/operator-manual/declarative-setup/#clusters).
// certData and caData are PEM, base64 in the JSON ([]byte in Argo CD's
// Go type).
func argoCD(key, cluster string, data []byte) []Credential {
	var cfg struct {
		BearerToken     string `json:"bearerToken"`
		TLSClientConfig struct {
			CertData []byte `json:"certData"`
			CAData   []byte `json:"caData"`
		} `json:"tlsClientConfig"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return nil
	}
	of := " of Argo CD cluster " + cluster
	var out []Credential
	if c := Parse(cfg.TLSClientConfig.CertData); c != nil {
		out = append(out, Credential{Key: key, What: "client certificate" + of, Certificates: c})
	}
	if c := Parse(cfg.TLSClientConfig.CAData); c != nil {
		out = append(out, Credential{Key: key, What: "CA" + of, Certificates: c})
	}
	if t := ParseJWT(cfg.BearerToken); t != nil {
		out = append(out, Credential{Key: key, What: "bearer token" + of, Token: t})
	}
	return out
}

// kubeconfig reads a kubeconfig; ok is false if data is none.
func kubeconfig(key string, data []byte) ([]Credential, bool) {
	if !bytes.Contains(data, []byte("clusters")) && !bytes.Contains(data, []byte("users")) {
		return nil, false
	}
	cfg, err := clientcmd.Load(data)
	if err != nil || len(cfg.Clusters) == 0 && len(cfg.AuthInfos) == 0 {
		return nil, false
	}
	var out []Credential
	for _, name := range slices.Sorted(maps.Keys(cfg.AuthInfos)) {
		u := cfg.AuthInfos[name]
		if c := Parse(u.ClientCertificateData); c != nil {
			out = append(out, Credential{Key: key, What: "client certificate of user " + name + " in the kubeconfig", Certificates: c})
		}
		if t := ParseJWT(u.Token); t != nil {
			out = append(out, Credential{Key: key, What: "token of user " + name + " in the kubeconfig", Token: t})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Clusters)) {
		if c := Parse(cfg.Clusters[name].CertificateAuthorityData); c != nil {
			out = append(out, Credential{Key: key, What: "CA of cluster " + name + " in the kubeconfig", Certificates: c})
		}
	}
	return out, true
}

// ParseJWT returns the subject, issuer and times of a JWT which has an
// expiry time (exp); nil for anything else. The signature is not checked:
// this is about when it expires, not whether to trust it.
func ParseJWT(s string) *Token {
	s = strings.TrimSpace(s)
	parts := strings.Split(s, ".")
	if len(parts) != 3 || len(s) > 64<<10 {
		return nil
	}
	var header struct {
		Alg string `json:"alg"`
	}
	if h, err := base64.RawURLEncoding.DecodeString(parts[0]); err != nil || json.Unmarshal(h, &header) != nil || header.Alg == "" {
		return nil
	}
	p, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims struct {
		Sub string   `json:"sub"`
		Iss string   `json:"iss"`
		Exp *float64 `json:"exp"`
		Iat *float64 `json:"iat"`
		Nbf *float64 `json:"nbf"`
	}
	// An exp beyond the year 9999 (or before 1970) is not a time a check
	// can work with.
	if json.Unmarshal(p, &claims) != nil || claims.Exp == nil || *claims.Exp < 0 || *claims.Exp > 253402300799 {
		return nil
	}
	unix := func(f float64) time.Time { return time.Unix(int64(f), 0).UTC() }
	t := &Token{Subject: claims.Sub, Issuer: claims.Iss, NotAfter: unix(*claims.Exp)}
	valid := func(f *float64) bool { return f != nil && *f >= 0 && *f <= *claims.Exp }
	switch {
	case valid(claims.Iat):
		t.IssuedAt = unix(*claims.Iat)
	case valid(claims.Nbf):
		t.IssuedAt = unix(*claims.Nbf)
	}
	return t
}
