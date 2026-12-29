---
summary: a Rancher whose feature token-hashing is off
---

Without the feature `token-hashing`, Rancher stores its API tokens (`tokens.management.cattle.io`) in plain text. Anyone who can read that type, for example with a read-only role for "everything except Secrets", gets the tokens and can act as their users, admins included.

Rancher turns the feature on for upgrades from old versions, not for new installations. The value which counts is `status.lockedValue` (set by Rancher, e.g. with `--features` at install), else `spec.value`, else `status.default`.

## Fix

Turn the feature on: in the Rancher UI under Global Settings, Feature Flags, or with `kubectl patch features.management.cattle.io token-hashing --type merge -p '{"spec":{"value":true}}'`. Rancher then hashes the existing tokens too. It cannot be turned off again. Rotate the tokens which were readable.
