// Documented in rancher-token-hashing.md.
import { defineCheck } from "konmon";

export default defineCheck({
  name: "rancher-token-hashing",
  match: { resources: ["features.management.cattle.io"] },
  check(feature) {
    if (feature.metadata.name !== "token-hashing") return [];
    const value = feature.status?.lockedValue ?? feature.spec?.value ?? feature.status?.default;
    if (value !== false) return [];
    return [
      {
        message: "token hashing is off: Rancher stores its API tokens in plain text",
        since: feature.metadata.creationTimestamp,
      },
    ];
  },
});
