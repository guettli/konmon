---
summary: ValidatingAdmissionPolicyBindings whose policy does not exist
from:
  - k8sgpt
---

The binding names a ValidatingAdmissionPolicy in `spec.policyName` which does not exist. The API server ignores such a binding, so the rules you meant to enforce are not checked. Usually the policy was renamed or deleted, or the binding was applied before (or without) its policy.

## Fix

Create the policy named in `spec.policyName`, correct the name in the binding, or delete the binding if the policy is gone on purpose.
