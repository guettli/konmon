// Documented in node-version-skew.md. The API server versions come from
// ctx.serverVersions() (refreshed with every discovery; during an upgrade
// both versions count for 30 minutes).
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
