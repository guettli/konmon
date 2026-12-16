#!/usr/bin/env bash
# web-smoke.sh BASE_URL: requests every page file and API endpoint of konmon web
# (the ids for /api/objects/{uid} and others taken from the lists) and fails on
# a status other than 200: server errors against real data show in CI.
set -euo pipefail

base=${1:?usage: web-smoke.sh http://127.0.0.1:8090}
# Counted in a file: get also runs in $(...) subshells.
log=$(mktemp)
trap 'rm -f "$log"' EXIT

# get PATH: the body of base+PATH; a status other than 200 is a failure.
get() {
  local out code
  out=$(mktemp)
  code=$(curl -s -o "$out" -w '%{http_code}' "$base$1") || code=000
  if [ "$code" != 200 ]; then
    echo "FAIL $code $1: $(head -c 300 "$out")" >&2
    echo "fail $1" >>"$log"
    echo '{}'
  else
    echo "ok $1" >>"$log"
    cat "$out"
  fi
  rm -f "$out"
}

enc() { jq -rn --arg v "$1" '$v|@uri'; }

for f in "" lib.js main.js style.css; do get "/$f" >/dev/null; done

for p in summary overview findings 'findings?since=24h' 'findings?at=1h' 'findings/history?since=24h' evidence \
  resources objects 'objects?q=konmon&sort=match&limit=10' changes 'changes?since=168h&status=1' events \
  'events?since=24h&initial=1' usage volumes namespaces pods images nodes; do
  get "/api/$p" >/dev/null
done

# One of each kind of object: its page and the views of it.
# Every kind with a summary on its page (summary.go): a server error
# in one shows here.
for res in deployments.apps statefulsets.apps daemonsets.apps replicasets.apps jobs.batch cronjobs.batch \
  pods nodes persistentvolumeclaims persistentvolumes services ingresses.networking.k8s.io \
  horizontalpodautoscalers.autoscaling configmaps namespaces storageclasses.storage.k8s.io \
  priorityclasses.scheduling.k8s.io; do
  uid=$(get "/api/objects?resource=$res&limit=1" | jq -r '.objects[0]?.uid // empty')
  [ -n "$uid" ] || continue
  obj=$(get "/api/objects/$uid")
  get "/api/objects/$uid/related" >/dev/null
  get "/api/objects/$uid/usedby" >/dev/null
    # Now: a fresh cluster (e2e) has nothing an hour ago (404, correct).
  get "/api/objects/$uid/at?t=$(date -u +%FT%TZ)" >/dev/null
  rv=$(jq -r '.revisions[0].resourceVersion // empty' <<<"$obj")
  [ -z "$rv" ] || get "/api/objects/$uid/revisions/$(enc "$rv")" >/dev/null
  [ "$res" != deployments.apps ] || get "/api/objects/$uid/rollouts" >/dev/null
done

id=$(get /api/findings | jq -r '.findings[0]?.id // empty')
[ -z "$id" ] || get "/api/findings/$id/rules" >/dev/null

node=$(get /api/nodes | jq -r 'if type == "array" then .[0]?.name else .nodes[0]?.name end // empty')
[ -z "$node" ] || get "/api/nodes/$(enc "$node")" >/dev/null

ns=$(get /api/namespaces | jq -r '[.[]? | select(.namespace? != "")][0].namespace // empty')
[ -z "$ns" ] || get "/api/pods?namespace=$(enc "$ns")" >/dev/null

# The series of one container and one volume, by the values of the lists.
q=$(get /api/usage | jq -r '.containers[0]? // empty | "namespace=\(.namespace|@uri)&kind=\(.kind|@uri)&workload=\(.workload|@uri)&container=\(.container|@uri)"')
[ -z "$q" ] || get "/api/usage/series?$q" >/dev/null
q=$(get /api/volumes | jq -r '.volumes[0]? // empty | "namespace=\(.namespace|@uri)&pvc=\(.pvc|@uri)"')
[ -z "$q" ] || get "/api/volumes/series?$q" >/dev/null

failed=$(grep -c '^fail' "$log" || true)
echo "web smoke: $(wc -l <"$log") requests, $failed failed"
[ "$failed" = 0 ]
