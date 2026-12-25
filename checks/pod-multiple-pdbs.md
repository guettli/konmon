---
summary: "Pods selected by more than one PodDisruptionBudget: the eviction API refuses to evict them (500), so a node drain fails"
from: [Popeye]
---

The eviction API does not support a Pod with more than one PodDisruptionBudget: it answers with an error (500), and `kubectl drain` (or anything else which evicts) cannot evict the Pod. Usually two budgets have overlapping selectors. A budget with an empty selector selects every Pod of its namespace.

Before draining a node, check only its Pods:

```
konmon check pod-multiple-pdbs --check-param pod-multiple-pdbs.node=NODE
```

## Fix

Change the selectors so that each Pod is selected by one budget at most, or delete the extra budget.

## Parameters

- `node`: report only Pods on this node; "" reports all.
