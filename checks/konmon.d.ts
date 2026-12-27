// Types for konmon checks. Print them with `konmon checks types`.
declare module "konmon" {
  /** A Kubernetes object as returned by the API server. Read-only. */
  export interface KubeObject {
    readonly apiVersion?: string;
    readonly kind?: string;
    readonly metadata: ObjectMeta;
    readonly spec?: any;
    readonly status?: any;
    readonly [key: string]: any;
  }

  export interface ObjectMeta {
    readonly name: string;
    readonly namespace?: string;
    readonly uid: string;
    readonly labels?: Readonly<Record<string, string>>;
    readonly annotations?: Readonly<Record<string, string>>;
    readonly creationTimestamp?: string;
    readonly deletionTimestamp?: string;
    readonly finalizers?: readonly string[];
    readonly ownerReferences?: readonly OwnerReference[];
    /** Who wrote the object: konmon keeps only manager, operation and subresource, each once. */
    readonly managedFields?: readonly ManagedFieldsEntry[];
    readonly [key: string]: any;
  }

  export interface ManagedFieldsEntry {
    /** The field manager, e.g. argocd-controller, kubectl-client-side-apply. */
    readonly manager?: string;
    /** Apply (server-side apply) or Update. */
    readonly operation?: string;
    /** Set for a write to a subresource, e.g. status. */
    readonly subresource?: string;
  }

  export interface OwnerReference {
    readonly apiVersion: string;
    readonly kind: string;
    readonly name: string;
    readonly uid: string;
    readonly controller?: boolean;
  }

  /** One entry of status.conditions. */
  export interface Condition {
    readonly type: string;
    readonly status: string;
    readonly reason?: string;
    readonly message?: string;
    readonly lastTransitionTime?: string;
    readonly [key: string]: any;
  }

  export interface Finding {
    /** Distinguishes several findings of one check on one object. */
    key?: string;
    /** One line, without an age: konmon adds the age from `since`. */
    message: string;
    /** When the problem started: a Date, an RFC3339 string or Unix ms. */
    since?: Date | string | number;
    /** Condition type(s), becomes the `condition` alert label. */
    condition?: string;
    /** Container name, becomes the `container` alert label. */
    container?: string;
    /** Extra values, become alert annotations. */
    details?: Record<string, string | number | boolean>;
    /** Overrides the severity of the check for this finding. */
    severity?: "critical" | "warning" | "info";
    /**
     * A one-line title for findings of this check which belong together,
     * like the objects of one Helm release ("helm release ns/name is not
     * managed ..."). The text output of check and findings shows two or more
     * findings with the same group and severity as one line, unless
     * --group=false. JSON output and alerts stay one per finding.
     */
    group?: string;
  }

  /** The resource type of the checked object. */
  export interface Resource {
    readonly group: string;
    readonly version: string;
    readonly resource: string;
  }

  export interface ListOptions {
    namespace?: string;
    /** Equality label selector. */
    labels?: Record<string, string>;
    /** Only objects with an ownerReference to this object (or uid). */
    owner?: KubeObject | string;
  }

  export interface ConditionChange {
    readonly observedAt: Date;
    readonly change: "set" | "removed";
    readonly type: string;
    readonly status: string;
    readonly reason: string;
    readonly message: string;
    readonly lastTransitionTime: string;
  }

  /**
   * The usage of the volume of a PersistentVolumeClaim, as the kubelet of
   * the Node which mounts it reports it (summary API). Fields the kubelet
   * does not report are undefined. For a local PV on a shared filesystem
   * (local-path) the numbers are those of the whole filesystem; a hostPath
   * PV has none.
   */
  export interface VolumeStats {
    readonly node: string;
    readonly pod: string;
    /** The name of the volume in the Pod spec. */
    readonly volume: string;
    readonly time: Date;
    readonly usedBytes?: number;
    readonly capacityBytes?: number;
    readonly availableBytes?: number;
    readonly inodes?: number;
    readonly inodesUsed?: number;
    readonly inodesFree?: number;
    /**
     * The growth of the used bytes per day (negative: shrinks), a line
     * through the hourly samples of the last 3 days; only with konmon run,
     * after a day of samples.
     */
    readonly growthBytesPerDay?: number;
    /** The first sample of the growth. */
    readonly growthSince?: Date;
    /** When the volume is full at this growth; not set if it does not grow. */
    readonly fullAt?: Date;
  }

  /**
   * The use of the containers of a Pod as the metrics API (metrics-server)
   * reports it.
   */
  export interface PodUsage {
    /** The time of the measurement. */
    readonly time: Date;
    /** By container name. */
    readonly containers: Readonly<
      Record<
        string,
        {
          readonly cpuCores: number;
          /** The working set: what counts for the memory limit. */
          readonly memoryBytes: number;
        }
      >
    >;
  }

