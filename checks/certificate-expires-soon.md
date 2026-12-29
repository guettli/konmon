---
summary: cert-manager Certificates which expire soon (status.notAfter) but should have been renewed
---

cert-manager renews a Certificate at `status.renewalTime`, by default at 2/3 of its lifetime: 30 days before the end for a 90 day Let's Encrypt certificate. Nothing is reported before that time. A finding means the renewal is due but has not happened, so the certificate in the Secret (`spec.secretName`) expires at `status.notAfter` unless the renewal succeeds. The message adds the `Ready` condition when it is not `True`, which usually says why the renewal failed.

The thresholds are the same in all `*-expires-soon` checks: warning once 75% of the lifetime (from `notBefore` to `notAfter`) has passed and at most 30 days are left, critical once 85% has passed and at most 7 days are left, or when it has expired. The percentage keeps short-lived credentials which are renewed on time quiet, the days keep a 10-year CA quiet for years. Set them for all these checks at once, e.g. `--check-param '*-expires-soon.warningPercent=80'`.

## Fix

Look at why the renewal fails: the `Ready` condition in the message, `kubectl describe certificate NAME` and its CertificateRequests, Orders and Challenges, and the logs of cert-manager.

## Parameters

- `warningPercent`: warning once this share of the lifetime has passed (and at most `warningDays` are left).
- `warningDays`: warning once at most this many days are left (and `warningPercent` has passed).
- `criticalPercent`: critical once this share of the lifetime has passed (and at most `criticalDays` are left).
- `criticalDays`: critical once at most this many days are left (and `criticalPercent` has passed).
