#!/usr/bin/env bash
# End-to-end test on a kind cluster: deploy konmon with deploy/, break a
# Deployment, and expect 'konmon check' and the running konmon to report it;
# a private CA about to expire in a trust bundle must reach Alertmanager.
# Needs kind, kubectl, docker and Go. CI runs it; locally: hack/e2e.sh
set -euo pipefail

cluster=${KIND_CLUSTER:-konmon-e2e}
image=konmon:e2e
ctx=kind-$cluster
arch=$(go env GOARCH)

if ! kind get clusters | grep -qx "$cluster"; then
  kind create cluster --name "$cluster" --wait 120s
fi

echo "--- build and load the image"
mkdir -p dist
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -o "dist/konmon-linux-$arch" .
docker build --build-arg TARGETOS=linux --build-arg TARGETARCH="$arch" -t "$image" .
kind load docker-image "$image" --name "$cluster"
go build -o dist/konmon .

echo "--- deploy konmon with deploy/, the image of this commit"
# Secrets are stored encrypted to this key (the private key stays here).
rm -f dist/e2e-secrets.key
secrets_pub=$(./dist/konmon secrets-keygen -o dist/e2e-secrets.key)
overlay=dist/e2e-overlay # kustomize wants a relative path to deploy/
mkdir -p "$overlay"
cat > "$overlay/kustomization.yaml" <<YAML
resources:
  - ../../deploy
  - alertmanager.yaml
images:
  - name: ghcr.io/guettli/konmon
    newName: konmon
    newTag: e2e
