// Reports CertificateSigningRequests which wait too long: not approved
// (nor denied) yet, or approved but without a certificate. A kubelet
// serving certificate (signer kubernetes.io/kubelet-serving) is not
// approved by the controller manager: without an approver (e.g.
// kubelet-csr-approver) `kubectl logs` and metrics-server fail with TLS
// errors. A node which joins waits for its client certificate. Approved
// without a certificate: no controller signs for the signer.
//
// The controller manager deletes pending requests after 24h and
// approved ones after 1h, so a finding goes away then. A Failed
// condition is reported by the conditions check, a denied request is a
// decision.
import { defineCheck, parseTime } from "konmon";

function condition(csr: any, type: string): any {
  return (csr.status?.conditions ?? []).find((c: any) => c.type === type && c.status !== "False");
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
    const signer = csr.spec?.signerName ?? "";
    const details: Record<string, string> = { signer, requester: csr.spec?.username ?? "" };
    const approved = condition(csr, "Approved");
    if (!approved) {
      const since = parseTime(csr.metadata.creationTimestamp);
      if (!since || ctx.now.getTime() - since.getTime() <= olderThan * 1000) return [];
      return [{ message: `not approved: no approver for signer ${signer}?`, since, details }];
    }
    if (csr.status?.certificate) return [];
    const since =
      parseTime(approved.lastTransitionTime) ??
      parseTime(approved.lastUpdateTime) ??
      parseTime(csr.metadata.creationTimestamp);
    if (!since || ctx.now.getTime() - since.getTime() <= olderThan * 1000) return [];
    return [{ message: `approved, but not signed: no controller signs for signer ${signer}?`, since, details }];
  },
});
