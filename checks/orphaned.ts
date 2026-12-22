// Reports resources which neither a controller nor a GitOps tool manages:
// created by hand (kubectl apply, a plain helm install, the Rancher UI) and
// not in git. It assumes that everything in the cluster comes from git, so
// it is off by default.
//
// A resource is managed, and not reported, if it has an ownerReference;
// carries the tracking label or annotation of a GitOps tool (Flux, Argo
// CD, Fleet), installed in this cluster or not: the tool may run in
// another cluster and apply to this one, and no object shows whether it is
// still active, so its marks always count (a stale one, of a deleted
// Application or an uninstalled tool, hides an orphan); was created by the
// control plane, the kubelet or the distribution (RKE2's bootstrap RBAC and
// NetworkPolicies, Calico's defaults, what `argocd cluster add` creates);
// belongs to a Helm release of a HelmChart (the helm-controller of k3s and
// RKE2) which is managed itself, not applied by hand (a plain helm install
// is reported), or to a system chart Rancher installs itself (fleet,
// rancher-webhook, in their cattle-* namespace; Rancher itself and apps of
// the Rancher UI are reported); or is reconciled by an operator which sets no
// ownerReference (a label in the domain of an installed operator's API
// group, cert-manager Secrets, GitOps credentials, leader-election
// ConfigMaps, istiod's CA, kinds on the skip list).
// Rancher counts as such an operator for what only Rancher itself wrote
// (field managers rancher, rancher-v2.x-*, system-upgrade-controller) in
// its own places (cattle.io groups and CRDs, its namespaces and roles),
// unless a user created it through the Rancher API
// (field.cattle.io/creatorId); also its first-start marker ConfigMap
// cattle-system/admincreated, and the Fleet controller's state in
// cattle-fleet-system (field manager fleet). A PersistentVolumeClaim of a
// volumeClaimTemplate of an existing StatefulSet, within its replicas, is
// managed too.
// A Pod or Job without owner is only reported once it is older than
// maxDebugPodAge: `kubectl run` for debugging is fine for a while; a
// finished Job with ttlSecondsAfterFinished never (it deletes itself).
//
// A GitOps tool also marks what it writes as the field manager in
// metadata.managedFields (argocd-controller, kustomize-controller): Argo CD
// sets no tracking annotation on some objects (CRDs), the field manager is
// there anyway. A write to a subresource (status) does not count.
//
// Unlike korphan: the marks of GitOps tools count even if the tool is not
// in the cluster. An operator counts as installed if konmon watches one of
// its types (ctx.resources()), not if discovery lists its group. So
// with RBAC that hides cert-manager's types, or --exclude-resource of all of
// them, its TLS Secrets are reported. konmon keeps only the managers of
// managedFields: they give "manager X" hints. Secrets are metadata only,
// without the last-applied annotation; a Secret applied with kubectl apply
// gets the "kubectl apply" hint from its field manager. Labels which an
// operator adds to objects it only reads (readMarkerLabels) do not make an
// object managed; korphan v0.0.15 counts them (#68).
//
// The objects of one Helm release share a group: the text output shows
// them as one line (--group=false lists them).
//
// The annotation korphan.guettli.github.io/ignore with a reason exempts a
// resource; without a reason it does not.
//
// Ported from korphan (github.com/guettli/korphan, MIT),
// internal/korphan/classify.go and kubenorm.go.
import { defineCheck, Context, Finding, KubeObject } from "konmon";

type Labels = Readonly<Record<string, string>>;

const ignoreAnnotation = "korphan.guettli.github.io/ignore";

// The API groups of Kubernetes itself. Every other group was added by an
// operator (a CRD or an aggregated API server).
const builtinGroups = new Set([
  "",
  "apps",
  "batch",
  "autoscaling",
  "policy",
  "extensions",
  "admissionregistration.k8s.io",
  "apiextensions.k8s.io",
  "apiregistration.k8s.io",
  "apidiscovery.k8s.io",
  "authentication.k8s.io",
  "authorization.k8s.io",
  "certificates.k8s.io",
  "coordination.k8s.io",
  "discovery.k8s.io",
  "events.k8s.io",
  "flowcontrol.apiserver.k8s.io",
  "internal.apiserver.k8s.io",
  "networking.k8s.io",
  "node.k8s.io",
  "rbac.authorization.k8s.io",
  "scheduling.k8s.io",
  "storage.k8s.io",
  "storagemigration.k8s.io",
  "resource.k8s.io",
  "metrics.k8s.io",
  "admission.k8s.io",
]);

// Objects here belong to the control plane or the distribution. GitOps
// objects in these namespaces are recognized by their label first.
const systemNamespaces = new Set(["kube-system", "kube-public", "kube-node-lease"]);

