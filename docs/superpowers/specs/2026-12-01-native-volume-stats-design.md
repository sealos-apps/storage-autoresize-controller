# Native volume statistics and acceptance design

Implement the user's requested standalone controller without Prometheus, VictoriaMetrics or metrics-server. Keep annotations, quota admission, durable expansion and Sealos cluster-image delivery. Storage Manager integration remains later.

## Approach and decisions

Native mode reads HTTPS kubelet `/stats/summary` directly using the controller ServiceAccount and read-only `nodes/stats`. Node address/port come from the Node API; verify the certificate against the cluster CA or an explicitly mounted kubelet CA bundle, verifying the node name or selected Node IP SAN. Never skip TLS verification. API-server node proxy was considered but rejected because `nodes/proxy` GET can permit container execution. Host agents/privileged DaemonSets were rejected as unnecessary. Existing Prometheus provider remains an explicitly selected option; no automatic fallback across sources.

Configuration adds `metricsSource` (`kubelet` or `prometheus`), `kubeletCAFile` and deployment-only `kubeletCAConfigMap`. Empty source selects Prometheus when an existing metricsURL is present, otherwise kubelet. This preserves existing installs and makes fresh installs independent of monitoring. New native example has no monitoring URL. Native mode rejects Prometheus-only settings. Default CA is the ServiceAccount CA; custom kubelet serving roots must be installed explicitly in a user-managed ConfigMap containing ca.crt.

## Identity and observations

Read current scoped Pods, exact Node and bound PV with uncached Kubernetes reads. Require PV ClaimRef namespace/name/UID to match the PVC. Only direct PVC mounts on non-terminating Running Pods qualify. Require the Pod's creation time to be strictly after PVC creation (equal second-resolution timestamps are ambiguous): force-replacing a mounted PVC under a surviving Pod cannot establish new identity. Also require Pod status.startTime strictly after PV creation (equal seconds are ambiguous), so force-replacing a PV beneath a surviving Pod is rejected while delayed provisioning remains possible. Unmounted volumes wait; no synthetic filesystem data. For every eligible Pod volume, require a matching summary Pod UID, volume name and PVC reference; require measurement time at/after both creation times. All eligible sources must be present, fresh, internally valid, mutually consistent and within maxSampleSkew. Reject duplicate matching entries and values outside signed integer range. Re-list and compare the entire eligible mount identity set, plus PVC UID/PV binding, after collection. Evaluate age/future timestamps at collection completion. Normal controller optimistic locking remains authoritative for PVC writes.

Cache one summary per node UID/address/port for at most interval; errors never serve stale data; bound cache size to 64 nodes and 32MiB of raw JSON, evict expired/replaced entries and ignore unrelated Node status changes. Require valid explicit/cluster roots; never fall back to system trust. Requests have HTTP timeout, bounded body, context cancellation and no redirects. Source hash includes native mode, PVC/PV/Pod/Node UIDs and volume names; changes establish a fresh cooldown. No historical Prometheus acknowledgement is used by native mode. Native summary timestamps are kubelet measurements, not HTTP retrieval time; CSI-internal cache freshness cannot be independently proven and is documented.

## Deployment and authorization

Grant native mode namespace-scoped Pod get/list (watch only if used), cluster Node get, PV get, and nodes/stats get. Do not grant nodes/proxy, exec, Secrets read, PVC delete or namespace-external PVC patch. Node statistics and bound PV metadata are cluster-scoped read surfaces even when PVC writes are restricted. Mount custom CA from ConfigMap without ownership/adoption/deletion. Preserve install UID inventory and scope overlap rules; exercise native-to-Prometheus-to-native upgrades.

## Acceptance and scope

Local tests cover native identity/time/value/duplicate/missing/multi-source cases, transport TLS/auth/redirect/timeout/body limits, source caching and errors, both configuration modes and deployment RBAC. Extend previous boundary matrices for policy arithmetic, quota synchronization, native resize states and API failure semantics. Tests remain local-only; commit production code and delivery evidence only.

Deploy the exact Sealos cluster image to the designated two-node Kubernetes 1.28/OpenEBS cluster. Prove native-only configuration and no monitoring requests; exercise space/inode triggers, repeated growth to ceiling under continuous writes, checksums, cooldown/restart, quota admission contention, source/node/Pod changes, missing statistics and authorization failures, scope boundaries and install/update/uninstall preservation. Use isolated test resources and targeted fault injection; never disrupt the shared cluster API, production CSI or monitoring services. Record each check and its evidence. Dual-architecture artifact checks require actual embedded runtime caches; physical ARM64 execution, other CSI/filesystems, long-duration production soak and future UI are explicitly outside evidence available on this cluster. Do not label those verified.

Builder choices above follow the user's authorization to proceed using our preferred implementation; no additional product decision is required.