  /**
   * The use of the containers of a workload over the last 7 days (as far as
   * the database has it), from the hourly samples konmon run records.
   */
  export interface WorkloadUsage {
    /** The start of the first hour with samples. */
    readonly since: Date;
    /** By container name. */
    readonly containers: Readonly<
      Record<
        string,
        {
          /** Hours with samples. */
          readonly hours: number;
          /** The 95th percentile of the hourly average CPU use. */
          readonly cpuCores: number;
          /** The highest CPU sample. */
          readonly cpuMaxCores: number;
          /** The highest working set seen. */
          readonly memoryPeakBytes: number;
        }
      >
    >;
  }

  /** A certificate, as ctx.certificates reads it: no keys. */
  export interface Certificate {
    /** Distinguished name, e.g. "CN=example.com,O=Example". */
    readonly subject: string;
    readonly issuer: string;
    readonly notBefore: Date;
    readonly notAfter: Date;
    readonly isCA: boolean;
    readonly dnsNames: readonly string[];
    /**
     * Publicly trusted: a root of the Mozilla (NSS) trust store as konmon
     * ships it, also re-issued or cross-signed (same subject and key), or a
     * CA issued by such a root (an intermediate of a public CA). Roots
     * which Mozilla removed, or which only a distribution ships, are not.
     */
    readonly publiclyTrusted: boolean;
  }

  /**
   * A certificate or token konmon found in the data of a Secret: in a key,
   * a kubeconfig, or the config of an Argo CD cluster. Never the secret
   * values.
   */
  export interface Credential {
    /** The key of the Secret's data. */
    readonly key: string;
    /**
     * What it is: "certificate", "token", "client
     * certificate of user admin in the kubeconfig", "CA of cluster prod in
     * the kubeconfig", "bearer token of Argo CD cluster prod", ...
     */
    readonly what: string;
    /** In the order of the data; [] for a token. */
    readonly certificates: readonly Certificate[];
    /** A JWT with an expiry time; null for certificates. */
    readonly token: {
      readonly subject: string;
      readonly issuer: string;
      /** iat, or nbf; null if the token has neither. */
      readonly issuedAt: Date | null;
      readonly notAfter: Date;
    } | null;
  }

  /** The usage of a filesystem as the kubelet reports it. */
  export interface FsStats {
    readonly usedBytes?: number;
    readonly capacityBytes?: number;
    readonly availableBytes?: number;
    readonly inodes?: number;
    readonly inodesUsed?: number;
    readonly inodesFree?: number;
  }