# Short times, so that the scenarios below are reported within the test.
patches:
  - target: {kind: Deployment, name: konmon}
    patch: |
      - {op: add, path: /spec/template/spec/containers/0/args/-, value: --credentials-interval=15s}
      - {op: add, path: /spec/template/spec/containers/0/args/-, value: --check-param=csr-pending.olderThanSeconds=1}
      - {op: add, path: /spec/template/spec/containers/0/args/-, value: --check-param=helm-release-stuck.pendingSeconds=1}
      - {op: add, path: /spec/template/spec/containers/0/args/-, value: --web-listen=127.0.0.1:8090}
      - {op: add, path: /spec/template/spec/containers/0/args/-, value: --secrets-age-recipient=$secrets_pub}
      - {op: add, path: /spec/template/spec/containers/0/args/-, value: --alertmanager-url=http://alertmanager.konmon.svc:9093}
YAML
# A real Alertmanager (its default config), to see the alerts konmon sends.
cat > "$overlay/alertmanager.yaml" <<YAML
apiVersion: apps/v1
kind: Deployment
metadata: {name: alertmanager, namespace: konmon}
spec:
  selector: {matchLabels: {app: alertmanager}}
  template:
    metadata: {labels: {app: alertmanager}}
    spec:
      containers:
        - name: alertmanager
          image: quay.io/prometheus/alertmanager:v0.28.1
          ports: [{containerPort: 9093}]
          readinessProbe: {httpGet: {path: /-/ready, port: 9093}}
---
apiVersion: v1
kind: Service
metadata: {name: alertmanager, namespace: konmon}
spec:
  selector: {app: alertmanager}
  ports: [{port: 9093}]
YAML
kubectl --context "$ctx" kustomize "$overlay" | kubectl --context "$ctx" apply -f -
kubectl --context "$ctx" -n konmon rollout status deploy/konmon --timeout=180s
kubectl --context "$ctx" -n konmon rollout status deploy/alertmanager --timeout=180s

echo "--- /metrics: konmon has evaluated (it is Ready, so it must have)"
pod=$(kubectl --context "$ctx" -n konmon get pod -l app=konmon -o jsonpath='{.items[0].metadata.name}')
metrics=$(kubectl --context "$ctx" get --raw "/api/v1/namespaces/konmon/pods/$pod:8080/proxy/metrics")
if ! grep -Eq '^konmon_evaluations_total [1-9]' <<<"$metrics"; then
  echo "no evaluation in /metrics:"
  echo "$metrics"
  exit 1
fi

echo "--- a healthy cluster has no warning or critical findings"
kubectl --context "$ctx" delete namespace e2e --ignore-not-found --wait # an earlier run
kubectl --context "$ctx" delete csr e2e-pending e2e-approved --ignore-not-found
kubectl --context "$ctx" wait --for=condition=Ready pod --all --all-namespaces --timeout=180s
./dist/konmon check --context "$ctx"

echo "--- break a Deployment"
kubectl --context "$ctx" create namespace e2e --dry-run=client -o yaml | kubectl --context "$ctx" apply -f -
kubectl --context "$ctx" -n e2e create deployment broken --image=registry.invalid/does-not-exist:1 --dry-run=client -o yaml |
  kubectl --context "$ctx" apply -f -

echo "--- konmon check reports it (exit code 1)"
for i in $(seq 1 30); do
  set +e
  out=$(./dist/konmon check --context "$ctx" -n e2e pod-container-waiting)
  code=$?
  set -e
  if [ "$code" = 1 ] && grep -q "broken" <<<"$out"; then
    echo "$out"
    break
  fi
  if [ "$i" = 30 ]; then
    echo "konmon check did not report the broken Deployment (exit $code):"
    echo "$out"
    exit 1
  fi
  sleep 5
done

echo "--- konmon check --fail-on-unused-rules: a rule which hides the broken Pod is used, one for a namespace without findings is not (exit 4)"
cat >dist/e2e-rules.yaml <<'EOF2'
ignore:
  - check: pod-container-waiting
    namespace: e2e
    comment: the broken Deployment of the e2e test
  - namespace: e2e-gone
    comment: a namespace which does not exist
  - namespace: e2e
    comment: the other findings of the broken Deployment
EOF2
set +e
out=$(./dist/konmon check --context "$ctx" --config dist/e2e-rules.yaml --fail-on-unused-rules)
code=$?
set -e
echo "$out"
# The rest of the cluster is healthy (see above): no finding, but a rule to
# clean up.
if [ "$code" != 4 ]; then
  echo "konmon check --fail-on-unused-rules: exit $code, want 4"
  exit 1
fi
if ! grep -q "e2e-rules.yaml:ignore\[1\]: matches no finding of this run" <<<"$out" ||
  grep -q "e2e-rules.yaml:ignore\[[02]\]" <<<"$out" || grep -q 'broken.*\[pod-container-waiting\]$' <<<"$out"; then
  echo "konmon check --unused-rules: wrong report"
  exit 1
fi

echo "--- konmon check reports a token in a kubeconfig Secret which expires in 5 days"
b64url() { base64 -w0 | tr '+/' '-_' | tr -d '='; }
now=$(date +%s)
token="$(printf '{"alg":"RS256"}' | b64url).$(printf '{"sub":"deployer","iat":%d,"exp":%d}' $((now - 300 * 86400)) $((now + 5 * 86400)) | b64url).c2ln"
kubectl --context "$ctx" -n e2e create secret generic other-cluster --dry-run=client -o yaml \
  --from-literal=value="$(printf 'apiVersion: v1\nkind: Config\nclusters: [{name: other, cluster: {server: "https://other:6443"}}]\nusers: [{name: deployer, user: {token: %s}}]\n' "$token")" |
  kubectl --context "$ctx" apply -f -
set +e
out=$(./dist/konmon check --context "$ctx" -n e2e secret-credential-expires-soon)
code=$?
set -e
echo "$out"
if [ "$code" != 1 ] || ! grep -q "token of user deployer in the kubeconfig (key value) expires" <<<"$out"; then
  echo "konmon check did not report the expiring token (exit $code)"
  exit 1
fi

echo "--- a user of namespace e2e only (view Role there) gets the same finding with -n e2e"
kubectl --context "$ctx" -n e2e create serviceaccount viewer --dry-run=client -o yaml | kubectl --context "$ctx" apply -f -
kubectl --context "$ctx" -n e2e create rolebinding viewer --clusterrole=view --serviceaccount=e2e:viewer --dry-run=client -o yaml |
  kubectl --context "$ctx" apply -f -
kubeconfig=dist/viewer.kubeconfig
kubectl --context "$ctx" config view --minify --flatten -o json |
  jq --arg token "$(kubectl --context "$ctx" -n e2e create token viewer)" \
    '.users[0].user = {token: $token}' >"$kubeconfig"
for i in $(seq 1 10); do
  set +e
  out=$(./dist/konmon check --kubeconfig "$kubeconfig" -n e2e pod-container-waiting)
  code=$?
  set -e
  if [ "$code" = 1 ] && grep -q "broken" <<<"$out" && grep -q "listed in e2e only: .*pods" <<<"$out"; then
    echo "$out"
    break
  fi
  if [ "$i" = 10 ]; then
    echo "konmon check as a namespace user did not report the broken Deployment (exit $code):"
    echo "$out"
    exit 1
  fi
  sleep 3 # the RoleBinding is new
done

echo "--- scenarios of csr-pending, helm-release-stuck and tls-host-mismatch"
# A CertificateSigningRequest nobody approves, and one which is approved,
# but no signer issues a certificate (example.com signers have none).
csr=$(openssl req -new -newkey rsa:2048 -nodes -keyout /dev/null -subj /CN=e2e -batch 2>/dev/null | base64 -w0)
for name in e2e-pending e2e-approved; do
  kubectl --context "$ctx" apply -f - <<YAML
apiVersion: certificates.k8s.io/v1
kind: CertificateSigningRequest
metadata: {name: $name}
spec:
  request: $csr
  signerName: example.com/$name
  usages: [client auth]
YAML
done
kubectl --context "$ctx" certificate approve e2e-approved
# Helm release Secrets (the metadata is what helm-release-stuck reads):
# stuck in pending-upgrade, failed, and failed but fixed by a newer revision.
helm_revision() { # release revision status
  kubectl --context "$ctx" -n e2e create secret generic "sh.helm.release.v1.$1.v$2" --type=helm.sh/release.v1 \
    --from-literal=release=e2e --dry-run=client -o yaml |
    kubectl --context "$ctx" label --local -f - -o yaml owner=helm name="$1" version="$2" status="$3" |
    kubectl --context "$ctx" apply -f -
}
helm_revision stuck 1 deployed
helm_revision stuck 2 pending-upgrade
helm_revision broken 1 failed
helm_revision fixed 1 failed
helm_revision fixed 2 deployed
# An Ingress whose TLS Secret has a certificate for another host.
openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj /CN=other.example.com \
  -addext subjectAltName=DNS:other.example.com -keyout dist/e2e-tls.key -out dist/e2e-tls.crt 2>/dev/null
kubectl --context "$ctx" -n e2e create secret tls web-tls --cert=dist/e2e-tls.crt --key=dist/e2e-tls.key \
  --dry-run=client -o yaml | kubectl --context "$ctx" apply -f -
kubectl --context "$ctx" -n e2e create ingress web --rule="web.example.com/*=web:80,tls=web-tls" \
  --dry-run=client -o yaml | kubectl --context "$ctx" apply -f -
expected=(
  "e2e-pending.*not approved (signer example.com/e2e-pending)"
  "e2e-approved.*approved, but no certificate (signer example.com/e2e-approved)"
  "sh.helm.release.v1.stuck.v2.*Helm release stuck: revision 2 is pending-upgrade"
  "sh.helm.release.v1.broken.v1.*Helm release broken: revision 1 failed"
  "web .*host web.example.com is not covered by the certificate in Secret web-tls"
)
sleep 2 # older than olderThanSeconds and pendingSeconds
set +e
out=$(./dist/konmon check --context "$ctx" --check-param csr-pending.olderThanSeconds=1 \
  --check-param helm-release-stuck.pendingSeconds=1 csr-pending helm-release-stuck tls-host-mismatch)
code=$?
set -e
echo "$out"
for e in "${expected[@]}"; do
  if ! grep -q "$e" <<<"$out"; then
    echo "konmon check did not report: $e (exit $code)"
    exit 1
  fi
done
if [ "$code" != 1 ] || grep -q "Helm release fixed" <<<"$out"; then
  echo "konmon check: exit $code or a finding too many"
  exit 1
fi

echo "--- the running konmon recorded it"
for i in $(seq 1 30); do
  out=$(kubectl --context "$ctx" -n konmon exec deploy/konmon -- /konmon findings --db /data/konmon.db || true)
  missing=""
  for e in "e2e pods broken-.*pod-container-waiting" "${expected[@]}"; do
    grep -q "$e" <<<"$out" || missing="$missing; $e"
  done
  if [ -z "$missing" ]; then
    echo "$out"
    break
  fi
  if [ "$i" = 30 ]; then
    echo "konmon run did not record$missing:"
    echo "$out"
    kubectl --context "$ctx" -n konmon logs deploy/konmon | tail -30
    exit 1
  fi
  sleep 5
done
echo "--- the data of Secrets is stored, encrypted (--secrets-age-recipient)"
for i in $(seq 1 30); do
  metrics=$(kubectl --context "$ctx" get --raw "/api/v1/namespaces/konmon/pods/$pod:8080/proxy/metrics")
  if grep -Eq '^konmon_secret_versions_stored_total [1-9]' <<<"$metrics" &&
    grep -q '^konmon_secret_data_forbidden_namespaces 0$' <<<"$metrics"; then
    grep '^konmon_secret' <<<"$metrics"
    break
  fi
  if [ "$i" = 30 ]; then
    echo "no Secret data stored:"
    grep '^konmon_secret' <<<"$metrics" || true
    kubectl --context "$ctx" -n konmon logs deploy/konmon | grep -i secret | tail -10
    exit 1
  fi
  sleep 2
done

echo "--- the web UI (--web-listen) answers every endpoint on the recorded data"
kubectl --context "$ctx" -n konmon port-forward deploy/konmon 18090:8090 >/dev/null 2>&1 &
pf=$!
trap 'kill $pf 2>/dev/null || true' EXIT
for i in $(seq 1 30); do
  curl -s -o /dev/null http://127.0.0.1:18090/api/summary && break
  [ "$i" = 30 ] && { echo "the web UI did not answer through port-forward"; exit 1; }
  sleep 1
done
hack/web-smoke.sh http://127.0.0.1:18090
kill $pf 2>/dev/null || true

echo "--- a private CA in a trust bundle with the public CAs: a critical alert in Alertmanager"
# Like trust-manager with useDefaultCAs: the CAs of the runner (Ubuntu's
# ca-certificates, which has roots Mozilla's list has not) and a private CA
# which was issued a year ago and expires in 3 days.
{
  cat /etc/ssl/certs/ca-certificates.crt
  go run ./hack/expiring-ca -cn "konmon e2e private CA" -age 8760h -left 72h
} >dist/e2e-bundle.pem
kubectl --context "$ctx" -n e2e create configmap trust-bundle --from-file=ca-certificates.crt=dist/e2e-bundle.pem \
  --dry-run=client -o yaml | kubectl --context "$ctx" apply -f -
set +e
out=$(./dist/konmon check --context "$ctx" -n e2e configmap-certificate-expires-soon)
code=$?
set -e
echo "$out"
if [ "$code" != 1 ] || ! grep -q "^CRIT .*trust-bundle certificate (key ca-certificates.crt) expires .*CN=konmon e2e private CA" <<<"$out"; then
  echo "konmon check did not report the private CA as critical (exit $code)"
  exit 1
fi
./dist/konmon certs --context "$ctx" -n e2e | tee dist/e2e-certs.txt
grep -q "trust-bundle.*konmon e2e private CA" dist/e2e-certs.txt
# configmap-certificate-expires-soon runs every 10 minutes
# (intervalSeconds): a restart evaluates it now.
kubectl --context "$ctx" -n konmon rollout restart deploy/konmon
kubectl --context "$ctx" -n konmon rollout status deploy/konmon --timeout=180s
for i in $(seq 1 30); do
  alerts=$(kubectl --context "$ctx" get --raw "/api/v1/namespaces/konmon/services/alertmanager:9093/proxy/api/v2/alerts" |
    jq -c '[.[] | select(.labels.check == "configmap-certificate-expires-soon" and .labels.name == "trust-bundle")
      | {severity: .labels.severity, namespace: .labels.namespace, key: .labels.key, state: .status.state}]')
  if [ "$alerts" = '[{"severity":"critical","namespace":"e2e","key":"data/ca-certificates.crt","state":"active"}]' ]; then
    echo "$alerts"
    break
  fi
  if [ "$i" = 30 ]; then
    echo "no critical alert for the private CA in Alertmanager: $alerts"
    kubectl --context "$ctx" -n konmon logs deploy/konmon | tail -30
    exit 1
  fi
  sleep 5
done

echo "--- ok"
