---
summary: "StorageClasses marked as default when there is more than one: which one a new claim gets is surprising"
from: [k8sgpt]
---

A PersistentVolumeClaim without `storageClassName` gets the default StorageClass. With more than one StorageClass marked as default (annotation `storageclass.kubernetes.io/is-default-class: "true"`), which one a new claim gets is surprising. Since Kubernetes 1.26 the newest default class wins; before, a claim without a class was rejected. Each of them is reported, with the names of all default classes.

## Fix

Keep the annotation on one StorageClass and remove it, or set it to `"false"`, on the others: `kubectl annotate storageclass NAME storageclass.kubernetes.io/is-default-class-`.
