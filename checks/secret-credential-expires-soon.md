---
summary: "certificates and tokens in Secrets which expire soon: TLS Secrets, CA bundles, kubeconfigs (client certificates, tokens and CAs: Cluster API, tools which deploy to another cluster), the credentials of Argo CD clusters, and JWTs with an expiry time"
---

When the credential expires, whatever uses it fails: TLS handshakes, logins to another cluster, API calls with the token. The message names the key of the Secret, what was found there, the expiry time and the subject.

In a chain (a leaf first) the leaf counts. Of a bundle (a CA first) its private CAs count, grouped by subject, so that a rotation (old and new CA side by side) is quiet. The same certificate in several keys (e.g. `tls.crt` and `fullchain.pem`) is reported once. A token without an issue time (`iat`, `nbf`) is reported only when it has expired: its lifetime is not known.

Secrets which cert-manager manages are left to `certificate-expires-soon`. Helm release Secrets and service account token Secrets are not read. konmon reads the data of Secrets only to find these credentials (every `--credentials-interval`); the check sees the expiry times, subjects and issuers, never the data.

The thresholds are the same in all `*-expires-soon` checks: warning once 75% of the lifetime (from `notBefore` to `notAfter`) has passed and at most 30 days are left, critical once 85% has passed and at most 7 days are left, or when it has expired. The percentage keeps short-lived credentials which are renewed on time quiet, the days keep a 10-year CA quiet for years. Set them for all these checks at once, e.g. `--check-param '*-expires-soon.warningPercent=80'`.

## Fix

Renew the credential where it comes from and update the Secret, or let a tool such as cert-manager renew it.

## Parameters

- `warningPercent`: warning once this share of the lifetime has passed (and at most `warningDays` are left).
- `warningDays`: warning once at most this many days are left (and `warningPercent` has passed).
- `criticalPercent`: critical once this share of the lifetime has passed (and at most `criticalDays` are left).
- `criticalDays`: critical once at most this many days are left (and `criticalPercent` has passed).
