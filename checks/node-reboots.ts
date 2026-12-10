// Reports Nodes which reboot again and again: a kernel panic, a watchdog,
// the out-of-memory killer of the kernel, a failing disk or power supply,
// or an automatic update which does not finish. Each reboot restarts all
// containers of the Node.
//
// konmon run records the boot ID of every Node (status.nodeInfo.bootID);
// a new one is a reboot, at the time konmon saw it. konmon check reads them
// with --use-db; without it the check does not run. Virtual kubelets have
// no boot ID. Reboots while konmon was not running count as one; they are
// kept for --retention.
import { defineCheck } from "konmon";

export default defineCheck({
  name: "node-reboots",
  match: { resources: ["nodes"] },
  uses: ["node-boots"],
  params: {
    // Report a Node which rebooted this often within hours. 0 disables
    // the check.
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