  export interface Context<P> {
    /** The time of this evaluation. Date and Math.random are deterministic. */
    readonly now: Date;
    readonly params: Readonly<P>;
    readonly resource: Resource;
    /**
     * Reads one object from konmon's cache, never from the API server.
     * resource is "pods", "deployments.apps", ... and must be in match or
     * reads. Use null as namespace for cluster-scoped objects. Throws if the
     * type is not available; returns null if the object does not exist.
     */
    get(resource: string, namespace: string | null, name: string): KubeObject | null;
    list(resource: string, options?: ListOptions): KubeObject[];
    /**
     * The versions (gitVersion, e.g. "v1.36.1+k3s1") of the API servers
     * konmon talked to in the last 30 minutes, distinct, sorted by version:
     * two during an upgrade of a control plane with several API servers.
     * Throws if none is known yet: the previous findings of the object
     * stay. Needs uses: ["server-version"].
     */
    serverVersions(): string[];
    /**
     * The readiness of the API server konmon is connected to, from
     * /readyz?verbose: its failing items (e.g. {name: "etcd", message:
     * "reason withheld"}), none if it is ready. Throws if not known (yet):
     * the previous findings of the object stay. Needs uses:
     * ["apiserver-readyz"].
     */
    apiserverReadyz(): { time: Date; failed: { name: string; message: string }[] };
    /**
     * When konmon saw the Node (by name) come back with a new boot ID
     * (status.nodeInfo.bootID): its reboots, oldest first, as far back as
     * the database keeps them; [] if none was seen. null if not known
     * (konmon check without --use-db). Throws if they could not be read:
     * the previous findings of the object stay. Reboots while konmon was
     * not running count as one (or none, if the Node came back with the
     * same boot); they are kept for --retention. Needs uses: ["node-boots"].
     */
    nodeReboots(node: string): Date[] | null;
    /** Whether a resource type is available (e.g. an optional CRD). */
    has(resource: string): boolean;
    /**
     * Whether konmon looks into the objects of a namespace: false for one
     * left out with --namespace or --exclude-namespace. Listing such a
     * namespace finds nothing, so a check which reads other namespaces
     * than the one of its object asks first.
     */
    coversNamespace(namespace: string): boolean;
    /**
     * The resource types of the cluster the check may read, sorted, as
     * "resource.group" ("pods" for the core group): e.g. to tell which
     * operators are installed. Includes types whose objects are not synced
     * yet (reading them throws). The same frozen array for all calls of an
     * evaluation, so a check can cache what it derives from it.
     */
    resources(): string[];
    readonly history: {
      /** Condition changes of an object. Needs uses: ["history"]. */
      conditions(obj: KubeObject | string, since?: Date): ConditionChange[];
    };
    /**
     * The usage of the volume of a PersistentVolumeClaim; null if no Pod
     * mounts it. Throws if it is not known (not read yet, a kubelet could
     * not be asked, out of date): the previous findings of the object stay.
     * Needs uses: ["volume-stats"].
     */
    volumeStats(pvc: KubeObject): VolumeStats | null;
    /**
     * The disks of a Node from its kubelet: root is the kubelet's
     * filesystem (nodefs), image the one of the container images (null if
     * it is root). null if the kubelet reports none. Throws if not known,
     * like volumeStats. Needs uses: ["volume-stats"].
     */
    nodeDisk(node: KubeObject): { readonly time: Date; readonly root: FsStats; readonly image: FsStats | null } | null;
    /**
     * The use of the containers of a Pod; null if the metrics API has no
     * measurement of it (yet). Throws if it is not known (not read yet, the
     * metrics API cannot be read, out of date): the previous findings of
     * the object stay. Needs uses: ["container-usage"].
     */
    containerUsage(pod: KubeObject): PodUsage | null;
    /**
     * The use of the containers of a workload over the last 7 days, by
     * namespace, kind (as konmon attributes Pods: "Deployment",
     * "StatefulSet", "DaemonSet", "CronJob", ...) and name; every Pod
     * counts. null if there is no database (konmon check without
     * --use-db) or no sample of the workload. Throws if the database could
     * not be read: the previous findings of the object stay. Needs uses:
     * ["usage-history"].
     */
    usageHistory(namespace: string, kind: string, name: string): WorkloadUsage | null;
    /**
     * The pod template of a Pod or a workload (resource is
     * ctx.resource.resource: pods, deployments, statefulsets, daemonsets,
     * replicasets, replicationcontrollers, jobs, cronjobs, rollouts of
     * Argo Rollouts), with the label selectors of its pod affinity, pod
     * anti-affinity and topology spread constraints, and the namespaces
     * they select; null for other objects. Selectors with labels a
     * controller adds (pod-template-hash, job-name, ...), empty or invalid
     * ones are left out. The rules are those of kubenorm (package
     * podselector).
     */
    podSelectors(obj: KubeObject, resource: string): PodSelectors | null;
    /**
     * The certificates in data: PEM (CERTIFICATE blocks; other blocks are
     * skipped) or base64 of PEM or DER (a caBundle). [] if there is none.
     */
    certificates(data: string | null | undefined): Certificate[];
    /**
     * The certificates and tokens in the data of a Secret; [] if it has
     * none. Throws if they are not known (not read yet, the Secrets cannot
     * be read, out of date): the previous findings of the object stay.
     * Needs uses: ["credentials"].
     */
    credentials(secret: KubeObject): Credential[];
    /** Debug logging (konmon --log-level debug). */
    log(...args: unknown[]): void;
  }

