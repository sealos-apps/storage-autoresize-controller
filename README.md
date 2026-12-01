# Storage Autoresize Controller

A standalone Kubernetes controller for annotation-driven PVC auto-expansion,
with optional Sealos Storage Manager integration and no custom resource definitions.

独立部署的 Kubernetes 存储自动扩容控制器。通过 PVC 和 StorageClass 上的
`resize.sealos.io/*` annotations 声明策略，根据文件系统剩余空间和 inode 指标，
自动申请增加 PVC 容量。

> 项目状态：原生 kubelet 与 Prometheus 模式已通过指定 amd64 集群验收，默认无需监控服务。
> 双架构 Sealos 集群镜像、真实测试证据及支持边界见 [原生模式验收记录](docs/delivery/2026-12-01-native-acceptance.md)。
> ARM64 已完成构建和静态产物验证，尚无实机验收。
> Storage Manager UI 和联合安装尚未实现。

## 项目目标

- 无需 CRD，直接使用 Kubernetes 原生 PVC、StorageClass 和 annotations。
- 可脱离 Storage Manager 独立运行，支持通过 kubectl 或 GitOps 管理策略。
- 可与 Storage Manager 联合部署，由其提供策略配置、状态和事件展示。
- 根据可用空间或可用 inode 阈值触发扩容，支持固定容量或百分比增量及容量上限。
- 明确区分扩容请求已提交、底层扩容进行中和文件系统扩容完成。
- 为多租户环境提供容量限制，遵守 namespace 上的 Kubernetes ResourceQuota 存储配额。
- 最终以 Sealos 集群镜像交付，覆盖独立安装和联合安装两种方式。

与 HPA 类似，本项目通过指标驱动控制循环；调整对象是 PVC 的容量请求。
本项目只做扩容，不执行实际存储缩容，也不创建替代 PVC 或迁移数据。

## 工作方式

```text
PVC / StorageClass annotations + kubelet Summary / Prometheus metrics
                              |
                              v
                storage-autoresize-controller
                              |
               策略、指标、配额和扩容状态检查
                              |
                              v
            增加 PVC spec.resources.requests.storage
                              |
                              v
          Kubernetes / CSI 完成卷和文件系统实际扩容
```

控制器负责决定何时申请扩容及目标容量；实际扩容由 Kubernetes、CSI
external-resizer、存储驱动和 kubelet 完成。底层存储必须支持对应扩容能力。

## 部署模式

| 模式 | 自动扩容执行 | 策略配置和展示 |
| --- | --- | --- |
| 独立部署 | Controller 自行读取策略、获取指标并提交扩容请求 | kubectl、GitOps、Kubernetes Events 和指标 |
| 与 Storage Manager 联合部署 | 同一个独立 Controller 组件执行 | Storage Manager 提供管理界面和授权后的策略读写 |

两种模式使用相同的镜像和 annotation 契约。Controller 不依赖 Storage Manager
API、Encore runtime、浏览器会话或用户是否打开页面。Storage Manager 停机或卸载后，
已配置的自动扩容策略应继续执行。

Controller 将拥有独立的 Deployment、ServiceAccount、RBAC、配置、健康检查和
leader election。联合安装时应支持复用已有 Controller，避免两个独立安装实例重复管理同一 PVC。

首版只交付独立 Controller。Storage Manager UI 和联合安装属于后续独立阶段，
不作为首版发布依赖。设计与开发里程碑见
[独立 Controller 设计草案](docs/superpowers/specs/2026-11-30-standalone-controller-design.md)。

## Annotation 契约

统一使用 `resize.sealos.io` 前缀。第一版不提供 `resize.topolvm.io/*` 兼容逻辑。
默认空间/inode 阈值和百分比增量均为 `10%`，默认冷却时间 `5m`。

| 所在资源 | Annotation | 含义 |
| --- | --- | --- |
| StorageClass | `resize.sealos.io/enabled` | 是否允许该存储类型参与自动扩容 |
| PVC | `resize.sealos.io/storage_limit` | 自动扩容容量上限，配置示例为 `500Gi` |
| PVC | `resize.sealos.io/threshold` | 可用空间触发阈值，支持百分比或固定容量 |
| PVC | `resize.sealos.io/inodes-threshold` | 可用 inode 百分比触发阈值 |
| PVC | `resize.sealos.io/increase` | 每次扩容增量，支持百分比或固定容量 |
| PVC | `resize.sealos.io/cooldown` | 确认完成后到下次申请的冷却时间，默认 `5m` |

