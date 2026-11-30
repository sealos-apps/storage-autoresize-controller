# Test environment baseline (2026-11-30)

Read-only discovery against the designated two-node cluster:

- Kubernetes v1.28.15, amd64; containerd 1.7.27-labring.1.
- Sealos 5.1.2-rc6.
- OpenEBS LVM driver 1.4.0, csi-resizer 1.8.0; `openebs-vg-lvm` allows expansion.
- VictoriaMetrics 1.124.0. Endpoint inside cluster: `http://vmselect-vm-stack-victoria-metrics-k8s-stack.vm.svc.cluster.local:8481/select/0/prometheus`.
- One cluster per endpoint; select `job="kubelet",metrics_path="/metrics"`. Source pairing uses every remaining label (including instance, node and prometheus).
- `timestamp(metric)` returned original scrape time, roughly 48s before evaluation in the inspected sample. Maximum age 2m; source group skew 30s.
- A 1Gi ext4 PVC reported 1020702720 bytes (~4.94% filesystem overhead). Completion tolerance: >=90% of target and <=target+16MiB; >=80% of requested increment must appear as filesystem growth after the request. Distinct sources may differ by at most 1%.
- Native namespace ResourceQuotas include `requests.storage: 200Gi` in existing tenant examples. Values are not defaults in this controller.

## Measurement identity boundary

Standard kubelet statistics do not contain PVC UID or the CSI measurement time. A fresh scrape is not proof of fresh CSI statistics. Controller state binds PVC UID; pre-creation samples are rejected, new PVCs wait a 5m identity window, source changes require rebaselining, and native target/capacity checks gate expansion. Known mismatched operation records are discarded, never reused. These guards assume a functioning kubelet volume-stats refresh cycle; they do not authenticate an arbitrarily stale CSI result freshly exported under a reused name. Unsupported monitoring that merges clusters or cannot establish its source identity must not be configured. Same-name replacement and growth/refresh timing are part of live acceptance; no claim of cryptographic metric-to-volume identity is made.

The tested support claim is this Kubernetes/CSI combination. Modern client libraries use stable core/storage/coordination APIs; other versions require their own acceptance run.

After review, a historical pre-creation query over the preceding 24 hours was added: if a capacity series is
present in the 24 hours preceding the current PVC creation time, automatic resize stays
blocked for that UID, beyond the finite observation window. An administrator who
has verified the current volume statistics may acknowledge this with
`resize.sealos.io/metrics-identity=<current PVC UID>`. This acknowledgement must
never be copied to replacement PVCs. It does not invent a UID label in kubelet
metrics. Historical-query failure also blocks expansion.

Configuration must explicitly declare `singleCluster: true` for a dedicated
endpoint, or provide a cluster identity equality matcher (`cluster`, `cluster_id`
or `kubernetes_cluster`). Bearer authentication requires HTTPS.

## Sealos cache scanner verification

Sealos 5.1.2-rc5/rc6 gives a positional build context priority over `--images`.
The original combination `--images=<runtime> .` silently scanned the context and
produced zero cached files in the actual CI run. Explicit image mode must omit
that positional `.`. An isolated designated-host reproduction produced zero files
with the context and 32 files / 13 runtime layers without it.

Preparation keeps the actual Deployment and installation image reference bound
for review; CI does not rely on automatic extraction from the JSON-formatted
manifest. After caching, CI checks the tag, SHA256 of every referenced blob and
runtime OS/architecture before building the cluster image. The check rejected the
empty cache and accepted the real cache. Both published indexes also require
`linux/amd64` and `linux/arm64`.

Source: [Sealos registry command implementation](https://github.com/labring/sealos/blob/v5.1.2-rc5/lifecycle/pkg/sreg/registry/commands/save.go).

## CSI allocation rounding

Live clamp acceptance requested `1500Mi`; OpenEBS LVM allocated/reported `2Gi`.
Completion therefore compares filesystem evidence with the confirmed native
capacity (which must already be >= the recorded request), preserving the original
`1500Mi` request and operation target. The annotation ceiling limits requested
capacity; it cannot prohibit a CSI driver from rounding its physical allocation.
The controller never increases the request merely to match that rounding.