// How a tool marks what it applies. The marks count whether or not the
// tool's types are in the cluster (a GitOps tool may run in another
// cluster), unless the tool has requires: the API group it needs here.
// fieldManagers: the names in metadata.managedFields of what the tool writes.
const managers: {
  name: string;
  labels: string[];
  annotations: string[];
  fieldManagers?: string[];
  requires?: string;
}[] = [
  {
    name: "flux",
    labels: ["kustomize.toolkit.fluxcd.io/name", "helm.toolkit.fluxcd.io/name"],
    annotations: [],
    fieldManagers: ["kustomize-controller", "helm-controller"],
  },
  {
    name: "argocd",
    labels: ["argocd.argoproj.io/instance"],
    annotations: ["argocd.argoproj.io/tracking-id"],
    fieldManagers: ["argocd-controller"],
  },
  {
    name: "fleet",
    labels: ["fleet.cattle.io/bundle-name"],
    annotations: [],
  },
  {
    // cert-manager sets no ownerReference on the TLS Secret of a Certificate.
    name: "cert-manager",
    labels: [],
    annotations: ["cert-manager.io/certificate-name"],
    requires: "cert-manager.io",
  },
  {
    // Rancher/Wrangler apply controllers (the k3s deploy and helm
    // controllers, Fleet) reconcile and prune what carries this label.
    name: "objectset",
    labels: ["objectset.rio.cattle.io/hash"],
    annotations: [],
  },
];

// Custom resources an operator creates without ownerReference or label:
// liqo's peering state, Calico's IPAM state, Cilium's security identities
// (the agent allocates one per set of Pod labels, the operator collects the
// unused ones) and endpoint slices (the operator batches CiliumEndpoints
// into them). More with the param skipKinds.
const operatorKinds: Record<string, string[]> = {
  "cilium.io": ["CiliumIdentity", "CiliumEndpointSlice"],
  "crd.projectcalico.org": ["IPAMBlock", "BlockAffinity", "IPAMHandle"],
  "core.liqo.io": ["ForeignCluster"],
  "authentication.liqo.io": ["Identity", "Renew", "ResourceSlice", "Tenant"],
  "ipam.liqo.io": ["IP", "Network"],
  "networking.liqo.io": [
    "Configuration",
    "Connection",
    "FirewallConfiguration",
    "GatewayClient",
    "GatewayServer",
    "GeneveTunnel",
    "InternalFabric",
    "InternalNode",
    "PublicKey",
    "RouteConfiguration",
    "WgGatewayClient",
    "WgGatewayClientTemplate",
    "WgGatewayServer",
    "WgGatewayServerTemplate",
  ],
  "offloading.liqo.io": [
    "NamespaceMap",
    "NamespaceOffloading",
    "Quota",
    "ShadowEndpointSlice",
    "ShadowPod",
    "VirtualNode",
    "VkOptionsTemplate",
  ],
};
const defaultSkipKinds = new Set(
  Object.entries(operatorKinds).flatMap(([group, kinds]) => kinds.map((k) => `${group}/${k}`)),
);

// Runtime state of an operator in a core kind (a ConfigMap), matched by a
// distinctive label: the key alone, or key=value when the key is generic.
const operatorStateLabels: [string, string][] = [
  ["reloader.stakater.com/meta-info", ""], // Stakater Reloader
  ["app.kubernetes.io/name", "clusterid-telemetry-configmap"], // liqo telemetry identity
];

// Labels an operator adds to objects it only reads, not creates: they do
// not count as a label in its domain. The agent-sandbox controller labels
// each SandboxTemplate it uses (#68).
const readMarkerLabels = new Set(["agents.x-k8s.io/sandbox-template-ref-hash"]);

const rancherGroups = ["management.cattle.io", "cluster.cattle.io"];

// Rancher labels whose value names the owner of an RBAC object.
const rancherOwnerLabels: [string, string][] = [
  ["authz.cluster.cattle.io/rtb-owner-updated", "rtb"],
  ["authz.cluster.cattle.io/rtb-owner", "rtb uid"],
  ["authz.cluster.cattle.io/crtb-owner", "crtb"],
  ["authz.cluster.cattle.io/clusterrole-owner", "roletemplate"],
  ["authz.management.cattle.io/gr-owner", "globalrole"],
  ["authz.management.cattle.io/grb-owner", "globalrolebinding"],
];

// Rancher label values whose key names the owner ("<ns>_<name>" or a UID).
const rancherOwnerValues = [
  "membership-binding-owner",
  "memberhsip-binding-owner", // Rancher's legacy misspelling
  "prtb-in-cluster-binding-owner",
  "crtb-in-project-binding-owner",
  "owner-user",
];

function groupOf(resource: string): string {
  const dot = resource.indexOf(".");
  return dot < 0 ? "" : resource.slice(dot + 1);
}

