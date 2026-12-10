// Reports Pod containers which restarted often and are unhealthy right now.
// A container which starts again and again does not show up in
// status.conditions. Once it is ready again the finding resolves:
// restartCount only grows, so without that gate a recovered Pod would be
// reported forever. A finished Pod (a Job Pod which succeeded after
// retries) is not reported: it is not ready because it is done. If the
// last restart came from a reboot of the Node (the container was ended
// with reason Unknown when konmon saw the Node boot again), the message
// says so: the restarts are not (all) the container's fault.
//
// Ported from check-conditions (github.com/guettli/check-conditions).
import { defineCheck, parseTime } from "konmon";

// utc formats a time stably: the message must not change from one
// evaluation to the next.
function utc(t: Date): string {
  return t.toISOString().slice(0, 16).replace("T", " ") + " UTC";
}

// The reboot of the Node which ended the container last; undefined if
// there is none (or it is not known). containerd ends the containers of
// the old boot with reason Unknown (exit code 255) when it starts again;
// CRI-O reports ContainerStatusUnknown instead, which is not recognized.
function rebootOf(s: any, reboots: Date[] | null): Date | undefined {
  const last = s.lastState?.terminated;
  if (!reboots || last?.reason !== "Unknown") return undefined;
  const finished = parseTime(last.finishedAt);
  if (!finished) return undefined;
  // konmon sees the new boot ID when the kubelet is back, about when it
  // ends the containers of the old boot.
  const near = reboots.filter((r) => Math.abs(r.getTime() - finished.getTime()) <= 15 * 60 * 1000);
  const distance = (r: Date) => Math.abs(r.getTime() - finished.getTime());
  return near.reduce<Date | undefined>((a, r) => (a && distance(a) <= distance(r) ? a : r), undefined);
}

export default defineCheck({
  name: "pod-container-restarts",
  match: { resources: ["pods"] },
  // Nodes: so konmon watches them and records their boots.
  reads: ["nodes"],
  uses: ["node-boots"],
  params: {
    // Report a container after this many restarts. 0 disables the check.
    restarts: 5,
  },
  check(pod, ctx) {
    const limit = ctx.params.restarts;
    if (limit <= 0) return [];
    const phase = pod.status?.phase;
    if (phase === "Succeeded" || phase === "Failed") return [];
    const findings = [];
    const node = pod.spec?.nodeName;
    const reboots = node ? ctx.nodeReboots(node) : null;
    for (const key of ["containerStatuses", "initContainerStatuses", "ephemeralContainerStatuses"]) {
      for (const s of pod.status?.[key] ?? []) {
        const restarts = s.restartCount ?? 0;
        if (typeof restarts !== "number" || restarts < limit) continue;
        const waiting = s.state?.waiting;
        // Only while the container is in trouble: waiting (backing off) or
        // explicitly not ready.
        if (!waiting && s.ready !== false) continue;
        const state = waiting?.reason || "not ready";
        const name = s.name || "<unknown>";
        const reboot = rebootOf(s, reboots);
        const details: Record<string, string | number> = { restartCount: restarts, state };
        let message = `container ${name} restarted ${restarts} times, currently ${state}`;
        if (reboot) {
          message += ` (the last restart: the Node rebooted at ${utc(reboot)})`;
          details.nodeRebootedAt = reboot.toISOString();
        }
        findings.push({ key: name, container: name, message, details });
      }
    }
    return findings;
  },
});
