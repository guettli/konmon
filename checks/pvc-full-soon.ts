// Documented in pvc-full-soon.md. The growth (st.fullAt,
// st.growthBytesPerDay) comes from the hourly samples of konmon run;
// without samples (konmon check) it is undefined.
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