例如，以下策略声明剩余空间不足 20% 或剩余 inode 不足 10% 时，申请增加
`20Gi`，自动扩容目标不超过 `500Gi`：

```yaml
# 添加到已有、支持扩容的 StorageClass；仅展示相关字段。
metadata:
  annotations:
    resize.sealos.io/enabled: "true"
allowVolumeExpansion: true
```

```yaml
# 添加到使用上述 StorageClass 的 PVC；仅展示相关字段。
metadata:
  annotations:
    resize.sealos.io/storage_limit: "500Gi"
    resize.sealos.io/threshold: "20%"
    resize.sealos.io/inodes-threshold: "10%"
    resize.sealos.io/increase: "20Gi"
```

`threshold: "20%"` 表示剩余空间不足 20%，不是使用率达到 20%。配置上限不代表
预留了相应存储或账户配额，也不保证底层存储一定能够扩容。

必要的内部运行记录也使用 `resize.sealos.io/*`，如
`resize.sealos.io/state`、`resize.sealos.io/status` 和 `resize.sealos.io/message`；此类字段由 Controller 管理，不属于用户策略。
扩容状态优先使用 PVC 原生字段，并通过 Events、指标及必要的状态 annotations 提供原因。

## 运行条件与保护边界

- 首期面向已绑定的 Filesystem PVC；StorageClass 必须允许扩容，CSI 驱动必须支持扩容。
- 默认直接读取 kubelet 原生卷统计，无需 Prometheus、VictoriaMetrics 或 metrics-server。
  CSI 必须提供文件系统统计；也可显式选择兼容 Prometheus 的数据源。
- 指标缺失、过期、来源不明确或存在无法解释的容量差异时，暂停自动扩容并提供原因。
- 指标源聚合多个集群时，需要限定集群范围；同一 PVC 的多份采样需要明确聚合规则。
- 扩容中不得持续叠加新的容量请求；需要处理冷却时间、并发修改、人工扩容和重启恢复。
- PVC 策略受平台限制和 Kubernetes ResourceQuota 等约束；用户配置不能突破平台限制。
- Sealos 环境使用 namespace 上的原生 `requests.storage` 配额，不接入账户服务或用户 Token。
- 扩容前检查增量是否符合相关 ResourceQuota；API Server 的 quota admission 是最终约束，
  不能把本地读取的剩余额度当作已预留额度，也不修改配额对象。
- 配额读取失败或适用配额的使用量尚未就绪时阻止扩容；没有存储配额的 namespace
  仍受显式启用、PVC 上限和配置的平台上限约束。
- 自动扩容不依赖创建临时 File Browser Pod，也不通过挂载用户 PVC 来探测空间。

## 交付方式

独立交付物为 Sealos 集群镜像，包含 Controller 运行镜像及必要部署资源。
Storage Manager 的集群镜像可选择安装该组件，或使用集群中已有的安装。
Helm Chart、YAML 包和单个运行容器镜像不作为最终交付物。

安装方式见下方 Sealos 集群镜像说明；公开镜像发布与本地集群验收分别记录。

## 镜像 CI

[images 工作流](.github/workflows/images.yml) 参考 Storage Manager，使用组织的
Namespace amd64 / arm64 runner。推送 `main`、推送 `v*` 标签或手动触发时运行，
PR 仅执行就绪检查和代码验证，不发布镜像。

实现已提供 `.go-version`、Go 入口、Dockerfile、Makefile 与独立部署入口。
`make prepare-cluster-image IMAGE=...` 将准确运行镜像写入实际安装使用的资源，
与安装资源绑定；CI 使用不带位置参数的 `sealos registry save --images=...` 缓存该镜像，
并校验缓存内容及架构。集群镜像同时打包缓存和安装入口。

流程为源码与部署验证 → 双架构运行镜像 → 运行镜像多架构 manifest →
缓存运行镜像并构建双架构 Sealos 集群镜像 → 集群镜像多架构 manifest → 导出归档。
镜像地址约定为：

```text
ghcr.io/sealos-apps/storage-autoresize-controller/storage-autoresize-controller:<tag>
ghcr.io/sealos-apps/storage-autoresize-controller/storage-autoresize-controller-cluster:<tag>
```

