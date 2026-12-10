// Reports Nodes whose kubelet version is outside the version skew policy
// of Kubernetes (kubernetes.io/releases/version-skew-policy): newer than
// the API server, or more than three minor versions older (two before
// Kubernetes 1.28). Such a kubelet may still run, but it is not tested,
// and the next upgrade of the control plane can break it: upgrade the
// Node (or drain and replace it) first.
//
// The version of the API server is the one konmon talks to; during an
// upgrade of a control plane with several API servers it may be the old
// or the new one for a while.
import { defineCheck } from "konmon";

// Major and minor of "v1.36.1+k3s1", "v1.30.0-eks-abc"; null otherwise.
function minorOf(v: unknown): { major: number; minor: number } | null {
  if (typeof v !== "string") return null;
  const m = /^v?(\d+)\.(\d+)(?:\.|$|[-+])/.exec(v);
  return m ? { major: Number(m[1]), minor: Number(m[2]) } : null;
}

export default defineCheck({
  name: "node-version-skew",
  match: { resources: ["nodes"] },
  check(node, ctx) {
    const kubeletText: string = node.status?.nodeInfo?.kubeletVersion ?? "";
    const kubelet = minorOf(kubeletText);
    if (!kubelet || node.metadata.deletionTimestamp) return [];
    const serverText = ctx.serverVersion();
    const server = minorOf(serverText);
    if (!server || server.major !== kubelet.major) return [];
    const details = { kubeletVersion: kubeletText, serverVersion: serverText };
    if (kubelet.minor > server.minor) {
      return [
        {
          message: `kubelet ${kubeletText} is newer than the API server ${serverText}: not supported`,
          details,
        },
      ];
    }
    const allowed = server.minor >= 28 ? 3 : 2;
    const behind = server.minor - kubelet.minor;
    if (behind <= allowed) return [];
    return [
      {
        message: `kubelet ${kubeletText} is ${behind} minor versions older than the API server ${serverText}: at most ${allowed} are supported`,
        details,
      },
    ];
  },
});
