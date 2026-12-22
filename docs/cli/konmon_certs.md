## konmon certs

List the certificates and tokens of the cluster, the soonest expiring first

### Synopsis

List the certificates and tokens of the cluster and when they expire, the
soonest first:

  - cert-manager Certificates (status.notAfter),
  - the CA bundles of admission webhooks, APIServices and CRD conversion
    webhooks,
  - certificates and tokens in Secrets: TLS Secrets, CA bundles,
    kubeconfigs (client certificates, tokens, CAs), Argo CD clusters, JWTs
    with an expiry time. The certificate of a listed cert-manager
    Certificate is not listed again from its Secret (ca.crt is). Helm
    release and service account token Secrets are not read. Of Secrets
    only the expiry times, subjects and issuers are kept; needs list on
    secrets.
  - certificates in ConfigMaps (data and binaryData): CA bundles,
    kube-root-ca.crt, trust-manager targets. A ConfigMap copied into many
    namespaces under one name is one row (kube-system first): "(+N more)";
    in JSON, objects lists all copies as namespace/name. Needs list on
    configmaps.

Publicly trusted certificates (the roots of the Mozilla trust store and
the CAs they issue) are left out of Secrets and ConfigMaps: a trust store
would list a hundred of them. Every other certificate is listed, also an
old CA left in a bundle after a rotation, which the checks do not report:
--within may list more than the checks alert on.

With --within only those which expire within that time (or have expired)
are listed, for scripts and CI. Exit code 1: there is one; 2: there is
none, but something could not be listed; 3: konmon could not check.

Examples:
  konmon certs
  konmon certs -n my-app
  konmon certs --within 30d
  konmon certs -o json

```
konmon certs [flags]
```

### Options

```
      --context string      Kubeconfig context to use. Default: current context.
  -h, --help                help for certs
      --kubeconfig string   Path of the kubeconfig file. Default: $KUBECONFIG or ~/.kube/config, or the in-cluster config.
  -n, --namespace strings   Only certificates of objects in these namespaces (cluster-scoped ones like webhooks are left out). Comma-separated, glob patterns allowed.
  -o, --output string       Output format: table or json. (default "table")
      --within string       Only those which expire within this time (e.g. 30d, 12h) or have expired, and exit with 1 if there is one.
```

### Options inherited from parent commands

```
      --db string          Path of the SQLite database. (default "konmon.db")
      --log-level string   Log level: debug, info, warn, error. (default "info")
```

### SEE ALSO

* [konmon](konmon.md)	 - Kubernetes Condition Monitor

