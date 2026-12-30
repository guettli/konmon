# Ignoring findings: the config file

A finding which is fine (a false positive, or something you accept) is dropped by an ignore rule in a config file, `--config konmon.yaml` (for `run`, `check` and `findings`; repeatable, the rules are merged):

```yaml
ignore:
  - check: conditions
    resource: widgets.example.com   # resource.group
    namespace: team-*
    condition: Stalled
    message: "Waiting for upstream" # regular expression
    comment: Stalled=True while waiting for upstream is normal.   # required
    until: 2027-01-31               # optional, last day (UTC); then konmon warns and reports again
```

All fields which are set must match; `check`, `resource`, `namespace`, `name`, `condition`, `container` and `key` are globs, where `*` also matches `/` (quote a glob which starts with `*`: `name: "*-test"`). A `namespace` pattern never matches cluster-scoped objects. Unknown fields, a second YAML document (`---`) and a rule which matches everything are errors, so a typo never ignores everything or nothing. `message` is matched against the message of the finding; for the `conditions` check that is `Condition Stalled=True Waiting: Waiting for upstream` (type, status, reason, then the message of the condition; `Condition Stalled=True: …` without a reason). Until 2026-12 konmon quoted the message (`Condition Stalled=True Waiting "Waiting for upstream"`); a rule or `--ignore-finding-regex` written for that form still matches. A failing check (`check-error`) is only hidden by a rule with `check: check-error` and `key: <name of the failing check>`. `konmon check -o wide` (and `konmon findings -o wide`) prints the resource as `resource.group`, so a line of its output has what a rule needs. `konmon check` says how many findings were ignored; `konmon run` logs `finding ignored` with the rule.

`konmon findings --config new.yaml` applies the rules to the findings a running konmon stored, to try a stricter config before deploying it (findings which the running config already ignores are not stored). See [examples/konmon.yaml](../examples/konmon.yaml).

**Rules which hide nothing.** After the problem is fixed, or the object deleted, its rule stays and hides the next problem it happens to match. `konmon check --config konmon.yaml --unused-rules` lists, after the findings, the ignore and `acknowledged` rules (and `--ignore-finding-regex`) which match no finding of this run, which expired, and which expire within `--expiring-within` (default `14d`). Delete or renew them, but one run sees only this moment: a rule for a problem which comes back from time to time (a nightly Job, a rollout) matches nothing in between. Run it with the config files and flags of the deployed `konmon run` (`--exclude-namespace`, `--disable-check`, ...), since a rule for what a run leaves out looks unused; it does not combine with `-n` or check names. A rule only for checks which got no data (without `--use-db`, metrics-server, access to the kubelets or to Secrets) is listed as not known. `--fail-on-unused-rules` also exits 4 if it lists a rule other than those (unless there are findings for exit 1 or 2), for CI; with the default `--expiring-within` a gate fails two weeks before a rule expires, `--expiring-within 0d` turns that off. `konmon findings` cannot say this, because a running konmon does not store the findings it ignores.

## Acknowledged: real problems somebody looked at

