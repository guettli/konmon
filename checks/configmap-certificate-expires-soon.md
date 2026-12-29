---
summary: "certificates in ConfigMaps which expire soon: CA bundles (kube-root-ca.crt, trust-manager Bundles, istio-ca-root-cert, the CAs of an application), certificate chains, in data (PEM) and binaryData (PEM or DER)"
---

A client which trusts an expired CA, or a server which presents an expired certificate, fails the TLS handshake. Certificates in ConfigMaps are often copied there once and forgotten.

konmon reads the certificates of each key in `data` (PEM) and `binaryData` (PEM or DER), and picks the one which counts:

- of a chain (a leaf first): the leaf;
- of a bundle (a CA first): its private CAs, grouped by subject, and the group which expires first. An old CA next to a newer one of the same subject does not count, so a CA rotation is quiet.

Publicly trusted CAs (the Mozilla trust store) count only in a bundle of nothing else. A trust store with hundreds of public CAs is quiet while one of them expires, but a private CA mixed into it (trust-manager with `useDefaultCAs`) is reported.

The same certificate in several keys (`ca.crt`, `ca-bundle.pem`) is reported once. A ConfigMap which is copied into many namespaces (`kube-root-ca.crt`, trust-manager targets) is reported once: in `kube-system` if it is there, else in the first namespace by name.

ConfigMaps are checked from memory and not stored in konmon's database (`store: false`): the web UI does not show them.

The thresholds are the same in all `*-expires-soon` checks: warning once a share of the lifetime (`notBefore` to `notAfter`) has passed and few days are left, critical later, or when the certificate has expired. The share keeps short-lived certificates which are renewed on time quiet, the days keep a 10-year CA quiet for years. Set them for all these checks at once, e.g. `--check-param '*-expires-soon.warningPercent=80'`.

## Fix

Renew the certificate or rotate the CA at its source, and put the new one into the ConfigMap (with trust-manager: into the source of the Bundle). During a CA rotation, keep the old and the new CA in the bundle until nothing uses the old one.

## Parameters

- `warningPercent`: warning once this percentage of the lifetime has passed and at most `warningDays` are left.
- `warningDays`: warning once at most this many days are left and `warningPercent` of the lifetime has passed.
- `criticalPercent`: critical once this percentage of the lifetime has passed and at most `criticalDays` are left.
- `criticalDays`: critical once at most this many days are left and `criticalPercent` of the lifetime has passed. An expired certificate is always critical.
