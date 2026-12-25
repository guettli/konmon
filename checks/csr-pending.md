---
summary: "CertificateSigningRequests which wait too long: not approved (nor denied) yet, or approved but without a certificate"
---

**Not approved:** the controller manager does not approve a kubelet serving certificate (signer `kubernetes.io/kubelet-serving`). Without an approver, `kubectl logs` and metrics-server fail with TLS errors. A node which joins and lacks RBAC for `certificatesigningrequests/nodeclient` waits for its client certificate. A request for `kubernetes.io/kube-apiserver-client` waits for a person.

The kubelet makes a new request every 15 minutes while it waits, so only the oldest waiting request of a signer and requester is reported: one finding, not one per request (the detail `newerRequests` counts the others).

**Approved without a certificate:** no controller signs for the signer.

The controller manager deletes waiting requests after 24h and approved ones after 1h. A Failed or Denied condition is reported by the `conditions` check.

## Fix

Install an approver for kubelet serving certificates (e.g. [kubelet-csr-approver](https://github.com/postfinance/kubelet-csr-approver)), or approve by hand after checking the request: `kubectl certificate approve NAME`. For a joining node, check the RBAC of its bootstrap token. For a request approved without a certificate, check the controller of its signer.

## Parameters

- `olderThanSeconds`: report a request when it waits for longer than this. 0 disables the check.