const globs = new Map<string, RegExp | null>();

// A RegExp for a pattern of Go's path.Match: * and ? (not across "/"),
// [classes] with ^ for negation, and \ to escape. null if malformed.
function glob(pattern: string): RegExp | null {
  let re = globs.get(pattern);
  if (re !== undefined) return re;
  let out = "";
  let ok = true;
  for (let i = 0; i < pattern.length && ok; i++) {
    const c = pattern[i];
    if (c === "*") out += "[^/]*";
    else if (c === "?") out += "[^/]";
    else if (c === "\\") {
      if (++i >= pattern.length) ok = false;
      else out += pattern[i].replace(/[.*+?^${}()|[\]\\/-]/g, "\\$&");
    } else if (c === "[") {
      // Go and JavaScript share the syntax of a class: ranges, ^ and escapes.
      const end = pattern.indexOf("]", i + 1);
      if (end < 0) ok = false;
      else {
        out += pattern.slice(i, end + 1);
        i = end;
      }
    } else out += c.replace(/[.*+?^${}()|[\]\\/-]/g, "\\$&");
  }
  re = null;
  if (ok) {
    try {
      re = new RegExp(`^${out}$`);
    } catch {
      re = null;
    }
  }
  globs.set(pattern, re);
  return re;
}

const units: Record<string, number> = { ns: 1e-9, us: 1e-6, µs: 1e-6, ms: 1e-3, s: 1, m: 60, h: 3600 };

const durations = new Map<string, number | null>();

// Seconds of a Go duration ("2h", "1h30m", "1.5h", "0"); null if malformed.
function parseDuration(s: string): number | null {
  let total = durations.get(s);
  if (total !== undefined) return total;
  total = null;
  if (s === "0") total = 0;
  else if (/^(\d+(\.\d*)?(ns|us|µs|ms|s|m|h))+$/.test(s)) {
    total = 0;
    for (const m of s.matchAll(/(\d+(?:\.\d*)?)(ns|us|µs|ms|s|m|h)/g)) total += Number(m[1]) * units[m[2]];
  }
  durations.set(s, total);
  return total;
}

// A Kubernetes-wide convention, not a sign of an operator: these keys are on
// hand-made objects too. cattle.io/creator=norman marks what a human made in
// the Rancher UI.
function conventionDomain(d: string): boolean {
  return (
    d === "kubernetes.io" ||
    d.endsWith(".kubernetes.io") ||
    d === "k8s.io" ||
    d.endsWith(".k8s.io") ||
    d === "helm.sh" ||
    d.endsWith(".helm.sh") ||
    d === "cattle.io"
  );
}

// A label in the domain of an installed operator's API group (liqo.io/x
// for networking.liqo.io). Annotations do not count: operators read
// annotations of objects they do not own (cert-manager.io/cluster-issuer on
// an Ingress). Nor do the labels of readMarkerLabels.
function operatorLabel(labels: Labels, cl: Cluster): string | null {
  for (const key of Object.keys(labels)) {
    if (readMarkerLabels.has(key)) continue;
    const slash = key.indexOf("/");
    if (slash < 0) continue;
    const d = key.slice(0, slash);
    if (!d.includes(".") || conventionDomain(d)) continue;
    if (cl.operatorDomain(d)) return d;
  }
  return null;
}

function looksLikeUID(s: string): boolean {
  if (s.startsWith("u-")) return /^u-[a-z0-9]+$/.test(s);
  return /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(s);
}

function rancherOwnerKey(k: string): boolean {
  if (k.includes("/")) return false;
  const i = k.indexOf("_");
  if (i > 0 && i < k.length - 1) return true;
  return looksLikeUID(k);
}

// "<namespace>_<name>" to "<namespace>/<name>". Rancher shortens values
// longer than 63 characters.
function rancherRTB(v: string): string {
  const i = v.indexOf("_");
  const out = i >= 0 ? v.slice(0, i) + "/" + v.slice(i + 1) : v;
  return v.length === 63 ? out + " (truncated)" : out;
}

// The Rancher object which reconciles an RBAC object without ownerReference.
function rancherOwned(labels: Labels): string | null {
  for (const [key, what] of rancherOwnerLabels) {
    if (labels[key]) return `rancher ${what} ${rancherRTB(labels[key])}`;
  }
  for (const k of Object.keys(labels).sort()) {
    const v = labels[k];
    for (const prefix of ["prtb", "crtb"]) {
      const p = `authz.cluster.cattle.io/${prefix}-owner-`;
      if (k.startsWith(p) && v === "true") return `rancher ${prefix} ${rancherRTB(k.slice(p.length))}`;
    }
    if (rancherOwnerValues.includes(v) && rancherOwnerKey(k)) return `rancher ${v} ${rancherRTB(k)}`;
  }
  return null;
}

