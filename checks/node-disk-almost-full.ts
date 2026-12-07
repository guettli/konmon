// Reports Nodes whose disk stays almost full: the kubelet's filesystem
// (nodefs) or the one of the container images (imagefs, if separate) has
// used 85% of its space or inodes for 15 minutes, counted like the kubelet
// does (capacity minus available). The kubelet deletes unused images from
// 85% on (image GC, every 5 minutes, down to 80%) and evicts Pods when
// nodefs has less than 10% or imagefs less than 15% free (the conditions
// check reports that as DiskPressure). A root disk which stays above 85% is
// one which image GC cannot clean up, before Pods are evicted; for a
// separate image disk 85% is where eviction starts. Volumes of local-path
// and similar provisioners live on nodefs.
import { defineCheck, type Finding, type FsStats } from "konmon";

// percent used like df: used / (used + available).
function percent(used?: number, free?: number, total?: number): number | undefined {
  if (used !== undefined && free !== undefined && used + free > 0) return (100 * used) / (used + free);
  if (used !== undefined && total) return (100 * used) / total;
  return undefined;
}

function bytes(n: number): string {
  const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i++;
  }
  return `${i === 0 ? n : n.toFixed(1)} ${units[i]}`;
}

export default defineCheck({
  name: "node-disk-almost-full",
  match: { resources: ["nodes"] },
  uses: ["volume-stats"],
  params: { percent: 85 },
  forSeconds: 900,
  check(node, ctx) {
    const disk = ctx.nodeDisk(node);
    if (!disk) return [];
    const findings: Finding[] = [];
    const add = (key: string, what: string, fs: FsStats | null) => {
      if (!fs) return;
      const space = percent(fs.usedBytes, fs.availableBytes, fs.capacityBytes);
      if (space !== undefined && space >= ctx.params.percent) {
        const free = fs.availableBytes !== undefined ? `, ${bytes(fs.availableBytes)} free` : "";
        findings.push({
          key,
          message: `${what} is ${Math.floor(space)}% full (${bytes(fs.usedBytes ?? 0)} used of ${bytes(fs.capacityBytes ?? 0)}${free})`,
        });
      }
      const inodes = percent(fs.inodesUsed, fs.inodesFree, fs.inodes);
      if (inodes !== undefined && inodes >= ctx.params.percent) {
        findings.push({
          key: `${key}-inodes`,
          message: `${what} has used ${Math.floor(inodes)}% of its inodes (${fs.inodesFree ?? 0} free)`,
        });
      }
    };
    add("root", "disk", disk.root);
    add("image", "image disk", disk.image);
    return findings;
  },
});
