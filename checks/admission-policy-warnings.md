---
summary: "CEL type-check warnings of ValidatingAdmissionPolicies: usually an expression which refers to a field that does not exist"
from: [k8sgpt]
---

The API server type-checks the CEL expressions of a ValidatingAdmissionPolicy against the schemas of the resources it matches and writes what it finds to `status.typeChecking.expressionWarnings`. A warning usually means an expression refers to a field that does not exist, often a typo or a field of another API version. Such an expression fails at admission time: with `failurePolicy: Fail` matching requests are rejected, with `Ignore` the policy is skipped. Either way the policy does not do what it should.

There is one finding per warning; the message names the field of the expression (`fieldRef`) and the warning of the API server.

## Fix

Correct the expression at the named field, e.g. the spelling of the field or the API version the policy matches. Check `kubectl get validatingadmissionpolicy NAME -o yaml` for the warnings after the change.
