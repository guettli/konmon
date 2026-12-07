// Reports PersistentVolumeClaims whose resize does not finish: more
// storage is requested (spec.resources.requests.storage) than the volume
// has (status.capacity.storage) for 15 minutes. The conditions check
// reports the resize conditions (Resizing, FileSystemResizePending,
// ControllerResizeError, NodeResizeError); this one finds the resize which
// shows none, e.g. when the CSI driver has no resizer, and the infeasible
// ones of status.allocatedResourceStatuses (Kubernetes 1.32+), which are
// not conditions.
import { defineCheck } from "konmon";

// The grammar of resource.Quantity: a number, then a binary suffix (group
// 2), a decimal SI suffix (group 2) or a decimal exponent (group 3).
const quantity = /^([+-]?(?:\d+\.?\d*|\.\d+))(?:(Ki|Mi|Gi|Ti|Pi|Ei|n|u|m|k|M|G|T|P|E)|([eE][+-]?\d+))?$/;
const binary: Record<string, number> = {
  Ki: 1024,
  Mi: 1048576,
  Gi: 1073741824,
  Ti: 1099511627776,
  Pi: 1125899906842624,
  Ei: 1152921504606846976,
};
const decimal: Record<string, number> = { n: -9, u: -6, m: -3, k: 3, M: 6, G: 9, T: 12, P: 15, E: 18 };

// A Kubernetes quantity ("10Gi", "1e9") as bytes; undefined if it is none.
function parseQuantity(v: unknown): number | undefined {
  if (typeof v === "number") return isFinite(v) ? v : undefined;
  if (typeof v !== "string") return undefined;
  const m = quantity.exec(v);
  if (!m) return undefined;
  if (m[3]) return Number(v);
  const suffix = m[2];
  if (!suffix) return Number(m[1]);
  if (suffix in binary) return Number(m[1]) * binary[suffix];
  return Number(`${m[1]}e${decimal[suffix]}`);
}

// Resize conditions the conditions check reports already.
const resizeConditions = new Set(["Resizing", "FileSystemResizePending", "ControllerResizeError", "NodeResizeError"]);

export default defineCheck({
  name: "pvc-resize-pending",
  match: { resources: ["persistentvolumeclaims"] },
  forSeconds: 900,
  check(pvc) {
    if (pvc.metadata.deletionTimestamp || pvc.status?.phase !== "Bound") return [];
    const requestedText = pvc.spec?.resources?.requests?.storage;
    const capacityText = pvc.status?.capacity?.storage;
    const requested = parseQuantity(requestedText);
    const capacity = parseQuantity(capacityText);
    if (requested === undefined || capacity === undefined || requested <= capacity) return [];
    const state = pvc.status?.allocatedResourceStatuses?.storage;
    const infeasible = typeof state === "string" && state.endsWith("Infeasible");
    const conditions = (pvc.status?.conditions ?? []).filter(
      (c: any) => resizeConditions.has(c.type) && c.status === "True",
    );
    // The conditions check says why; an infeasible resize is reported
    // here in any case, it is not a condition.
    if (conditions.length > 0 && !infeasible) return [];
    let message = `resize to ${requestedText} does not finish: the volume has ${capacityText}`;
    if (state) message += ` (${state})`;
    else message += ", and no resize condition says why (does the CSI driver support expansion?)";
    return [{ message }];
  },
});
