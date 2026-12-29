---
summary: ConfigMaps with credentials in plain text, found by their format
---

Everyone who may read ConfigMaps gets the credential: a read-only role, a dump, a backup. Secrets have their own RBAC permission and can be encrypted at rest.

The check looks at the values of `data`, by format: private keys (PEM, PGP, and base64-encoded PEM such as the `client-key-data` of a kubeconfig; not certificates), JSON Web Tokens, GitHub, GitLab and Slack tokens, Slack webhooks, AWS access key IDs, Rancher tokens, passwords in URLs, and command line flags like `--password=...` in a config file. References (`$VAR`, `${VAR}`), placeholders (`{{ ... }}`, `<...>`, `****`) and values which look like names are not reported. There is one finding per key; findings never contain the value.

The check is off by default: it makes konmon store all ConfigMaps in its database, which grows with many or large ConfigMaps (Helm charts, dashboards). Enable it with `--enable-check credential-in-configmap`.

## Fix

Move the credential into a Secret and use it from there (`secretKeyRef`, a Secret volume). Rotate it: it has been readable for everyone who may read the ConfigMap.
