// Reports CertificateSigningRequests which wait too long: not approved
// (nor denied) yet, or approved but without a certificate.
//
// Not approved: a kubelet serving certificate (signer
// kubernetes.io/kubelet-serving) is not approved by the controller
// manager; without an approver (e.g. kubelet-csr-approver) `kubectl logs`
// and metrics-server fail with TLS errors. A node which joins and lacks
// RBAC for certificatesigningrequests/nodeclient waits for its client
// certificate. A request for kubernetes.io/kube-apiserver-client waits for
// a person. The kubelet makes a new request every 15 minutes while it
// waits, so only the oldest waiting request of a signer and requester is
// reported: one finding, not one per request.
//
// Approved without a certificate: no controller signs for the signer.
//
// The controller manager deletes waiting requests after 24h and approved
// ones after 1h. A Failed or Denied condition is reported by the conditions
// check.
import { defineCheck, parseTime, KubeObject } from "konmon";

function condition(csr: KubeObject, type: string): any {
  return (csr.status?.conditions ?? []).find((c: any) => c.type === type && c.status !== "False");
}

function waiting(csr: KubeObject): boolean {
  return (
    !csr.metadata.deletionTimestamp &&
    !condition(csr, "Approved") &&
    !condition(csr, "Denied") &&
    !condition(csr, "Failed")
  );
}

// Whether a is older than b; the name decides between equal times.
function older(a: KubeObject, b: KubeObject): boolean {
  const ta = parseTime(a.metadata.creationTimestamp)?.getTime() ?? Infinity;
  const tb = parseTime(b.metadata.creationTimestamp)?.getTime() ?? Infinity;
  return ta !== tb ? ta < tb : a.metadata.name < b.metadata.name;
}

export default defineCheck({
  name: "csr-pending",
  match: { resources: ["certificatesigningrequests.certificates.k8s.io"] },
  params: {
    // Report a request when it waits for longer than this. 0 disables
    // the check.
    olderThanSeconds: 300,
  },
  check(csr, ctx) {
    const olderThan = ctx.params.olderThanSeconds;
    if (olderThan <= 0 || csr.metadata.deletionTimestamp) return [];
    if (condition(csr, "Denied") || condition(csr, "Failed")) return [];
    const signer: string = csr.spec?.signerName ?? "";
    const requester: string = csr.spec?.username ?? "";
    const details: Record<string, string> = { signer };
    if (requester) details.requester = requester;
    const approved = condition(csr, "Approved");
    if (!approved) {
      const since = parseTime(csr.metadata.creationTimestamp);
      if (!since || ctx.now.getTime() - since.getTime() <= olderThan * 1000) return [];
      const same = ctx
        .list("certificatesigningrequests.certificates.k8s.io")
        .filter(
          (o) =>
            o.metadata.uid !== csr.metadata.uid &&
            (o.spec?.signerName ?? "") === signer &&
            (o.spec?.username ?? "") === requester &&
            waiting(o),
        );
      if (same.some((o) => older(o, csr))) return [];
      if (same.length > 0) details.newerRequests = String(same.length);
      return [{ message: `not approved (signer ${signer})`, since, details }];
    }
    if (csr.status?.certificate) return [];
    const since =
      parseTime(approved.lastTransitionTime) ??
      parseTime(approved.lastUpdateTime) ??
      parseTime(csr.metadata.creationTimestamp);
    if (!since || ctx.now.getTime() - since.getTime() <= olderThan * 1000) return [];
    return [{ message: `approved, but no certificate (signer ${signer})`, since, details }];
  },
});