  export interface CheckDefinition<P = Record<string, never>> {
    /** Unique name; a user check with the name of a core check replaces it. */
    name: string;
    /**
     * Like log levels. "critical" and "warning" (default) alert; "info" is
     * best practice: it never alerts and is hidden unless --min-severity info.
     */
    severity?: "critical" | "warning" | "info";
    /** @deprecated Use severity. "hygiene" makes the check report info. */
    category?: "health" | "hygiene";
    /** false: the check is off by default and runs only with --enable-check. */
    enabled?: boolean;
    /**
     * false: the objects the check matches are checked from memory, but not
     * stored in the database on its account (no revisions, not in the web
     * UI unless another check stores them). For types which are large or
     * change often, like ConfigMaps. Default: true.
     */
    store?: boolean;
    match: {
      /**
       * "*", "pods", "deployments.apps", "ingresses.networking.k8s.io", ...
       * "*" does not include "secrets", nor the deprecated "endpoints" (use
       * "endpointslices.discovery.k8s.io") and "componentstatuses": name
       * them. Secrets are metadata only (apiVersion, kind, metadata; no data).
       */
      resources: string[];
      exclude?: string[];
    };
    /**
     * Other resource types the check reads with ctx.get/ctx.list. Secrets
     * are metadata only (apiVersion, kind, metadata; no data).
     */
    reads?: string[];
    uses?: (
      | "history"
      | "volume-stats"
      | "container-usage"
      | "usage-history"
      | "credentials"
      | "server-version"
      | "node-boots"
      | "apiserver-readyz"
    )[];
    /**
     * How long a finding must be open before it fires, for this check;
     * default: konmon's --for (2m). For states which are normal for a
     * while, e.g. Pods starting during a rollout.
     */
    forSeconds?: number;
    /**
     * Least time between two runs of the check in `konmon run`; default:
     * every evaluation (--eval-interval, 30s). For expensive checks of
     * slow changes. Between runs the findings stay as they are.
     */
    intervalSeconds?: number;
    /** Defaults; override with --check-param name.key=value. */
    params?: P;
    check(obj: KubeObject, ctx: Context<P>): Finding[] | void;
  }

  export function defineCheck<P>(check: CheckDefinition<P>): CheckDefinition<P>;

  /**
   * The certificate of a chain or bundle whose expiry counts: of a chain
   * (the first is a leaf, not self-signed) the leaf. Of a bundle (the first
   * is a CA or self-signed): its private CAs (not publiclyTrusted) grouped
   * by subject; of each group the longest-living one which is valid
   * already (a CA being rotated, old and new in the bundle, is quiet); of
   * the groups the one which expires first. Expired groups count only if no
   * group is valid: an expired CA next to a valid one is left over from a
   * rotation (which may change the subject, like the CAs of k3s). Public certificates count only
   * if the bundle has nothing else, by its longest-living one: a trust
   * store which mixes them with a private CA counts by the private CA.
   * undefined for no certificates.
   */
  export function relevantCertificate(certs: readonly Certificate[], now: Date): Certificate | undefined;

  /** The thresholds of expirySeverity, the params of the *-expires-soon checks. */
  export interface ExpiryThresholds {
    /** Warning once this share (0-100) of the lifetime has passed ... */
    readonly warningPercent: number;
    /** ... and at most this many days are left. */
    readonly warningDays: number;
    /** Critical once this share (0-100) of the lifetime has passed ... */
    readonly criticalPercent: number;
    /** ... and at most this many days are left. */
    readonly criticalDays: number;
  }

  /**
   * The severity of a certificate or token valid from notBefore to notAfter
   * at now, or null: critical once expired; critical once criticalPercent
   * of the lifetime has passed and at most criticalDays are left; warning
   * likewise with warningPercent and warningDays. Both conditions must hold:
   * the percentage makes short-lived credentials which are renewed on time
   * quiet, the days keep a 10-year CA quiet for years. Without notBefore
   * (or with an empty lifetime, or before notBefore) only the
   * days count.
   */
  export function expirySeverity(
    notBefore: Date | null | undefined,
    notAfter: Date,
    now: Date,
    thresholds: ExpiryThresholds,
  ): "critical" | "warning" | null;

  /**
   * Parses an RFC3339 timestamp like Kubernetes writes them. Unlike
   * new Date(s) it rejects timestamps without a zone (which Date reads as
   * local time). Returns undefined for anything else.
   */
  export function parseTime(s: unknown): Date | undefined;

  export interface PodSelectors {
    /** Path of the pod template in the object: "" for a Pod, "spec.template", ... */
    readonly path: string;
    readonly labels: Readonly<Record<string, string>>;
    /**
     * The label sets its Pods can have: labels, and for an Argo Rollout
     * also labels with those of its canary, stable, active or preview
     * metadata.
     */
    readonly labelSets: readonly Readonly<Record<string, string>>[];
    readonly selectors: readonly {
      /** e.g. "spec.template.spec.topologySpreadConstraints[0].labelSelector" */
      readonly path: string;
      readonly labelSelector: LabelSelector;
      /** The selector as text: "app=web,tier in (a,b)". */
      readonly selector: string;
      /**
       * The namespaces of the selected Pods: the term's namespaces, or the
       * one of the object if it has neither namespaces nor a
       * namespaceSelector.
       */
      readonly namespaces: readonly string[];
      /** Selects further namespaces by their labels ({} all); null if not set. */
      readonly namespaceSelector: LabelSelector | null;
      /** Whether it selects only Pods of the object's own namespace. */
      readonly ownNamespaceOnly: boolean;
    }[];
  }

