---
summary: the API server konmon is connected to when it says it is not ready (/readyz?verbose)
---

The API server answers `/readyz?verbose` with a list of items, and the failing ones tell why it is not ready: `etcd` (the database is unreachable or has no quorum), `informer-sync`, or a poststarthook which did not finish. The finding names them (detail `failed`). A starting API server finishes its poststarthooks within seconds, so the finding waits a few minutes before it fires.

A load balancer which asks `/readyz` sends no requests to an API server which is not ready. One which does not ask sends them anyway, and they fail.

`shutdown` alone is not reported: the API server is stopping (a restart or an upgrade) and still serves its requests.

`konmon run` reads `/readyz` every minute, `konmon check` once. With several API servers, konmon asks the one its connection goes to: a load balancer pins a connection to one API server, so konmon sees another one only after it reconnects.

Every user may read the endpoint by default (ClusterRole `system:public-info-viewer`). If konmon cannot read it, or something else answers (a proxy), nothing is reported; `konmon run` counts this in the metric `konmon_apiserver_readyz_failed`.

The finding is on the Namespace `default`.

## Fix

See the failing items with `kubectl get --raw '/readyz?verbose'` and read the logs of the API server. For `etcd`, check the health of the etcd members.