// Cluster RBAC objects which RKE2 creates at bootstrap. Newer RKE2 also
// labels them rke2.io/bootstrapping=rbac-defaults.
const rke2RBAC = new Set([
  "kube-apiserver-kubelet-admin",
  "rke2-cloud-controller-manager",
  "rke2-cloud-controller-manager-auth-delegator",
]);

// NetworkPolicies of RKE2's CIS profile, in kube-system, kube-public and
// default.
const rke2NetworkPolicies = new Set(["default-network-policy", "rke2-flannel-host-networking"]);

// Objects calico-node and calico-kube-controllers create at start, by
// "Kind/name".
const calicoDefaults = new Set([
  "ClusterInformation/default",
  "FelixConfiguration/default",
  "BGPConfiguration/default",
  "IPAMConfig/default",
  "IPAMConfiguration/default",
  "KubeControllersConfiguration/default",
  "IPPool/default-ipv4-ippool",
  "IPPool/default-ipv6-ippool",
]);

// What `argocd cluster add` creates in the cluster Argo CD deploys to (the
// ServiceAccount and its token are in kube-system).
const argocdClusterAdd = new Set(["ClusterRole/argocd-manager-role", "ClusterRoleBinding/argocd-manager-role-binding"]);

// The self-signed CA istiod creates (without cacerts). Its leader-election
// ConfigMaps carry leaderAnnotation.
const istiodCA = "istio-ca-secret";

// Created by the control plane, the kubelet or the distribution.
function kubeInternal(obj: KubeObject, group: string): boolean {
  const { name, namespace = "" } = obj.metadata;
  const labels: Labels = obj.metadata.labels ?? {};
  const annotations: Labels = obj.metadata.annotations ?? {};
  const kind = obj.kind ?? "";
  if (systemNamespaces.has(namespace)) return true;
  // k3s bootstrap: the roots the deploy controller applies from disk.
  if (group === "flowcontrol.apiserver.k8s.io" || group === "k3s.cattle.io" || group === "helm.cattle.io") {
    return true;
  }
  if ((group === "crd.projectcalico.org" || group === "projectcalico.org") && calicoDefaults.has(`${kind}/${name}`)) {
    return true;
  }
  if (
    group === "rbac.authorization.k8s.io" &&
    ((kind.startsWith("Cluster") && rke2RBAC.has(name)) || argocdClusterAdd.has(`${kind}/${name}`))
  ) {
    return true;
  }
  if (kind === "NetworkPolicy" && group === "networking.k8s.io" && namespace === "default") {
    return rke2NetworkPolicies.has(name);
  }
  switch (kind) {
    case "Node":
    case "APIService":
    case "CertificateSigningRequest":
    case "IPAddress":
    case "ServiceCIDR":
      return true;
    case "PersistentVolume":
      return "pv.kubernetes.io/provisioned-by" in annotations;
    case "CustomResourceDefinition":
      return name.endsWith(".k3s.cattle.io") || name.endsWith(".helm.cattle.io");
    case "Namespace":
      return name === "default" || name.startsWith("kube-");
    case "PriorityClass":
      return name.startsWith("system-");
    case "ClusterRole":
    case "ClusterRoleBinding":
    case "Role":
    case "RoleBinding":
      return (
        labels["kubernetes.io/bootstrapping"] === "rbac-defaults" ||
        labels["rke2.io/bootstrapping"] === "rbac-defaults" ||
        name.startsWith("system:") ||
        (kind === "ClusterRole" && obj.aggregationRule != null)
      );
    case "ConfigMap":
      // liqo reflects it with a suffix.
      return name.startsWith("kube-root-ca.crt");
    case "Secret":
      return name.startsWith("sh.helm.release.v1.");
    case "ServiceAccount":
      return name === "default";
    case "Service":
      return namespace === "default" && name === "kubernetes";
    case "EndpointSlice":
      return namespace === "default" && labels["kubernetes.io/service-name"] === "kubernetes";
    case "Pod":
      return "kubernetes.io/config.mirror" in annotations;
    case "Lease":
      return group === "coordination.k8s.io";
  }
  return false;
}

// A Secret a Flux source uses to pull (secretRef), or a Kustomization to
// decrypt (decryption.secretRef): it cannot be in git.
function fluxCredential(secret: KubeObject, ctx: Context<Params>, fluxTypes: string[]): boolean {
  const { name, namespace } = secret.metadata;
  for (const r of fluxTypes) {
    const g = groupOf(r);
    for (const o of ctx.list(r, { namespace })) {
      const ref = g === "source.toolkit.fluxcd.io" ? o.spec?.secretRef?.name : o.spec?.decryption?.secretRef?.name;
      if (ref === name) return true;
    }
  }
  return false;
}

