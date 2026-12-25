---
summary: "Nodes whose kubelet version is outside the version skew policy of Kubernetes (kubernetes.io/releases/version-skew-policy): newer than an API server, or more than three minor versions older than one (two for kubelets before 1.25)"
---

The [version skew policy](https://kubernetes.io/releases/version-skew-policy/) says which kubelet versions work with an API server. A kubelet outside it may still run, but this combination is not tested.

A kubelet exactly at the limit is reported as info: it is supported now, but the next upgrade of the control plane needs it upgraded first.

konmon asks the API server for its version with every discovery. During an upgrade of a control plane with several API servers both versions count for 30 minutes (konmon's choice). As the policy says, the kubelet must not be newer than the oldest API server, nor too far behind the newest. Virtual kubelets (virtual-kubelet, Liqo) are not checked: their version is not one of a kubelet.

## Fix

Upgrade the kubelet of the Node, or drain the Node and replace it with one of a supported version. A kubelet newer than the API server: upgrade the control plane first, or replace the Node with an older one.
