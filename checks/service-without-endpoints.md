---
summary: "Services whose Pods exist but none is ready: traffic to them fails"
from: [k8sgpt]
---

Pods match the selector of the Service, but none of them is a ready endpoint in its EndpointSlices. Connections to the Service fail or time out. Usually the Pods fail their readiness probe, are still starting, or crash.

A Service without any matching running Pod is not reported: scale-to-zero, a suspended app or a Service for the Pods of a Job is normal. Services without a selector (endpoints managed by hand or by an operator) and `ExternalName` Services are skipped.

## Fix

Look at the Pods which match the selector (the message names it): `kubectl get pods -n NAMESPACE -l SELECTOR`, then `kubectl describe pod` for why they are not ready (readiness probe, crash, waiting for a dependency).
