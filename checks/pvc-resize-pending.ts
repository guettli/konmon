// Documented in pvc-resize-pending.md. The conditions check reports the
// resize conditions; this one only the resize which shows none.
import { defineCheck, parseQuantity } from "konmon";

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
