// Reports PersistentVolumeClaims whose resize does not finish: more
// storage is requested (spec.resources.requests.storage) than the volume
// has (status.capacity.storage) for 15 minutes, and no resize condition
// says why. The conditions check reports the resize conditions (Resizing,
// FileSystemResizePending, ControllerResizeError, NodeResizeError, also
// with an infeasible resize); this one finds the resize which shows none,
// when the CSI driver has no resizer, and a volume created from a snapshot
// or clone smaller than requested.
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
    // The conditions check says why.
    if ((pvc.status?.conditions ?? []).some((c: any) => resizeConditions.has(c.type) && c.status === "True")) return [];
    const state = pvc.status?.allocatedResourceStatuses?.storage;
    const source = pvc.spec?.dataSourceRef ?? pvc.spec?.dataSource;
    let message: string;
    if (state) {
      message = `resize to ${requestedText} does not finish: the volume has ${capacityText} (${state})`;
    } else if (source && !pvc.status?.allocatedResources) {
      message = `volume has ${capacityText}, ${requestedText} requested: created from ${source.kind} ${source.name}, smaller than requested`;
    } else {
      message = `resize to ${requestedText} does not finish: the volume has ${capacityText}, and no resize condition says why (does the CSI driver support expansion?)`;
    }
    return [{ message }];
  },
});