An `acknowledged` rule has the fields of an ignore rule, but hides nothing: the findings it matches are still reported, alert and [escalate](#escalating-findings-which-stay) like any other. It records, in the config file only, that somebody knows about them, often with a ticket (alerts and the web UI do not show it):

```yaml
acknowledged:
  - check: pvc-not-bound
    namespace: db
    name: data
    comment: Known, the new storage class is on the way (ticket 7).
    until: 2027-02-28   # optional: then triage asks again
```

`konmon triage` does not ask about these findings again (its key **k** writes such a rule), and `--baseline` never hides them. After `until`, the rule does not match any more and triage asks again. Use it instead of an ignore rule when the problem is real but known: the alert stays, the list of findings to triage gets shorter.

## Teaching condition polarity

Most false positives of the `conditions` check are conditions of CRDs konmon does not know: is `True` or `False` healthy? Instead of ignoring them, teach konmon in the same file:

```yaml
conditions:
  widgets.example.com:              # resource.group; a bare name is the core group; "*" is any resource
    healthyWhenTrue:  [Synced]
    healthyWhenFalse: [Stalled, Degraded]
    ignoreTypes:      [LastSyncAttempted]   # informational: both values are fine
```

Unlike an ignore rule, a taught condition is still reported when it has its bad status, or a status other than `True`/`False` (e.g. `Unknown`; use `ignoreTypes` for types whose status is something else, like `Accepted`). The rules of the resource are looked at before `"*"`. Taught polarity wins over the built-in polarity tables of `checks/conditions.ts`; its list of known healthy states (specific reasons) still applies. If you replace `conditions.ts` with your own check, it gets the section as param `rules`. `konmon findings --config` applies only `ignore` rules, not `conditions` (stored findings are not evaluated again). If the CRD is public, please tell us (see [Improve konmon](../README.md#improve-konmon)) so everybody gets it.

## Escalating findings which stay

A warning which nobody fixes for an hour is not a warning any more: a database which crash-loops since the last reboot hides in a mail with a dozen other warnings. `escalate` rules raise the severity of a finding once it is open for `after`, so Alertmanager can route it differently (e.g. `severity="critical"` to a pager or a shorter `repeat_interval`):

```yaml
escalate:
  - after: 1h                       # required; a rule without match fields matches every finding
    comment: nothing stays broken for an hour   # optional
  - check: pod-container-restarts   # the match fields of an ignore rule
    namespace: prod-*
    after: 15m
  - namespace: dev-*
    after: 30m
    severity: warning               # critical (default) or warning
  - check: pv-released              # info: only a rule which names the check
    after: 720h
    severity: warning
```

The time counts from when konmon first saw the finding, not from when it fired. Rules are matched against the finding of each evaluation: prefer fields which do not change while the finding is open (`check`, `resource`, `namespace`, `name`, `condition`). A `message` which changes (`pod-container-restarts` says `CrashLoopBackOff` while the container waits and `not ready` while it runs) makes the severity, and so the alert, flip. A rule never lowers a severity; of several matching rules the highest severity wins. A rule without match fields does not escalate failing checks (`check-error`); name `check: check-error` for that. Info findings (best practice) never alert, unless a rule which names their check exactly (no glob pattern) raises them: a rule for every finding or for a namespace leaves them alone. If the severity flips back to info, the alert is resolved. Escalation changes the `severity` label of the alert: Alertmanager sees a new alert, and the one with the old severity is resolved. It applies to the alerts of `konmon run` only: `konmon check` and `konmon findings` show the severity of the check. `konmon run` logs `finding escalated` with the rule.

## Interactive: `konmon triage`

You don't have to write the file by hand. `konmon triage` walks through the open findings, grouped by pattern ("Stalled=True Waiting on 12 widgets"), and writes your answers to the config file (the last `--config`, or `.konmon.yaml` without it; a missing file is created and triage says so, comments are kept), after each decision:

```console
$ konmon triage --context prod
Created .konmon.yaml: the answers are written to it.
[1/7] conditions  widgets.example.com  Stalled=True Waiting   (warning)
      12 findings in 4 namespaces, the oldest for 9d
      e.g. team-a/widget-1: Condition Stalled=True Waiting: Waiting for upstream
      history: possibly normal for this type: Stalled=True on all 12 objects of widgets.example.com for at least 9d, all of them Ready=True. Suggestion: if that is right for this type, teach the polarity (t).
  Healthy is   t) True   f) False   b) both (informational)        for widgets.example.com; T F B: for all resources
  Ignore
  1) only team-a/widget-1                                         hides 1
  2) these findings in namespace team-a                           hides 3
  3) these findings everywhere                                    hides 12
  4) condition Stalled of widgets.example.com, any status and reason hides 14  (+2 more)
  5) every conditions finding of widgets.example.com              hides 15  (+3 more)
  6) every finding of check conditions                            hides 40  (+28 more)
  s) snooze 7d   k) keep (real problem)   ?) details   n) next   q) quit
> 3
  Ignored these findings everywhere. c) comment  u) undo
```

One key decides, without Enter (in a terminal; from a pipe, the answers are lines):

- **t**, **f**, **b** teach the polarity of the condition for this resource type: `True` is healthy, `False` is healthy, or both (informational, `ignoreTypes`). **T**, **F**, **B** teach it for all resources (`*`).
- **1**-**9** ignore with that scope, each with the number of findings it hides. The rule has no expiry.
- **s** snoozes: an ignore rule with `until`, after 7 days (`--snooze-for`, a number of days or a date). **k** keeps a real problem ([`acknowledged:`](#acknowledged-real-problems-somebody-looked-at), still alerts, not asked again).
- The rules get a comment like `triage 2026-12-01: ignored`. **c** replaces it with your own (a line: why it is fine, a ticket). **u** undoes the last answer and asks about its group again. Both act on the last answer, which the menu names, e.g. `u) undo the last answer: Ignored these findings everywhere [1/7]`.
- **?** shows the objects and, with `--from-db`/`--use-db`, the condition history. **n** or space: next group. **q** or Ctrl-C quits; the answers so far are saved.
- Enter is no answer, so the habit "3, Enter" does not skip the next group. Of a paste only the first key counts.
- An ignore rule which hides only part of a group (only one object) leaves the rest open: triage asks about them next. The counts leave out what earlier answers already hide. `konmon triage orphaned --config konmon.yaml` walks the orphans one by one, each with its own reason (like `korphan ignore`, but into the config file, not as an annotation in the cluster; the annotation `korphan.guettli.github.io/ignore` still works).
- Same flags as `konmon check` (`-n`, `--min-severity`, check names), or `--from-db` to triage the findings of a running konmon. Info findings (best practice) are hidden unless `--min-severity info` or the check is named (`konmon triage orphaned`); triage says how many.
- With history (`--from-db`, or `--use-db` for a live run), triage ranks condition findings and says why. It is deliberately cautious, it only hints:
    - **possibly normal for this type**: at least 2 objects, every object of the type has this status (not `Unknown`) since more than a day, and all of them are `Ready=True`;
    - **possibly informational**: it flips often while `Ready` stays `True` the whole time;
    - **likely real**: `Ready` became unhealthy within 10 minutes after it. These come last.

    It cannot know whether `Ready` of the type summarises the condition: check before you teach.
- It never changes the cluster: review the file (`git diff`) and deploy it.

**Baseline.** On a cluster with many findings on day one, `konmon triage --baseline` writes one narrow ignore rule (this object) per open finding without asking, expiring after `--baseline-until` (default 90 days). The cluster is quiet now, only new problems are reported, and the expiry brings the old ones back for a real triage. Running it again adds only new findings (also the ones whose baseline rule expired: triage them interactively instead); failing checks and acknowledged findings are never baselined. A baseline rule is by object name, so a recreated object with the same name stays hidden until the rule expires. It baselines the findings `--min-severity` shows (by default not info, which never alerts); narrow it like `check`, e.g. `-n` or check names.

**Review.** `konmon triage --review` walks the ignore and `acknowledged` rules of the config file instead of the findings, with what each matches in this run: **k** keeps it, **d** drops it (with its comments, also one above it, which YAML attaches to the next item; its findings are reported again), **e** changes its expiry (a date, a number of days, or `never`), **?** lists the findings it matches. Expired rules, rules which match no finding and rules which expire within 14 days come first; a rule only for checks which got no data is shown as not known, like in `check --unused-rules`. It walks only the rules of the file it writes (the last `--config`), and runs all checks in all namespaces: give the flags of the deployed `konmon run` (`--exclude-namespace`, `--disable-check`, ...), and not `-n`, check names, `--baseline` or `--from-db` (the database does not store the findings a rule hides).

In a cluster, put the file in a ConfigMap and restart konmon on changes (e.g. with [Reloader](https://github.com/stakater/Reloader)).

## The life of a config file

The config file is written by tools, reviewed like code and kept in git. Over time:

1. **Day one.** A cluster with many findings: `konmon triage --baseline --config konmon.yaml` writes a narrow ignore rule per open finding, expiring after 90 days. Once deployed, only new problems are reported.
2. **New findings.** `konmon triage --config konmon.yaml`: teach the polarity of a condition, ignore with a scope and a comment, snooze, or keep a real problem (`acknowledged`).
3. **Review and deploy.** `git diff`, commit, and deploy the file as a ConfigMap; konmon reads it at startup, so restart it or let Reloader do it ([Running in a cluster](deploy.md)).
4. **Keep it honest.** `konmon check --config konmon.yaml --unused-rules`, with the flags of the deployed konmon, lists the rules which match nothing, have expired, or expire soon. `--fail-on-unused-rules` makes it a gate (exit 4) in a job with access to the cluster. Warning and critical findings exit 1 first, acknowledged ones too, so the gate is about rules only on a cluster without such findings. Add `--expiring-within 0d` if the gate should not fail before a rule expires.
5. **Clean up.** `konmon triage --review --config konmon.yaml` walks the rules: drop what matches nothing, extend what is still needed, let the baseline expire. The findings of a dropped or expired rule come back for a real triage.
6. **Fix it upstream.** konmon guessed the polarity of a CRD's condition wrong? When you teach it, triage prints a link to a prefilled issue for the maintainers (or run `konmon report false-positive`, see [Improve konmon](index.md#improve-konmon)), so the next release knows it and your rule can go.

