---
summary: "CA bundles which expire soon: the caBundle of admission webhooks, of aggregated APIs (APIService) and of CRD conversion webhooks"
---

The API server uses the `caBundle` of a webhook (`ValidatingWebhookConfiguration`, `MutatingWebhookConfiguration`), of an aggregated API (`APIService`) and of a CRD conversion webhook to verify the server it calls. Once the CA in it expires, the API server no longer trusts the webhook or API: admission fails (deploys break, or pass unchecked, depending on the webhook's `failurePolicy`), the aggregated API is gone, and objects of the CRD can no longer be converted.

Only the CAs and self-signed certificates of a bundle count, as for the API server: a leaf certificate pasted with its chain does not. Private CAs are grouped by subject, and the longest-living valid one of each group counts, so a rotation (old and new CA in the bundle) is quiet; of the groups, the one which expires first counts. An expired group counts only if no group is still valid. An `APIService` with `insecureSkipTLSVerify` does not use its `caBundle` and is not checked.

The thresholds are the same in all `*-expires-soon` checks: a warning once 75% of the lifetime (`notBefore` to `notAfter`) has passed and at most 30 days are left, critical once 85% has passed and at most 7 days are left, or when it has expired. The percentage keeps short-lived credentials which are renewed on time quiet, the days keep a 10-year CA quiet for years. Set them for all these checks at once, e.g. `--check-param '*-expires-soon.warningPercent=80'`.

## Fix

Renew the CA and update the `caBundle`. Usually a tool writes it, e.g. cert-manager's CA injector or the operator of the webhook: check that it runs.

## Parameters

- `warningPercent`: report a warning once this share of the lifetime has passed (and `warningDays` holds).
- `warningDays`: report a warning once at most this many days are left (and `warningPercent` holds).
- `criticalPercent`: report critical once this share of the lifetime has passed (and `criticalDays` holds).
- `criticalDays`: report critical once at most this many days are left (and `criticalPercent` holds).