  export interface LabelSelector {
    readonly matchLabels?: Readonly<Record<string, string>>;
    readonly matchExpressions?: readonly {
      readonly key: string;
      readonly operator: "In" | "NotIn" | "Exists" | "DoesNotExist";
      readonly values?: readonly string[];
    }[];
  }

  /** Whether labels match a metav1.LabelSelector. A null selector matches nothing. */
  export function matchesSelector(
    labels: Readonly<Record<string, string>> | undefined,
    selector: LabelSelector | null | undefined,
  ): boolean;

  /** Whether a selector is set but empty (it matches everything). */
  export function isEmptySelector(selector: LabelSelector | null | undefined): boolean;

  /**
   * The pod spec of a Pod or of the template of a workload (deployments,
   * statefulsets, daemonsets, replicasets, replicationcontrollers, jobs,
   * cronjobs); resource is ctx.resource.resource. undefined otherwise.
   */
  export function podSpec(obj: KubeObject, resource: string): any;

  /**
   * A Kubernetes quantity ("100m", "1Gi", "1e3") as a number (cores, bytes);
   * undefined if it is none.
   */
  export function parseQuantity(v: unknown): number | undefined;

  /** Bytes for a message, in binary units: "512 B", "1.5 GiB". */
  export function formatBytes(n: number): string;

  /**
   * A time for a message, to the minute and in UTC: "2026-01-01 12:30 UTC".
   * Stable, unlike toLocaleString: a message must not change from one
   * evaluation to the next.
   */
  export function formatUTC(t: Date): string;

  /**
   * The CPU (cores) and memory (bytes) a Pod spec requests, like the
   * scheduler counts it: the pod-level request (spec.resources) if set,
   * else the larger of its containers plus sidecars (init containers with
   * restartPolicy Always) and of each init container plus the sidecars
   * started before it; plus the Pod overhead. A container without a
   * request counts its limit (the API server sets the request so). Not
   * covered: the status of an in-place resize, which the scheduler counts
   * too while it is in progress.
   */
  export function podRequests(spec: any): { cpu: number; memory: number };

  /** Whether a pod spec tolerates a taint of a Node (its key, value and effect). */
  export function toleratesTaint(spec: any, taint: { key?: string; value?: string; effect?: string }): boolean;

  /**
   * Whether a Node matches NodeSelectorTerms (of a required node affinity
   * or of the node affinity of a PersistentVolume): one of the terms
   * matches, a term matches if all its matchExpressions and matchFields
   * (metadata.name) do. No terms or an empty term match nothing.
   */
  export function matchesNodeSelectorTerms(node: KubeObject, terms: readonly any[] | null | undefined): boolean;

  /**
   * Whether a Node matches the nodeSelector and the required node affinity
   * of a pod spec. Taints and the state of the Node are not considered.
   */
  export function matchesNodeAffinity(spec: any, node: KubeObject): boolean;

  /**
   * Whether the scheduler may place a Pod with this spec on a Node, apart
   * from free resources and Pod (anti-)affinity: the Node is Ready, not
   * cordoned nor being deleted, the Pod tolerates its NoSchedule and
   * NoExecute taints, and it matches the nodeSelector and the required node
   * affinity (matchesNodeAffinity).
   */
  export function schedulableOn(spec: any, node: KubeObject): boolean;

  /**
   * Whether the workload which owns the object (by its controller
   * ownerReference) is checked instead: a check of pod templates returns []
   * for these, so a problem is reported once, at the workload. True for Pods
   * of a ReplicaSet, StatefulSet, DaemonSet or Job, ReplicaSets of a
   * Deployment and Jobs of a CronJob; false for other owners (an operator's
   * custom resource, an Argo Rollout, a static Pod's Node).
   */
  export function checkedViaWorkload(obj: KubeObject, resource: string): boolean;

  /**
   * The requests and limits which a LimitRange gives a container without
   * them when its Pod is created (admission plugin LimitRanger): of its items
   * of type Container, `default` as limits and `defaultRequest` as requests,
   * filled in like the API server does (default from max, defaultRequest
   * from default, then min); a later item overwrites an earlier one. With
   * several LimitRanges in a namespace Kubernetes applies them in no fixed
   * order, each only for what is still missing: look at each. A Pod read
   * from the API has them already: use this for the pod templates of
   * workloads.
   */
  export function limitRangeDefaults(limitRange: KubeObject): {
    requests: Readonly<Record<string, string | number>>;
    limits: Readonly<Record<string, string | number>>;
  };

  /** The labels of a Pod or of the pod template of a workload. */
  export function podLabels(obj: KubeObject, resource: string): Readonly<Record<string, string>>;
}
