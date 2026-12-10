// Reports Nodes whose kubelet version is outside the version skew policy
// of Kubernetes (kubernetes.io/releases/version-skew-policy): newer than
// an API server, or more than three minor versions older than one (two
// for kubelets before 1.25). Such a kubelet may still run, but it is not
// tested: upgrade the Node (or drain and replace it). A kubelet at the
// limit is reported as info: the next upgrade of the control plane needs
// it upgraded first.
//
// konmon asks the API server for its version with every discovery; during
// an upgrade of a control plane with several API servers both versions
// count for 30 minutes, as the policy says (not newer than the oldest, not
// too far behind the newest). Virtual kubelets (virtual-kubelet, Liqo) are
// not checked: their version is not one of a kubelet.
import { defineCheck, KubeObject } from "konmon";

type Version = { text: string; major: number; minor: number };

// Major and minor of "v1.36.1+k3s1", "v1.30.0-eks-abc"; null otherwise.
function parse(v: unknown): Version | null {
  if (typeof v !== "string") return null;
  const m = /^v?(\d+)\.(\d+)(?:\.|$|[-+])/.exec(v);
  return m ? { text: v, major: Number(m[1]), minor: Number(m[2]) } : null;
}

function virtual(node: KubeObject): boolean {
  const labels = node.metadata.labels ?? {};
  if (labels.type === "virtual-kubelet" || labels["liqo.io/type"] === "virtual-node") return true;
  return (node.spec?.taints ?? []).some((t: any) => t?.key === "virtual-kubelet.io/provider");
}

export default defineCheck({
  name: "node-version-skew",
  match: { resources: ["nodes"] },
  uses: ["server-version"],
  check(node, ctx) {
    const kubelet = parse(node.status?.nodeInfo?.kubeletVersion);
    if (!kubelet || node.metadata.deletionTimestamp || virtual(node)) return [];
    const servers = ctx
      .serverVersions()
      .map(parse)
      .filter((v): v is Version => v !== null && v.major === kubelet.major);
    if (servers.length === 0) return [];
    const oldest = servers.reduce((a, b) => (b.minor < a.minor ? b : a));
    const newest = servers.reduce((a, b) => (b.minor > a.minor ? b : a));
    const details = { kubeletVersion: kubelet.text, serverVersion: servers.map((s) => s.text).join(",") };
    if (kubelet.minor > oldest.minor) {
      return [
        { message: `kubelet ${kubelet.text} is newer than the API server ${oldest.text}: not supported`, details },
      ];
    }
    const allowed = kubelet.minor >= 25 ? 3 : 2;
    const behind = newest.minor - kubelet.minor;
    if (behind > allowed) {
      return [
        {
          message: `kubelet ${kubelet.text} is ${behind} minor versions older than the API server ${newest.text}: at most ${allowed} are supported`,
          details,
        },
      ];
    }
    if (behind === allowed) {
      return [
        {
          message: `kubelet ${kubelet.text} is ${behind} minor versions older than the API server ${newest.text}: upgrade it before the next upgrade of the control plane`,
          severity: "info",
          details,
        },
      ];
    }
    return [];
  },
});
