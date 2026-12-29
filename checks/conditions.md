---
summary: "unhealthy entries of status.conditions; a failed Job of a CronJob (and its Pod) only until a newer run succeeded; a type whose polarity konmon does not know is info with details.polarity=guessed (level GUESS: shown, never alerts)"
from: [check-conditions]
---

Most controllers say in `status.conditions` how an object is doing: `Ready=False`, `Available=False`, `Stalled=True`. The message of a finding is like `Condition Ready=False Reason: message`, as `kubectl describe` shows it; the details have `status`, `reason` and `message`. Conditions with the same status, reason and message (e.g. `Failed` and `FailureTarget` both with `BackoffLimitExceeded`) are one finding, and a summary `Ready` condition which only repeats another condition is left out.

The hard part of a generic condition check is polarity: for most condition types `True` is good (`Ready`, `Available`), for some `False` is good (`MemoryPressure`, `Degraded`), and some are fine either way. The check has tables for that, built from known types and suffixes and prefixes of type names. A type which none of them knows, with status `True` or `False`, is reported as info with `details.polarity=guessed`: shown (level GUESS), but it never alerts. A status of `Unknown` is reported, not guessed.

Not reported:

- a known healthy state, e.g. a HorizontalPodAutoscaler at `minReplicas` which would like fewer replicas (`ScalingLimited=True TooFewReplicas`)
- a finished object: a completed Pod, a deleted Machine
- a Pod which has not restarted yet, for `podStartGraceSeconds` after its `Ready`, `ContainersReady` or `Initialized` condition became `False`: it is starting
- a failed Job of a CronJob (and its Pod) once a newer Job of the same CronJob has succeeded: the failed one stays until `failedJobsHistoryLimit` drops it, but it is history

A failed Job which no CronJob created, or whose CronJob had no successful run since, is still reported.

## Fix

The reason and message of the condition say what is wrong; `kubectl describe` the object and look at its events and the logs of its controller.

If a condition is reported wrongly (the polarity of a type of a CRD), teach konmon in the `conditions` section of the config file (see `docs/config.md`) instead of ignoring it, or override this check with your own file of the same name. If the CRD is public, please tell us so the built-in tables learn it.

## Parameters

- `podStartGraceSeconds`: how long a Pod which has not restarted yet may have `Ready=False`, `ContainersReady=False` and `Initialized=False` while it starts. 0 disables it.
- `rules`: the polarity of condition types, from the `conditions` section of the config file, keyed by `resource.group` (`resource` for the core group) or `"*"`, e.g. `{"widgets.example.com": {"healthyWhenFalse": ["Stalled"]}}`. Lists: `healthyWhenTrue`, `healthyWhenFalse`, `ignoreTypes`. It wins over the built-in tables; the list of known healthy states still applies. A taught type is still reported with its bad status, or with a status other than `True` and `False` unless it is in `ignoreTypes`.
