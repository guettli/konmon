// Documented in node-disk-almost-full.md.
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
