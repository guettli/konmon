---
summary: "container images without a tag or with the tag \"latest\": which version runs depends on when the node pulled it"
from: [Popeye]
---

An image without a tag is the tag `latest`. The tag `latest` moves: two Pods of one workload may run different versions, and a rollback does not bring the old version back. A Pod which moves to another node may get a newer image than before. Images pinned by digest (`image@sha256:...`) are fine.

Init containers count too. The Pods of a workload, the ReplicaSets of a Deployment and the Jobs of a CronJob are reported via the workload. Objects of other owners (an operator's custom resource, an Argo Rollout, a static Pod's Node) are reported themselves.

## Fix

Use a version tag (`nginx:1.27.3`) or a digest in the `image` of the container.
