// Reports a Rancher whose feature token-hashing is off. Rancher then
// stores its API tokens (tokens.management.cattle.io) in plain text: anyone
// who can read that type, for example a read-only role for "everything
// except Secrets", gets the tokens and can act as their users, admins
// included. Turn the feature on (Global Settings, Feature Flags, or
// `kubectl patch features.management.cattle.io token-hashing --type merge
// -p '{"spec":{"value":true}}'`). Rancher then hashes the existing tokens
// too; it cannot be turned off again. Rotate the tokens which were
// readable. Rancher turns it on for upgrades from old versions, not for new
// installations.
//
// The value which counts is status.lockedValue (set by Rancher, e.g. with
// --features at install), else spec.value, else status.default.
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
