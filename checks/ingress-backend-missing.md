---
summary: Ingress backends which point to a Service (or a Service port) which does not exist, and load balancer errors in the Ingress status
from:
  - k8sgpt
  - Popeye
---

A backend of the Ingress (`spec.defaultBackend` or a path of `spec.rules`) names a Service which does not exist in the Ingress's namespace, a port name or number which the Service does not define, or no port at all. The ingress controller cannot route requests for it: clients usually get an error such as 503 from the controller.

A Service of type `ExternalName` is not checked for ports, since it usually has none. Backends which point to a `resource` instead of a Service are not checked.

The check also reports errors which the load balancer reports for a port in `status.loadBalancer.ingress[].ports[].error`.

## Fix

Create the Service, or correct the Service name or port in the Ingress. A port name must match a `name` in the Service's `spec.ports`, a port number its `port` (not its `targetPort`). For a load balancer error, see the message and the controller which set it.
