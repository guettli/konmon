---
summary: "credentials in plain text in the containers of Pods and workloads: env values and command line flags with a credential name, and credentials with an unmistakable format in env, args and command"
---

Everyone who may read the object gets the credential: a read-only role, a dump, a backup, konmon's database. Secrets have their own RBAC permission and can be encrypted at rest. Findings never contain the value.

**Credential names:** env names like `API_TOKEN`, `DB_PASSWORD`, `dbPassword`, `API_KEY`, and flags like `--password=...` or `--password VALUE`. A name ends in `TOKEN`, `PASSWORD`, `PASSWD`, `PASS`, `SECRET`, `APIKEY`, `PASSPHRASE`, or `API_KEY`, `ACCESS_KEY`, `PRIVATE_KEY`, `SECRET_KEY`, `AUTH_KEY`, `MASTER_KEY`, `ENCRYPTION_KEY`, `SIGNING_KEY`. A credential name whose value comes from a ConfigMap (`configMapKeyRef`) is reported too.

Not reported: names which only refer to a credential (`TOKEN_FILE`, `SECRET_NAME`, `PASSWORD_MIN_LENGTH`), and values which are references (`$VAR`, `$(VAR)`, `${VAR}`), placeholders (`{{ ... }}`, `<...>`, `****`), paths, numbers, booleans, or names: lowercase words with hyphens, dots or digits, such as the name of a Secret or a mode like `experimental`. Known default passwords like `admin` are reported, although they look like names.

**Formats**, anywhere in env, `args` and `command`: private keys (PEM, PGP, base64-encoded PEM), JSON Web Tokens, GitHub, GitLab and Slack tokens, Slack webhooks, AWS access key IDs, Rancher tokens and passwords in URLs. The `credential-in-configmap` check looks for them in ConfigMaps.

Pods of a workload, ReplicaSets of a Deployment and Jobs of a CronJob are reported via the workload. The rules are those of `kubenorm norm --redact-secrets`, a bit stricter.

## Fix

Move the credential into a Secret and use it from there (`valueFrom.secretKeyRef`, `envFrom`, a Secret volume). Rotate it: it has been readable for everyone who may read the object.
