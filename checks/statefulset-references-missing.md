---
summary: StatefulSets whose governing Service or the StorageClass of a volumeClaimTemplate does not exist
from:
  - k8sgpt
---

The governing Service (`spec.serviceName`) gives the Pods of a StatefulSet their stable DNS names (`POD.SERVICE.NAMESPACE.svc`). Without it the Pods run, but these names do not resolve. A `storageClassName` of a `volumeClaimTemplates` entry which does not exist means the claims of new Pods stay `Pending`.

The finding is only info: many charts never create the headless Service, and a missing StorageClass only matters when the StatefulSet scales up (the `pvc-not-bound` check reports the `Pending` claim then). `spec.serviceName` is optional since Kubernetes 1.30; a StatefulSet without it is not reported.

## Fix

Create the headless Service (`clusterIP: None`, selecting the StatefulSet's Pods) if something uses the Pods' DNS names. Create the StorageClass, or note that `volumeClaimTemplates` cannot be changed in place: the StatefulSet has to be recreated (e.g. `kubectl delete statefulset NAME --cascade=orphan`, then applied again) to use another StorageClass. This changes only the template: existing claims keep the old (missing) class, and only claims of new replicas get the new one.
