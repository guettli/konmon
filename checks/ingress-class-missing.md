---
summary: "Ingresses whose ingressClassName names an IngressClass which does not exist, or which name no class at all while there is no default class: no controller serves them"
from: [k8sgpt]
---

An Ingress controller serves the Ingresses of its IngressClass. An Ingress whose `spec.ingressClassName` names a class which does not exist, is served by no controller: its hosts and paths do not work. An Ingress which names no class while no IngressClass is marked as default is served only by a controller configured to watch Ingresses without a class (Traefik does by default, ingress-nginx with `--watch-ingress-without-class`).

Not reported: an Ingress with a load balancer address in its status (it is served), an Ingress with the legacy `kubernetes.io/ingress.class` annotation (it names a controller class, which needs no IngressClass object: Kong, HAProxy, older nginx), and the built-in GKE classes `gce` and `gce-internal`, which have no IngressClass object.

## Fix

Set `spec.ingressClassName` to an existing IngressClass (`kubectl get ingressclass`), or mark one class as default with the annotation `ingressclass.kubernetes.io/is-default-class: "true"`.