普通提交使用 `sha-<短提交号>`，发行使用 `v*`，仅发行版本更新 `latest`。
手动触发的 `version` 输入只控制产物标签，构建源码始终来自所选 Git ref。
归档和 md5 校验文件作为 Actions artifacts 保留 1 天。

可选 OSS 同步沿用 Storage Manager 的配置：Secrets `OSS_ENDPOINT`、
`OSS_ACCESS_KEY_ID`、`OSS_ACCESS_KEY_SECRET`，以及 Variable `OSS_BUCKET`。
未配置时跳过 OSS 上传；无需新增 GHCR 密钥，镜像发布使用 `GITHUB_TOKEN`。
成功通过 CI 不代表已完成真实集群安装和扩容验收。

## 开发与验收约定

- 每项功能明确验收条件，完成本地测试、真实集群验证及受影响流程回归。
- 首版在不安装 Storage Manager 的情况下验收独立部署；UI 和联合安装阶段再补充相关回归。
- 覆盖阈值、上限、配额拒绝、指标异常、扩容失败、并发冲突、重启恢复和重复扩容保护。
- 验证 Sealos 集群镜像的实际安装、升级和运行流程，不能仅以构建成功作为验收。
- 小步提交有效改动，保留原因和验证记录，清理无用代码及临时调试内容。
- 测试必须编写并运行；测试文件及其修改仅供本地验证，不纳入 Git 提交。
- 不提交 kubeconfig、密码、Token、本地环境配置或生成的临时产物。
- 本地入口：`make verify`、`make test-race`、`make deploy-verify`。

## 参考与来源

