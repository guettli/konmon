---
summary: admission webhooks whose Service does not exist or has no ready endpoints
from: [k8sgpt]
---

The API server calls an admission webhook for every request it matches. If its Service does not exist or has no ready endpoints, the call fails. With `failurePolicy: Fail` (the default) the API server then rejects every such request: that is critical, as it can block deployments, or even the webhook's own Pods if they are matched. With `failurePolicy: Ignore` the API server skips the webhook: the cluster is degraded, not blocked, and the finding is a warning.

There is one finding per webhook. Webhooks with a `url` instead of a Service are outside the cluster and not checked, nor are Services without selector and `ExternalName` Services.

This is common for a short time while the webhook's Pods restart, or after the app which installed the webhook was uninstalled without its webhook configuration.

## Fix

Start the webhook's Pods (check the Deployment the Service selects), or, if the app was removed, delete the left-over `MutatingWebhookConfiguration` or `ValidatingWebhookConfiguration`.
