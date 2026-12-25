---
summary: Helm releases whose newest revision is pending or failed
---

Helm stores each revision of a release as a Secret named `sh.helm.release.v1.RELEASE.vREVISION`, with its status in a label. Only the newest revision of a release is checked: an old failed revision which a later upgrade fixed is history.

**Pending** (`pending-install`, `pending-upgrade`, `pending-rollback`) for longer than `pendingSeconds`: helm was killed while it worked (or its Pod, e.g. of a CI job), and the revision stays pending forever. Every further `helm upgrade` fails with "another operation (install/upgrade/rollback) is in progress". Waiting does not help.

**Uninstalling** for longer than `pendingSeconds`: the uninstall did not finish.

**Failed:** the last install, upgrade or rollback failed. The cluster may run a mix of the old and the new revision. It stays reported until the next upgrade, rollback or uninstall.

Releases stored in ConfigMaps (`HELM_DRIVER=configmap`) are not checked. Releases of a Flux HelmRelease are left to the `conditions` check: its `Ready` condition says what failed, and Flux unlocks pending revisions itself.

## Fix

The message says what helps. For `pending-upgrade` or `pending-rollback`: `helm rollback RELEASE -n NAMESPACE` to the last good revision, then upgrade again. For `pending-install`: `helm uninstall RELEASE -n NAMESPACE` and install again. Uninstall deletes what the interrupted install created, including PersistentVolumeClaims the chart defines: check `helm get manifest RELEASE -n NAMESPACE` first. For `uninstalling`: run `helm uninstall` again. For a failed revision: look at `helm history RELEASE -n NAMESPACE` and the events of the release's objects, fix the cause and upgrade again.

## Parameters

- `pendingSeconds`: report a pending or uninstalling revision only after this long. An upgrade with `--wait` and migration hooks may take long, so the default is generous. 0 disables pending and uninstalling revisions.
