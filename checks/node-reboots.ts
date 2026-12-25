// Documented in node-reboots.md.
import { defineCheck } from "konmon";

export default defineCheck({
  name: "node-reboots",
  match: { resources: ["nodes"] },
  uses: ["node-boots"],
  params: {
    reboots: 3,
    hours: 24,
  },
  check(node, ctx) {
    const { reboots: limit, hours } = ctx.params;
    if (limit <= 0 || hours <= 0) return [];
    const all = ctx.nodeReboots(node.metadata.name);
    if (!all) return [];
    const from = ctx.now.getTime() - hours * 3600 * 1000;
    const recent = all.filter((t) => t.getTime() > from);
    if (recent.length < limit) return [];
    return [
      {
        message: `the Node rebooted at least ${limit} times within ${hours}h`,
        since: recent[0],
        details: { reboots: recent.length, lastReboot: recent[recent.length - 1].toISOString() },
      },
    ];
  },
});