本项目的初步设计参考 [TopoLVM pvc-autoresizer](https://github.com/topolvm/pvc-autoresizer)。
当前仓库不是上游 fork。策略名称、默认值和 GiB 取整约定参考上游；容量计算、
指标校验、配额及协调实现重新编写，归属见 [NOTICE](NOTICE)，许可证见 [LICENSE](LICENSE)。

- [Kubernetes PVC 扩容](https://kubernetes.io/docs/concepts/storage/persistent-volumes/#expanding-persistent-volumes-claims)
- [Kubernetes CSI 扩容机制](https://kubernetes-csi.github.io/docs/volume-expansion.html)

## Controller implementation

The standalone implementation is in `cmd/storage-autoresize-controller` and
`internal/`. It uses native Kubernetes APIs and does not require Storage Manager,
Encore, a webhook or CRDs. The current acceptance baseline is Kubernetes 1.28.15
with OpenEBS LVM 1.4.0; see [environment evidence](docs/delivery/environment.md).

Enable a StorageClass and set a per-PVC ceiling explicitly:

```sh
kubectl annotate storageclass <class> resize.sealos.io/enabled=true
kubectl annotate pvc -n <namespace> <pvc> \
  resize.sealos.io/storage_limit=100Gi \
  resize.sealos.io/threshold=10% \
  resize.sealos.io/inodes-threshold=10% \
  resize.sealos.io/increase=10% \
  resize.sealos.io/cooldown=5m
```

`threshold` and `increase` also accept positive Kubernetes quantities. Set
`inodes-threshold=0%` when inode metrics are unavailable. At least one trigger
must remain enabled. A complete expansion step must fit every applicable native
ResourceQuota. The controller never increases quota or shrinks a PVC.

First enablement establishes a baseline and waits for cooldown. Newly created
PVCs also wait a default five-minute observation window. The controller records
its state in `resize.sealos.io/state`, status in `resize.sealos.io/status` and a
bounded explanation in `resize.sealos.io/message`. It changes storage requests
only; CSI performs the actual expansion. Missing metrics and incomplete native
expansions pause further requests. See the environment document for the limits
of kubelet metric identity and filesystem capacity tolerance.

### Sealos cluster image installation

Install the **cluster image** built by the workflow. Fresh installations default
to native kubelet statistics and require no monitoring service:

```sh
sealos run <storage-autoresize-controller-cluster:tag> --env METRICS_SOURCE=kubelet
```

The controller connects to each consumer node's InternalIP and advertised kubelet
port, verifies its serving certificate against the Kubernetes CA, and authenticates
with its ServiceAccount. A certificate must identify the NodeName or selected IP.
If kubelet serving certificates use different roots, create a user-managed CA
ConfigMap in the installation namespace (key `ca.crt`):

```sh
kubectl create namespace storage-autoresize-system --dry-run=client -o yaml | kubectl apply -f -
kubectl -n storage-autoresize-system create configmap kubelet-serving-ca --from-file=ca.crt=/path/to/trusted-kubelet-ca-bundle.crt
sealos run <storage-autoresize-controller-cluster:tag> --env METRICS_SOURCE=kubelet --env KUBELET_CA_CONFIGMAP=kubelet-serving-ca
```

Never disable TLS verification. Kubelet token authentication and Webhook
authorization must be enabled, and controller Pods must reach kubelet HTTPS.
A valid cluster or explicit kubelet CA bundle is mandatory; missing roots cause
startup to fail, rather than using system Web PKI trust. The CA ConfigMap remains
user-owned and survives uninstall. CA changes require a
controller rollout; ServiceAccount token rotation is handled by client-go.

Native mode requires current Running Pods using direct PVC volumes. It checks
Pod UID, volume name, PVC reference, bound PV ClaimRef UID and original measurement
time. Unmounted volumes, unsupported CSI statistics, missing sources or stale
measurements wait without expansion. **A consumer Pod must be created strictly
after its PVC; equal second-resolution timestamps cannot prove mount identity.**
The Pod must also start strictly after the bound PV was created, protecting
against forced PV replacement while preserving delayed provisioning. Equal
second-resolution startup/PV times are likewise treated as ambiguous.
If either boundary is hit, recreate the consumer Pod after the PVC/PV exists; the
controller never restarts user Pods. Generic ephemeral volumes and Block mode are
not native auto-resize targets. CSI-internal statistics cache age cannot be
independently established beyond the kubelet's reported measurement time.

Existing URL-based installations retain Prometheus mode. Select it explicitly:

```sh
sealos run <storage-autoresize-controller-cluster:tag> --env METRICS_SOURCE=prometheus --env METRICS_URL=http://prometheus.monitoring.svc:9090 --env METRICS_SINGLE_CLUSTER=true
```

There is no silent fallback between providers. An explicit source switch clears
settings from the previous provider and establishes a fresh source baseline.

The image contains the exact runtime image cache, a native Helm chart and the
standalone installation entrypoint. `sealos run` invokes `helm upgrade --install`
using the embedded chart; a retained uninstalled release uses explicit
`helm install --replace` to avoid older Helm history-ordering bugs. No online
chart repository or chart dependency is needed.
The host needs Helm 3 or 4, `kubectl`, `bash`, and Python 3. It does not need Sealos
Cloud scripts. Default installation namespace is `storage-autoresize-system`, with two
replicas sharing one Lease. No StorageClass/PVC is enabled by installation.

Use `--env '"WATCH_NAMESPACES=tenant-a,tenant-b"'` for restricted operation: both cache
and PVC/Quota/Event permissions are scoped to those namespaces. Sealos parses
`--env` as CSV: quote the entire assignment for comma-containing namespace lists.
Set `metricsSelector` in the JSON config so its embedded label quotes survive
Sealos shell expansion. JSON configuration is recommended for complex values. StorageClasses
remain cluster-read-only. Native mode also grants Node/PV GET and nodes/stats GET,
plus Pod get/list only in watched namespaces. It grants no nodes/proxy, exec or
Secret-read access. Node statistics and bound PV metadata are cluster-scoped read
surfaces even when PVC mutation is restricted. Scope changes require uninstall/reinstall to remove old
RBAC. Incompatible overlapping installations are rejected by preflight. Run only
one administrative installation/update/uninstall at a time across releases;
preflight does not serialize simultaneous installers in different namespaces.

For non-default settings, place a JSON config on the installation host based on
[deploy/config.example.json](deploy/config.example.json), then use
`--env CONTROLLER_CONFIG=/absolute/path/config.json`. The configuration map is
preserved across upgrades; explicit environment values override it. A changed
configuration rolls out the Pods automatically. `INSTALL_NAMESPACE` must match
`leaderNamespace` when using a custom namespace.

In Prometheus mode, declare `singleCluster: true` only for a dedicated endpoint; shared endpoints require a cluster equality matcher. Historical series in the 24 hours preceding PVC creation block resizing even after cooldown. After verifying volume identity and measurements, an administrator may set `resize.sealos.io/metrics-identity=<current PVC UID>`; never copy that acknowledgement to another PVC.

HTTPS validates certificates. Bearer authentication requires HTTPS. For private CAs or bearer auth, create a Secret in
the installation namespace, set `METRICS_SECRET=<name>`, and set `metricsCAFile`
and/or `metricsTokenFile` in the config to `/etc/metrics-auth/<secret-key>`.
Credentials are mounted and never fetched using Secret-read RBAC. HTTP redirects
are rejected; bearer credentials are re-read to allow rotation.

Helm release defaults to `storage-autoresize-controller`. Set `RELEASE_NAME` for a
custom name and `INSTALL_NAMESPACE` (or `RELEASE_NAMESPACE`) for its namespace;
when both namespace variables are present they must agree. Resource names remain
stable, so a namespace supports one controller release. Do not rename an existing
release in place. Inspect it with:

```sh
helm status storage-autoresize-controller -n storage-autoresize-system
helm history storage-autoresize-controller -n storage-autoresize-system
```

For Helm values, use `HELM_VALUES_FILE=/absolute/path/values.yaml`. An optional
`APP_VALUES_DIR` defaults to
`/root/.sealos/cloud/values/apps/storage-autoresize-controller`; if present, its
`*-values.yaml` files are loaded in sorted order. No directory is required.
Precedence, from lowest to highest: chart defaults, retained Helm presentation
values and current ConfigMap controller settings, sorted app files, explicit
`HELM_VALUES_FILE`, `CONTROLLER_CONFIG` JSON, explicit environment overrides.
The packaged runtime image and protected lifecycle flags always win. Do not put
credentials into values or JSON: refer to user-managed mounted Secrets instead.
For example:

```yaml
replicaCount: 2
controller:
  metricsSource: kubelet
  namespaces: [tenant-a, tenant-b]
  kubeletCAConfigMap: kubelet-serving-ca
  interval: 30s
```

Sealos can retain prior `--env`/`--cmd` values. Pass `ACTION=install` and the intended
`INSTALL_NAMESPACE` explicitly when returning from uninstall or a different test
installation.

Upgrade by running the next cluster image with the same release/namespace. The
first upgrade from the old YAML installer validates recorded ownership and UIDs,
then records an exact working Helm baseline before applying the new chart. The
Deployment selector and runtime Lease UID/spec are preserved. Existing Helm
upgrades wait for readiness and roll back on failure (`HELM_TIMEOUT`, default
`180s`). A first install has no working revision to restore: a failure retains its
failed Helm revision and protected resources so a corrected retry or guarded
uninstall can recover. A retry from `failed` also keeps failed history rather than
rolling back to a superseded revision from a retired installation scope.
Only a verified completed uninstall retires old resource
UIDs and permits a different watch scope on reinstall. Runtime credential/CA validity remains subject to the health checks and
real workflow acceptance. Internal `legacyObjects` is reserved for migration and
is forced empty during ordinary Sealos installs.

Uninstall using the installed image's `ACTION=uninstall` entrypoint (or
`sealos run <cluster-image> --env ACTION=uninstall`). This removes the controller,
its permissions and Lease; PVCs, StorageClasses, ResourceQuotas, namespace and
configuration map remain. User policy and already submitted requests remain.
The entrypoint validates all recorded UIDs before changing Helm state, retains
Helm history, then deletes controller resources with UID preconditions. Interrupted
cleanup can be retried. The Lease is removed only after the Deployment terminates.
Sealos-managed chart resources use `helm.sh/resource-policy: keep`; raw
`helm uninstall` intentionally leaves them in place. Use `ACTION=uninstall` for
complete guarded cleanup. Direct chart deployments with `protectedResources:
false` use ordinary Helm cleanup and are not the Sealos delivery acceptance path.

### Local verification and packaging

```sh
go mod tidy
make verify
make test-race
make deploy-verify
make prepare-cluster-image IMAGE=<exact-runtime-image:tag-or-digest>
# On Linux, cache runtime images before building deploy/Kubefile:
cd deploy
sealos registry save --registry-dir=registry_amd64 --arch amd64 --images=<exact-runtime-image:tag-or-digest>
sealos build --build-arg TARGETARCH=amd64 -f Kubefile -t <cluster-image:tag> .
```

Tests are mandatory but stay local under the repository development contract.
New test files are ignored; inspect staged diffs explicitly before committing.

Explicit-cluster integration: `make test-integration KUBECONFIG=/absolute/path/config`. The harness lives in ignored `.local/integration.py` under the local-only test policy; missing harness/config fails clearly.

CSI drivers may round physical allocation above the requested size. `storage_limit`
limits controller requests; completion follows confirmed native capacity and
filesystem evidence without rewriting the request to the driver's rounded size.
