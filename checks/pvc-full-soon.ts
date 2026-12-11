// Reports PersistentVolumeClaims whose volume will be full soon at the
// growth of the last days: warning within 7 days, critical within 2 days.
// pvc-almost-full says "it is at 90%"; this one says "it will be full on
// Tuesday", for a large volume which fills fast and a small one which
// fills slowly alike. The growth is a straight line through the hourly
// samples konmon run stores (the last 3 days, at least one day of them),
// and only steady growth counts: not a one-off copy, not a volume which
// stopped growing in the last day (konmon check has no samples). Volumes of provisioners which make a directory on
// the node's filesystem (local-path, OpenEBS LocalPV hostpath) are skipped,
// as by pvc-almost-full: their numbers are the node's.
import { defineCheck, type KubeObject } from "konmon";

const day = 24 * 3600 * 1000;
const sharedProvisioners = new Set(["rancher.io/local-path", "openebs.io/local"]);

function sharedFilesystem(pv: KubeObject | null): boolean {
  return (
    !!pv &&
    !!(pv.spec?.local || pv.spec?.hostPath) &&
    sharedProvisioners.has(pv.metadata.annotations?.["pv.kubernetes.io/provisioned-by"] ?? "")
  );
}

function bytes(n: number): string {
  const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i++;
  }
  return `${i === 0 ? Math.round(n) : n.toFixed(1)} ${units[i]}`;
}

export default defineCheck({
  name: "pvc-full-soon",
  match: { resources: ["persistentvolumeclaims"] },
  reads: ["persistentvolumes"],
  uses: ["volume-stats"],
  params: { warningDays: 7, criticalDays: 2 },
  check(pvc, ctx) {
    const st = ctx.volumeStats(pvc);
    if (!st?.fullAt || st.growthBytesPerDay === undefined) return [];
    const left = st.fullAt.getTime() - ctx.now.getTime();
    // Past: the samples are old, or it is full; pvc-almost-full says that.
    if (left <= 0 || left > ctx.params.warningDays * day) return [];
    const volumeName = pvc.spec?.volumeName;
    if (volumeName && ctx.resources().includes("persistentvolumes")) {
      if (sharedFilesystem(ctx.get("persistentvolumes", null, volumeName))) return [];
    }
    return [
      {
        message: `volume will be full around ${st.fullAt.toISOString().slice(0, 10)} at the growth of the last days`,
        severity: left <= ctx.params.criticalDays * day ? "critical" : "warning",
        details: {
          fullAt: st.fullAt.toISOString(),
          growthPerDay: bytes(st.growthBytesPerDay),
          availableBytes: st.availableBytes ?? "",
        },
      },
    ];
  },
});