// The lock of client-go's leader election in a ConfigMap.
const leaderAnnotation = "control-plane.alpha.kubernetes.io/leader";

const helmCharts = "helmcharts.helm.cattle.io";

// Whether the object carries the mark of a tool which manages it, or a key
// of managerLabels or managerAnnotations.
function marked(obj: KubeObject, cl: Cluster, p: Params): boolean {
  const labels: Labels = obj.metadata.labels ?? {};
  const annotations: Labels = obj.metadata.annotations ?? {};
  const writers = fieldManagers(obj);
  for (const m of cl.managers) {
    if (m.labels.some((k) => k in labels) || m.annotations.some((k) => k in annotations)) return true;
    if (m.fieldManagers?.some((f) => writers.includes(f))) return true;
  }
  return (
    p.managerLabels.some((k) => k in labels) ||
    p.managerAnnotations.some((k) => k in annotations) ||
    p.fieldManagers.some((f) => writers.includes(f))
  );
}

// The field managers which wrote the object itself, not a subresource
// (status).
function fieldManagers(obj: KubeObject): string[] {
  return (obj.metadata.managedFields ?? []).filter((e) => !e.subresource && e.manager).map((e) => e.manager ?? "");
}

// Field managers which only modify objects others created (the
// distribution, aggregation, CA injection, restarts, reloads), or which say
// nothing: no hint.
const commonFieldManagers = new Set([
  "kube-apiserver",
  "kube-controller-manager",
  "kubelet",
  "k3s",
  "rke2",
  "clusterrole-aggregation-controller",
  "cert-manager-cainjector",
  "kubectl-rollout",
  "Reloader",
  "before-first-apply",
  "Go-http-client",
]);

// The release ("namespace/name") a HelmChart installs, if the helm-controller
// manages it and the HelmChart is managed itself: one of the distribution
// (kube-system, the k3s/RKE2 manifests directory with its objectset label)
// or from GitOps. A HelmChart applied by hand does not make its release
// managed.
function chartRelease(c: KubeObject, cl: Cluster, p: Params): string | null {
  const annotations: Labels = c.metadata.annotations ?? {};
  if ("helmcharts.helm.cattle.io/unmanaged" in annotations) return null;
  const managed =
    (c.metadata.ownerReferences ?? []).length > 0 ||
    systemNamespaces.has(c.metadata.namespace ?? "") ||
    marked(c, cl, p);
  if (!managed) return null;
  return `${c.spec?.targetNamespace || c.metadata.namespace}/${c.metadata.name}`;
}

// Part of a Helm release which the helm-controller of k3s and RKE2 installs
// from a HelmChart: same name, installed into spec.targetNamespace or the
// HelmChart's namespace (the RKE2 system charts, rke2-canal and the like).
// A plain helm install is not.
function helmChartRelease(obj: KubeObject, ctx: Context<Params>, cl: Cluster): boolean {
  const annotations: Labels = obj.metadata.annotations ?? {};
  const name = annotations["meta.helm.sh/release-name"];
  if (!name || !ctx.has(helmCharts)) return false;
  const release = `${annotations["meta.helm.sh/release-namespace"] ?? obj.metadata.namespace ?? ""}/${name}`;
  // Without targetNamespace the HelmChart is in the release's namespace:
  // with -n, the only HelmCharts konmon may have listed.
  const [ns] = release.split("/");
  const own = ns ? ctx.get(helmCharts, ns, name) : null;
  if (own && chartRelease(own, cl, ctx.params) === release) return true;
  if (!cl.helmReleases) {
    // Assigned only once listed: ctx.list throws if not all namespaces are
    // known.
    const releases = new Set<string>();
    for (const c of ctx.list(helmCharts)) {
      const r = chartRelease(c, cl, ctx.params);
      if (r) releases.add(r);
    }
    cl.helmReleases = releases;
  }
  return cl.helmReleases.has(release);
}

// The Helm releases ("namespace/name") which Rancher installs and upgrades
// itself (its system charts), in a cluster with Rancher or its agent
// (downstream clusters get rancher-webhook).
const rancherSystemCharts = new Set([
  "cattle-fleet-system/fleet",
  "cattle-fleet-system/fleet-crd",
  "cattle-system/rancher-webhook",
  "cattle-system/remotedialer-proxy",
  "cattle-system/system-upgrade-controller",
  "cattle-system/rancher-aks-operator",
  "cattle-system/rancher-aks-operator-crd",
  "cattle-system/rancher-ali-operator",
  "cattle-system/rancher-ali-operator-crd",
  "cattle-system/rancher-eks-operator",
  "cattle-system/rancher-eks-operator-crd",
  "cattle-system/rancher-gke-operator",
  "cattle-system/rancher-gke-operator-crd",
  "cattle-turtles-system/rancher-turtles",
  "cattle-provisioning-capi-system/rancher-provisioning-capi",
]);

