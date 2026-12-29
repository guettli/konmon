---
summary: "Gateway API objects which reference something that does not exist: a Gateway's GatewayClass, an HTTPRoute's parent Gateway, or an HTTPRoute backend Service (or its port)"
from: [k8sgpt, Popeye]
---

A Gateway whose GatewayClass does not exist is not served by any controller. An HTTPRoute whose parent Gateway does not exist is not attached anywhere, so its traffic never arrives. A backend Service which does not exist, or a port the Service does not define, makes requests to that backend fail.

Only parent references of kind `Gateway` and backend references of kind `Service` (in the core group) are checked. A route which attaches to several listeners of the same Gateway gives one finding for that Gateway.

## Fix

Correct the name (and namespace) in `spec.gatewayClassName`, `spec.parentRefs` or `backendRefs`, or create the missing object. For a missing port, use a `port` which the Service lists in `spec.ports`.
