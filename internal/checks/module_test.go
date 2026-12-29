package checks

import "testing"

// The helpers parseQuantity, podRequests, formatBytes and formatUTC of the
// konmon module.
func TestModuleQuantities(t *testing.T) {
	e := load(t, `
import { defineCheck, formatBytes, formatUTC, parseQuantity, podRequests } from "konmon";
export default defineCheck({
  name: "quantities",
  match: { resources: ["pods"] },
  check() {
    const got = {
      m: parseQuantity("250m"),
      gi: parseQuantity("1.5Gi"),
      dot: parseQuantity(".5Ki"),
      exp: parseQuantity("1e3"),
      micro: parseQuantity("100u"),
      k: parseQuantity("2k"),
      num: parseQuantity(3),
      bad: String(parseQuantity("1 GB")),
      empty: String(parseQuantity(undefined)),
      // max(app 1 + sidecar 0.1, init 3 + the sidecar before it 0.1) + overhead 0.01
      init: podRequests({
        initContainers: [
          { name: "side", restartPolicy: "Always", resources: { requests: { cpu: "100m" } } },
          { name: "migrate", resources: { requests: { cpu: "3" } } },
        ],
        containers: [{ name: "app", resources: { requests: { cpu: "1" }, limits: { memory: "1Gi" } } }],
        overhead: { cpu: "10m" },
      }),
      podLevel: podRequests({ resources: { requests: { memory: "2Gi" } }, containers: [{ name: "a" }] }),
      none: podRequests(undefined),
      b: [formatBytes(512), formatBytes(1536), formatBytes(10 * 2 ** 30)],
      utc: formatUTC(new Date("2026-01-01T12:30:59Z")),
    };
    return [{ message: JSON.stringify(got) }];
  },
});`)
	res := evaluate(t, e, []Item{pod("p")})
	const want = `{"m":0.25,"gi":1610612736,"dot":512,"exp":1000,"micro":0.0001,"k":2000,"num":3,"bad":"undefined","empty":"undefined",` +
		`"init":{"cpu":3.11,"memory":1073741824},"podLevel":{"cpu":0,"memory":2147483648},"none":{"cpu":0,"memory":0},` +
		`"b":["512 B","1.5 KiB","10.0 GiB"],"utc":"2026-01-01 12:30 UTC"}`
	if len(res.Findings) != 1 || res.Findings[0].Message != want {
		t.Fatalf("got %+v\nwant %s", res.Findings, want)
	}
}

// checkedViaWorkload of the konmon module.
func TestModuleCheckedViaWorkload(t *testing.T) {
	e := load(t, `
import { checkedViaWorkload, defineCheck } from "konmon";
export default defineCheck({
  name: "via-workload",
  match: { resources: ["pods"] },
  check() {
    const o = (kind, controller) => ({ metadata: { name: "x", ownerReferences: [{ kind, name: "o", uid: "u", controller }] } });
    const got = {
      podOfRS: checkedViaWorkload(o("ReplicaSet", true), "pods"),
      podOfJob: checkedViaWorkload(o("Job", true), "pods"),
      notController: checkedViaWorkload(o("ReplicaSet", false), "pods"),
      podOfNode: checkedViaWorkload(o("Node", true), "pods"),
      rsOfDeployment: checkedViaWorkload(o("Deployment", true), "replicasets"),
      rsOfRollout: checkedViaWorkload(o("Rollout", true), "replicasets"),
      jobOfCronJob: checkedViaWorkload(o("CronJob", true), "jobs"),
      deployment: checkedViaWorkload(o("Deployment", true), "deployments"),
      noOwner: checkedViaWorkload({ metadata: { name: "x" } }, "pods"),
    };
    return [{ message: JSON.stringify(got) }];
  },
});`)
	res := evaluate(t, e, []Item{pod("p")})
	const want = `{"podOfRS":true,"podOfJob":true,"notController":false,"podOfNode":false,"rsOfDeployment":true,` +
		`"rsOfRollout":false,"jobOfCronJob":true,"deployment":false,"noOwner":false}`
	if len(res.Findings) != 1 || res.Findings[0].Message != want {
		t.Fatalf("got %+v\nwant %s", res.Findings, want)
	}
}