// Part of a system chart of Rancher. Rancher itself and what is installed
// with helm or the Rancher UI are not.
function rancherSystemChart(obj: KubeObject, cl: Cluster): boolean {
  const annotations: Labels = obj.metadata.annotations ?? {};
  const name = annotations["meta.helm.sh/release-name"];
  if (!name || !cl.rancher) return false;
  const ns = annotations["meta.helm.sh/release-namespace"] ?? obj.metadata.namespace ?? "";
  return rancherSystemCharts.has(`${ns}/${name}`);
}

// Written by Rancher itself and nobody else, where Rancher keeps its own
// objects: its settings, features, drivers, CRDs, roles, the namespaces of
// projects and users, migration markers. Rancher writes as "rancher" or
// "rancher-v2.15.3-<controller>" -- but also what a user creates in its
// Explorer UI (steve), so only in these places. What a user created through
// the Rancher API carries field.cattle.io/creatorId and is reported; an
// object another writer created (kubectl, curl) and Rancher only annotates
// (a namespace assigned to a project) has that writer too.
function rancherWritten(obj: KubeObject, group: string, cl: Cluster): boolean {
  if (!cl.rancher || "field.cattle.io/creatorId" in (obj.metadata.annotations ?? {})) return false;
  if (!rancherPlace(obj, group)) return false;
  const writers = fieldManagers(obj).filter((m) => !systemFieldManagers.has(m));
  return writers.length > 0 && writers.every((m) => rancherWriters.has(m) || /^rancher-v\d+\.\d+/.test(m));
}

// Rancher and the operators it deploys (the system-upgrade-controller of
// its upgrade plans).
const rancherWriters = new Set(["rancher", "system-upgrade-controller"]);

// Writers which only modify what others created.
const systemFieldManagers = new Set(["kube-apiserver", "kube-controller-manager", "kubelet", "k3s", "rke2"]);

// Rancher's namespaces: cattle-*, fleet-*, local, of projects (p-xxxxx,
// local-p-xxxxx), of users (u-..., user-xxxxx) and of clusters (c-xxxxx,
// c-m-xxxxxxxx).
const rancherNamespace =
  /^(cattle-.+|fleet-.+|local|(local-)?p-[a-z0-9]{5}|u-[a-z0-9]+|user-[a-z0-9]{5}|c-[a-z0-9]{5}|c-m-[a-z0-9]{8})$/;

// The cluster roles Rancher creates from its role templates and for its
// projects and users.
const rancherClusterRole = /^(cattle-.+|p-[a-z0-9]{5}-namespaces-.+|globaladmin-.+)$/;
const rancherBuiltinRoles = new Set([
  "cluster-owner",
  "cluster-member",
  "create-ns",
  "project-owner",
  "project-owner-promoted",
  "project-member",
  "project-member-promoted",
  "read-only-promoted",
]);

function rancherPlace(obj: KubeObject, group: string): boolean {
  const { name, namespace } = obj.metadata;
  const kind = obj.kind ?? "";
  if (group === "cattle.io" || group.endsWith(".cattle.io")) return true;
  if (namespace) return rancherNamespace.test(namespace);
  if (group === "" && kind === "Namespace") return rancherNamespace.test(name);
  if (group === "apiextensions.k8s.io") return name.endsWith(".cattle.io");
  if (group === "rbac.authorization.k8s.io") return rancherClusterRole.test(name) || rancherBuiltinRoles.has(name);
  return false;
}

// Markers Rancher writes at its first start, without field manager.
const rancherMarkers = new Set(["cattle-system/admincreated"]);

// A PersistentVolumeClaim of a volumeClaimTemplate of a StatefulSet which
// exists: <template>-<statefulset>-<ordinal>, the ordinal within its
// replicas. The StatefulSet sets no ownerReference unless its
// persistentVolumeClaimRetentionPolicy deletes them. The claim of a
// deleted StatefulSet, or one left by a scale-down, is reported: it still
// costs storage.
function statefulSetClaim(obj: KubeObject, ctx: Context<Params>): boolean {
  const { name, namespace } = obj.metadata;
  const m = /^(.+)-(\d+)$/.exec(name);
  if (!m || !namespace || !ctx.has(statefulSets)) return false;
  const parts = m[1].split("-");
  for (let i = 1; i < parts.length; i++) {
    const sts = ctx.get(statefulSets, namespace, parts.slice(i).join("-"));
    const template = parts.slice(0, i).join("-");
    if (!(sts?.spec?.volumeClaimTemplates ?? []).some((t: KubeObject) => t.metadata?.name === template)) continue;
    // A claim left by a scale-down still costs storage: reported.
    const start = sts?.spec?.ordinals?.start ?? 0;
    const ordinal = Number(m[2]);
    return ordinal >= start && ordinal < start + (sts?.spec?.replicas ?? 1);
  }
  return false;
}

