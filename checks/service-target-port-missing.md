---
summary: "Service ports whose named targetPort is not a port of any Pod the Service selects: the EndpointSlices list those Pods without that port, so traffic to it fails although the Pods are ready"
from: [Popeye]
---

A named `targetPort` refers to a container port by its name. If no selected Pod has a port of that name, the EndpointSlices list the Pods without that port, and traffic to the Service port fails although the Pods are ready.

Like the EndpointSlice controller, the check needs the name and the protocol to match a port of a container or of a sidecar (an init container with `restartPolicy: Always`). Only names are checked: a numeric `targetPort` works whether or not a container declares it. Services without selector, `ExternalName` Services and Services without running Pods are skipped.

## Fix

Use the name of a container port (`ports[].name`) as `targetPort`, or add a port of that name and protocol to the container, or use the port number.