// limitRangeDefaults of the konmon module.
func TestModuleLimitRangeDefaults(t *testing.T) {
	e := load(t, `
import { defineCheck, limitRangeDefaults } from "konmon";
export default defineCheck({
  name: "limitranges",
  match: { resources: ["pods"] },
  check() {
    const lr = (...limits) => ({ metadata: { name: "x" }, spec: { limits } });
    const got = {
      filled: limitRangeDefaults(lr({ type: "Container", max: { cpu: "2", memory: "1Gi" }, default: { memory: "512Mi" }, min: { "ephemeral-storage": "1Gi" } })),
      request: limitRangeDefaults(lr({ type: "Container", default: { cpu: "1" }, defaultRequest: { cpu: "100m" } })),
      lastWins: limitRangeDefaults(lr({ type: "Container", defaultRequest: { cpu: "0" }, default: { cpu: "0" } }, { type: "Container", max: { cpu: "2" }, defaultRequest: { cpu: "100m" } })),
      other: limitRangeDefaults(lr({ type: "Pod", max: { cpu: "4" } }, { type: "Container", maxLimitRequestRatio: { cpu: "2" } })),
      none: limitRangeDefaults({ metadata: { name: "x" } }),
    };
    return [{ message: JSON.stringify(got) }];
  },
});`)
	res := evaluate(t, e, []Item{pod("p")})
	const want = `{"filled":{"requests":{"ephemeral-storage":"1Gi","cpu":"2","memory":"512Mi"},"limits":{"cpu":"2","memory":"512Mi"}},` +
		`"request":{"requests":{"cpu":"100m"},"limits":{"cpu":"1"}},` +
		`"lastWins":{"requests":{"cpu":"100m"},"limits":{"cpu":"2"}},` +
		`"other":{"requests":{},"limits":{}},"none":{"requests":{},"limits":{}}}`
	if len(res.Findings) != 1 || res.Findings[0].Message != want {
		t.Fatalf("got %+v\nwant %s", res.Findings, want)
	}
}

// The node helpers of the konmon module.
func TestModuleNodes(t *testing.T) {
	e := load(t, `
import { defineCheck, matchesNodeAffinity, matchesNodeSelectorTerms, schedulableOn, toleratesTaint } from "konmon";
export default defineCheck({
  name: "nodes",
  match: { resources: ["pods"] },
  check() {
    const ready = { conditions: [{ type: "Ready", status: "True" }] };
    const node = { metadata: { name: "w1", labels: { zone: "a", size: "8" } }, status: ready };
    const tainted = { ...node, spec: { taints: [{ key: "gpu", value: "yes", effect: "NoSchedule" }] } };
    const affinity = (terms) => ({ affinity: { nodeAffinity: { requiredDuringSchedulingIgnoredDuringExecution: { nodeSelectorTerms: terms } } } });
    const got = {
      termIn: matchesNodeSelectorTerms(node, [{ matchExpressions: [{ key: "zone", operator: "In", values: ["a"] }] }]),
      termGt: matchesNodeSelectorTerms(node, [{ matchExpressions: [{ key: "size", operator: "Gt", values: ["4"] }] }]),
      termField: matchesNodeSelectorTerms(node, [{ matchFields: [{ key: "metadata.name", operator: "In", values: ["w2"] }] }]),
      termEmpty: matchesNodeSelectorTerms(node, [{}]),
      termNone: matchesNodeSelectorTerms(node, []),
      selector: matchesNodeAffinity({ nodeSelector: { zone: "b" } }, node),
      affinity: matchesNodeAffinity(affinity([{ matchExpressions: [{ key: "zone", operator: "NotIn", values: ["b"] }] }]), node),
      tolerated: toleratesTaint({ tolerations: [{ key: "gpu", operator: "Exists" }] }, tainted.spec.taints[0]),
      wrongValue: toleratesTaint({ tolerations: [{ key: "gpu", value: "no", effect: "NoSchedule" }] }, tainted.spec.taints[0]),
      plain: schedulableOn({}, node),
      taint: schedulableOn({}, tainted),
      cordoned: schedulableOn({}, { ...node, spec: { unschedulable: true } }),
      notReady: schedulableOn({}, { ...node, status: {} }),
      tolerateAll: schedulableOn({ tolerations: [{ operator: "Exists" }] }, tainted),
    };
    return [{ message: JSON.stringify(got) }];
  },
});`)
	res := evaluate(t, e, []Item{pod("p")})
	const want = `{"termIn":true,"termGt":true,"termField":false,"termEmpty":false,"termNone":false,"selector":false,` +
		`"affinity":true,"tolerated":true,"wrongValue":false,"plain":true,"taint":false,"cordoned":false,"notReady":false,"tolerateAll":true}`
	if len(res.Findings) != 1 || res.Findings[0].Message != want {
		t.Fatalf("got %+v\nwant %s", res.Findings, want)
	}
}