const statefulSets = "statefulsets.apps";

function finishedWithTTL(job: KubeObject): boolean {
  if (typeof job.spec?.ttlSecondsAfterFinished !== "number" || job.spec?.suspend === true) return false;
  return (job.status?.conditions ?? []).some(
    (c: { type?: string; status?: string }) => (c.type === "Complete" || c.type === "Failed") && c.status === "True",
  );
}

// Reconciled by an operator which sets no ownerReference.
function operatorOwned(obj: KubeObject, group: string, ctx: Context<Params>, cl: Cluster): boolean {
  const labels: Labels = obj.metadata.labels ?? {};
  const kind = obj.kind ?? "";
  const gk = group ? `${group}/${kind}` : kind;
  if (defaultSkipKinds.has(gk) || ctx.params.skipKinds.includes(gk)) return true;
  if (kind === "Secret" && group === "") {
    if ("argocd.argoproj.io/secret-type" in labels) return true;
    if (fluxCredential(obj, ctx, cl.fluxTypes)) return true;
  }
  if ((labels["app.kubernetes.io/managed-by"] ?? "").startsWith("cert-manager")) return true;
  if (operatorStateLabels.some(([k, v]) => k in labels && (v === "" || labels[k] === v))) return true;
  if (group === "rbac.authorization.k8s.io" && cl.rancher && rancherOwned(labels)) {
    return true;
  }
  if (group === "" && kind === "ConfigMap" && leaderAnnotation in (obj.metadata.annotations ?? {})) return true;
  if (kind === "Secret" && group === "" && cl.istio && obj.metadata.name === istiodCA) return true;
  if (rancherSystemChart(obj, cl) || helmChartRelease(obj, ctx, cl)) return true;
  if (rancherWritten(obj, group, cl)) return true;
  // The Fleet controller's own state (migration markers); fleet is also
  // the user agent of the fleet CLI, so only in its namespace.
  if (obj.metadata.namespace === "cattle-fleet-system" && fieldManagers(obj).includes("fleet")) return true;
  if (
    cl.rancher &&
    kind === "ConfigMap" &&
    group === "" &&
    rancherMarkers.has(`${obj.metadata.namespace}/${obj.metadata.name}`)
  )
    return true;
  if (kind === "PersistentVolumeClaim" && group === "" && statefulSetClaim(obj, ctx)) return true;
  return operatorLabel(labels, cl) !== null;
}

// How the object most likely got into the cluster, so you know where to
// look. None of these make it managed.
function hints(obj: KubeObject): string[] {
  const labels: Labels = obj.metadata.labels ?? {};
  const annotations: Labels = obj.metadata.annotations ?? {};
  const out: string[] = [];
  const add = (s: string) => {
    if (!out.includes(s)) out.push(s);
  };
  const release = annotations["meta.helm.sh/release-name"];
  const managedBy = labels["app.kubernetes.io/managed-by"];
  if (release) {
    const ns = annotations["meta.helm.sh/release-namespace"];
    add(`helm release ${ns ? ns + "/" : ""}${release}`);
  } else if (managedBy === "Helm") {
    add("helm");
  }
  if (managedBy && managedBy !== "Helm") add(`managed-by ${managedBy}`);
  const rancher = rancherOwned(labels);
  if (rancher) add(rancher);
  if (labels["cattle.io/creator"] === "norman") {
    const user = annotations["field.cattle.io/creatorId"];
    add(`rancher UI/API (norman)${user ? " by " + user : ""}`);
  }
  if (labels["kapp.k14s.io/app"]) add(`kapp (app id ${labels["kapp.k14s.io/app"]})`);
  if ("kubectl.kubernetes.io/last-applied-configuration" in annotations) add("kubectl apply");
  for (const m of fieldManagers(obj)) {
    if (m === "kubectl-client-side-apply") add("kubectl apply");
    else if (m === "helm") {
      if (!out.some((h) => h.startsWith("helm"))) add("helm");
    } else if (!commonFieldManagers.has(m) && !m.startsWith("k3s-supervisor@")) add(`manager ${m}`);
  }
  // Values come from the object: keep the message on one line.
  return out.map((h) => (/[\x00-\x1f\x7f]/.test(h) ? JSON.stringify(h) : h));
}

// What the check derives from ctx.resources(), which returns the same array
// for all calls of an evaluation.
type Cluster = {
  resources: string[];
  // The tools whose marks count.
  managers: typeof managers;
  rancher: boolean;
  istio: boolean;
  // The releases of managed HelmCharts ("namespace/name"), filled on first
  // use in an evaluation.
  helmReleases?: Set<string>;
  // The types of Flux which reference Secrets.
  fluxTypes: string[];
  // Whether a label domain belongs to an installed operator's API group,
  // or is a parent or child domain of one (liqo.io, networking.liqo.io).
  operatorDomain(domain: string): boolean;
};

