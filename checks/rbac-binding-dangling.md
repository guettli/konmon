---
summary: RoleBindings and ClusterRoleBindings which reference a Role or ClusterRole that does not exist
from: [Popeye]
---

A binding whose Role or ClusterRole does not exist grants nothing. Often the role was deleted (an uninstalled app) and the binding was left behind, or the name has a typo and the subjects lack the permissions they should have. If someone later creates a role of that name, the binding grants it at once.

Missing ServiceAccount subjects are not reported (Popeye does): they are common and harmless, e.g. bindings of controllers which k3s runs in-process, or of Flux controllers which are not installed.

## Fix

Delete the binding if it is left over, or correct `roleRef` (a binding's `roleRef` cannot be changed: delete it and create it again), or create the missing role.
