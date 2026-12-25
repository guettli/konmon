---
summary: "hosts of an Ingress, a Gateway listener or a Traefik IngressRoute which the certificate in their TLS Secret does not cover: the server falls back to another (its default) certificate, which clients usually reject"
---

Typical causes: a host was added to the Ingress but not to the certificate (a hand-made Secret, or a cert-manager Certificate with its own `dnsNames`), or two Ingresses share a Secret.

Only the subjectAltName DNS names count, since clients ignore the common name; a certificate without DNS names is reported as such. `*.example.com` covers `a.example.com`, not `a.b.example.com` nor `example.com`. The certificate is the first one in `tls.crt`, the one servers send. A TLS entry without hosts or Secret (the default certificate of the controller) is not checked.

**Gateway:** a listener picks among its `certificateRefs` by SNI, so one of them must cover its `hostname`. A Secret in another namespace counts only with a ReferenceGrant. Passthrough listeners and listeners without a `hostname` are not checked.

**Traefik:** the hosts are those of the ``Host(`...`)`` and `HostHeader` rules of the routes (not negated ones, not `HostRegexp`, not IP addresses). Traefik picks any certificate of its TLS store by SNI, so a host is fine when the Secret of any IngressRoute or the default certificate of the TLSStore `default` covers it. A route which gets its certificate from a `certResolver` (ACME) is not checked.

konmon reads the certificates of Secrets every `--credentials-interval`. A finding is reported after 30 minutes (with the default interval of 10m), so a certificate which cert-manager reissues for a new host is not reported.

## Fix

Add the host to the certificate (for cert-manager: to `dnsNames` of the Certificate, or let ingress-shim create it from the Ingress), or use a Secret whose certificate covers the host. Check the names with `kubectl get secret NAME -o jsonpath='{.data.tls\.crt}' | base64 -d | openssl x509 -noout -ext subjectAltName`.