let last: Cluster | null = null;

function cluster(resources: string[]): Cluster {
  if (last?.resources !== resources) {
    const groups = new Set(resources.map(groupOf));
    const operatorGroups = [...groups].filter((g) => !builtinGroups.has(g));
    const domains = new Map<string, boolean>();
    last = {
      resources,
      managers: managers.filter((m) => !m.requires || groups.has(m.requires)),
      rancher: rancherGroups.some((g) => groups.has(g)),
      istio: groups.has("networking.istio.io"),
      fluxTypes: resources.filter((r) =>
        ["source.toolkit.fluxcd.io", "kustomize.toolkit.fluxcd.io"].includes(groupOf(r)),
      ),
      operatorDomain(d) {
        let v = domains.get(d);
        if (v === undefined) {
          v = operatorGroups.some((g) => d === g || g.endsWith("." + d) || d.endsWith("." + g));
          domains.set(d, v);
        }
        return v;
      },
    };
  }
  return last;
}

type Params = {
  maxDebugPodAge: string;
  managerLabels: string[];
  managerAnnotations: string[];
  fieldManagers: string[];
  skipKinds: string[];
  ignoreNames: string[];
};

export default defineCheck<Params>({
  name: "orphaned",
  severity: "info",
  enabled: false,
  match: {
    resources: ["*", "secrets"],
    exclude: ["events", "events.events.k8s.io", "bindings"],
  },
  // Watched even with --exclude-resource, and findings are held while the
  // HelmCharts sync (helmChartRelease).
  reads: [helmCharts, statefulSets],
  params: {
    // A Pod or Job without owner younger than this is not reported.
    maxDebugPodAge: "2h",
    // Keys whose presence marks an object as managed, for tools konmon does
    // not know. ["meta.helm.sh/release-name"] accepts plain helm installs.
    managerLabels: [],
    managerAnnotations: [],
    // Field managers (metadata.managedFields) which mark an object as
    // managed, for tools konmon does not know.
    fieldManagers: [],
    // More operator kinds as "group/Kind" ("Kind" for the core group).
    skipKinds: [],
    // Globs of object names which are never reported.
    ignoreNames: [],
  },
  check(obj, ctx): Finding[] {
    const meta = obj.metadata;
    if ((meta.ownerReferences ?? []).length > 0) return [];
    const labels: Labels = meta.labels ?? {};
    const annotations: Labels = meta.annotations ?? {};
    const group = ctx.resource.group;
    const cl = cluster(ctx.resources());
    const p = ctx.params;
    const maxAge = parseDuration(p.maxDebugPodAge);
    if (maxAge === null)
      throw new Error(`param maxDebugPodAge: want a duration like 2h or 1h30m, got ${p.maxDebugPodAge}`);

    if (marked(obj, cl, p)) return [];
    if (kubeInternal(obj, group)) return [];
    if (operatorOwned(obj, group, ctx, cl)) return [];
    if (p.ignoreNames.some((g) => glob(g)?.test(meta.name))) return [];

    const ignore = annotations[ignoreAnnotation];
    if (ignore !== undefined && ignore.trim() !== "") return [];

    const kind = obj.kind ?? ctx.resource.resource;
    let message = "not managed by a controller or GitOps tool";
    // A finished Job with ttlSecondsAfterFinished deletes itself. One which
    // never finishes (suspended, Pods pending) is reported like any other.
    if (kind === "Job" && group === "batch" && finishedWithTTL(obj)) return [];
    if ((kind === "Pod" && group === "") || (kind === "Job" && group === "batch")) {
      const created = meta.creationTimestamp ? Date.parse(meta.creationTimestamp) : NaN;
      if (!isNaN(created) && ctx.now.getTime() - created < maxAge * 1000) return [];
      message = `${kind} without owner, older than ${p.maxDebugPodAge}`;
    }
    const h = hints(obj);
    if (h.length > 0) message += `; likely: ${h.join(", ")}`;
    if (ignore !== undefined) message += `; ${ignoreAnnotation} is empty, give a reason`;
    // The objects of one Helm release are one line in the text output: one
    // decision, to put the release into git or uninstall it.
    const release = annotations["meta.helm.sh/release-name"];
    // An empty ignore annotation is not hidden in a group.
    if (release && ignore === undefined) {
      const ns = annotations["meta.helm.sh/release-namespace"] ?? meta.namespace ?? "";
      const group = `helm release ${ns ? ns + "/" : ""}${release} is not managed by a controller or GitOps tool`;
      return [{ message, since: meta.creationTimestamp, group }];
    }
    return [{ message, since: meta.creationTimestamp }];
  },
});
