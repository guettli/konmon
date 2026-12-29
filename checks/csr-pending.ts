// Documented in csr-pending.md. The kubelet makes a new request every 15
// minutes while it waits: only the oldest waiting request of a signer and
// requester is reported.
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
