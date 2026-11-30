# 独立 Storage Autoresize Controller 设计草案

状态：设计已批准并完成首版实现。实际验证结果与边界见 `docs/delivery/2026-11-30-acceptance.md`；本文件保留设计依据。

## 已确定的范围

用户已确定：

- 在 `sealos-apps/storage-autoresize-controller` 独立仓库开发。
- 首版只交付独立 Controller；Storage Manager UI 与联合安装后置。
- 策略使用 `resize.sealos.io/*` annotations，无 CRD。
- Sealos 配额使用 namespace 上的原生 Kubernetes ResourceQuota，例如
  `requests.storage` 的 hard 为 `200Gi`；不接入账户服务。
- 采用必要的上游逻辑复用与定制，保留许可证和归属，避免整仓搬运无关代码。
- 交付 Sealos 集群镜像；功能必须经过本地测试、真实集群验收与回归。
- 小步提交；测试文件及修改仅保留本地，不提交 Git；不提交环境凭据。

下文的默认值和具体技术选择是实现建议，不应视为用户逐项指定。

## 方案选择

| 方案 | 取舍 | 结论 |
| --- | --- | --- |
| 直接部署原版 pvc-autoresizer | 最快，但前缀、配额可见性及扩容状态保护需要额外适配 | 不采用 |
| 抽取上游必要逻辑后定制 | 复用策略和控制循环经验，明确新增保护及来源 | 采用此方向 |
| 完全自行实现 | 可自主设计，但需要重新验证全部基础行为 | 不优先 |

参考上游基线为 `topolvm/pvc-autoresizer` commit
`ed15d8abc676e746aa9174e83d8d2af83349b255`。逐文件记录实际复用来源；复制前
保留对应 Apache-2.0 许可证和版权声明。仅参考上游机制而新写的实现也需如实区分。
不复制上游 float 容量计算、仅比较旧指标容量的等待机制或不需要的 webhook。

## 架构与组件边界

- Go + controller-runtime；独立进程，不依赖 Encore 或 Storage Manager 的私有包。
- 使用原生 PVC、StorageClass、ResourceQuota watch/cache；周期重新评估指标。
- 提交扩容前通过不经过缓存的 Kubernetes reader 获取最新 PVC 与配额。
- 指标直接查询 Prometheus / VictoriaMetrics；全局批量查询，避免逐 PVC 扫描节点。
- 基于原生 PVC 状态与少量持久化 annotations 恢复判断，不依赖进程内历史。
- 使用共享 Lease 选主，默认安装在 `storage-autoresize-system`，默认 2 个副本。
  管理范围重叠的实例必须使用同一个选主 Lease；首期不支持重叠范围的独立多套安装。
- 暴露 `/healthz`、`/readyz` 和 `/metrics`，不要求 Ingress 或 Sealos Cloud 域名。
- 独立安装入口不依赖 `/root/.sealos/cloud/scripts/tools.sh`。

预期目录：

```text
cmd/storage-autoresize-controller/  独立运行入口
internal/config/                   配置与启动校验
internal/policy/                   annotation 解析和容量决策
internal/metrics/                  采样查询、完整性和新鲜度校验
internal/quota/                    namespace 存储配额预检查
internal/controller/               协调循环、更新与恢复
internal/observability/            日志、指标和事件协作者
deploy/                            Sealos Kubefile、安装入口和部署资源
docs/                              契约、运维和验收说明
```

## 策略与默认行为建议

仅处理 Bound、Filesystem、未删除中的 PVC；SC 必须有 `allowVolumeExpansion: true`
及 `resize.sealos.io/enabled: "true"`。PVC 必须有合法、正数的 `storage_limit`。
删除 PVC 的 `storage_limit` 或关闭 SC 自动扩容即停止后续自动申请；不撤销已提交扩容。

| 参数 | 默认值 / 规则 |
| --- | --- |
| `storage_limit` | 必填；Kubernetes quantity；不得超过配置的平台容量上限 |
| `threshold` | `10%`；可用空间低于阈值触发；支持整数百分比或正 quantity |
| `inodes-threshold` | `10%`；只支持整数百分比；`0%` 可关闭 inode 判断 |
| `increase` | `10%`；支持正整数百分比或正 quantity；不接受零增量 |
| `cooldown` | 新增可选 PVC annotation，默认 `5m`，从确认扩容完成开始计算 |
| 检查周期 | 全局默认 `1m`，正 duration，可配置 |
| 最大采样年龄 | 全局默认 `2m`，正 duration，可配置 |
| 指标请求超时 | 全局默认 `5s`，正 duration，可配置 |
| 管理范围 | 默认全 namespace；只对显式启用的 SC/PVC 执行动作，可配置 namespace 列表 |
| 平台容量上限 | 可选的全局正 quantity；未设置时依赖 PVC 显式上限及原生配额 |

百分比范围为 0–100；`0%` 表示关闭对应触发条件；至少启用一种触发条件。
增量百分比范围为 1–100。使用 Kubernetes quantity 与整数运算，拒绝溢出，避免 float
舍入产生意外容量。以 `max(spec.requests.storage, status.capacity.storage)` 为基数计算
增量，向上取整到 `1Gi`，随后截断到 PVC 上限；目标必须严格大于当前请求与当前容量。
已超过新下调上限的 PVC 仅停止扩容，不缩容。

## 原生 namespace 配额

`requests.storage` 限制 namespace 内 PVC 的申请容量总和，不是文件系统实际使用量。
例如 used=`180Gi`、hard=`200Gi` 时，候选扩容增量 `20Gi` 可尝试提交，`30Gi` 应阻止。
`200Gi` 是示例，不写死在代码或部署默认值中。

- 仅在稳定状态使用 `目标请求 - 最新 spec.requests.storage` 作为配额增量，不能拿文件系统
  used 来算。若存在 `status.allocatedResources.storage` 且不等于当前 request，或原生状态
  表示失败恢复中，首期暂停自动扩容、不参与请求回退；原生 quota 在这些状态下可能按
  allocated/request 的较大值计费，不能套用普通差额公式。
- 检查全部相关 ResourceQuota，而不是只挑第一个或只挑某个固定名称。
- 支持 namespace 总配额 `requests.storage`，以及
  `<storage-class>.storageclass.storage.k8s.io/requests.storage`。
- 每个 quota 的每个适用键单独检查，多个对象或键的余额不能相加。
  任一适用配额不足即为 `QuotaBlocked`。剩余额度不足完整候选增量时，首期阻止该次
  扩容，不自动缩小步长耗尽余额；这与 PVC `storage_limit` 的上限截断规则分开处理。
- quota 的 spec/status 尚未同步、相关 hard/used 缺失，或读取失败时，暂停该 PVC 扩容。
- 对包含存储配额且有首期尚未实现的 scope/scopeSelector 的对象，保守阻止并报告
  `UnsupportedQuotaScope`，不自行猜测适用性。
- namespace 成功读取但没有相关存储配额时，允许受其余策略约束的自动扩容。
- 本地预检查不预留额度。多个 PVC 或外部客户端并发消耗配额时，以 API Server 的
  quota admission 为最终裁决；被拒绝后重新读取状态并退避，不绕过 admission。
- Controller 不创建、修改或扩大 ResourceQuota，不管理 PVC 数量配额。

## 指标与数据完整性

- 使用 `kubelet_volume_stats_available_bytes`、`kubelet_volume_stats_capacity_bytes`；
  启用 inode 判断时另需 `kubelet_volume_stats_inodes_free` 和 `kubelet_volume_stats_inodes`。
- 对启用条件所需指标验证采样完整性、新鲜度、有限数值、容量正数和可用值范围。
- 使用指标时间查询区分 Prometheus 采样时间与 instant query 求值时间；Prometheus 采样时间
  也不等于 kubelet/CSI 底层统计生成时间，不能据此声称底层统计一定已刷新。
- 允许配置并校验集群和采集源 label selectors；禁止不同集群同名 PVC 的指标混入。
- 按 cluster/job/instance 等完整来源键配对 capacity/free/inodes 及其时间，限制组内采样
  时间偏差；不能跨节点、job、副本或明显不同抓取轮次拼接。对每个可信完整来源独立判断
  固定容量阈值、百分比阈值和 inode 阈值，再以任一触发合并决定；不能仅选最低可用比例。
  容量明显不一致时暂停。M0 必须固定并记录容量容差、最小增长证据与最大采样时间偏差，
  固定前不得进入带真实写入的扩容实现验收。
- 无挂载、指标缺失或不可用时不扩容，不通过创建 Viewer Pod 或直接挂载用户卷探测。
- 跟踪 PVC UID，避免名称复用沿用旧运行记录；标准 kubelet 指标通常只有 namespace/PVC 名称，
  UID 记录不能证明指标归属于当前卷。禁止在查询时简单拼接当前 PVC UID 就声称已验证归属。
  同名重建、旧序列继续被抓取和底层统计缓存必须列入 M0 核查及 M4 回归；M0 前不把此项
  标记为已解决。已知归属不确定时暂停扩容，必要时补充监控侧的身份/统计时间证据。

## 扩容协调与恢复

1. 校验最新 PVC、SC、策略、管理范围、删除状态和已有扩容状态。
2. 请求值大于当前容量，或原生 resize conditions / allocated resource status 表示进行中，
   均等待；不对人工或其他客户端已提交的扩容继续叠加请求。
3. 校验完整新鲜指标、冷却窗口、上限，计算候选目标，再检查原生配额。
4. 使用带 resourceVersion 乐观并发保护的原子 patch，更新 storage request 和必要运行记录。
   不覆盖无关 metadata/spec，不修改 PVC status。冲突后下一轮重新计算，不能重放旧目标。
5. 运行记录绑定 PVC UID 与当前目标，包含扩容前请求、指标容量和采样来源、请求时间与完成时间；使用有界值，
   不记录任何用户凭据。`pre_capacity_bytes` 单独不足以决定扩容已经完成。
6. 结合原生容量达到目标、resize 状态消退，以及请求之后满足 M0 所定容差与最小增长要求的
   文件系统证据确认完成，不能以任意容量增长作为完成。允许正常文件系统开销差异，
   不要求文件系统容量与申请容量字节完全相等。
7. Pod 切换、进程重启和 leader 切换后从 PVC 重建判断；失败或超时等待不会自动缩小请求、
   删除 PVC、重建 Pod 或扩大下一次目标。长期未完成通过事件说明需人工检查。

外部扩容与记录缺失的规则：

- UID 不匹配、运行记录缺失/损坏、当前请求目标被外部修改或采样来源变更时，旧记录不得
  用来确认新目标完成；先等待原生稳定状态，再验证当前容量的可信指标。
- 符合基线验证后持久化一次初始化/完成确认时间并进入冷却；首次启用也遵循此保守初始化，
  默认可能延后一个冷却窗口才提交首个自动扩容请求。
- 完成确认时间只在成功持久化时建立；写入失败不能进入下一次扩容，成功后不得因每次
  reconcile 或重启而重置。客户端响应丢失时重新读取原子 patch 的目标与记录，不能重复提交。

状态原因至少覆盖：`Ready`、`WaitingForMetrics`、`Resizing`、`Cooldown`、
`LimitReached`、`QuotaBlocked`、`InvalidPolicy`、`Unsupported`、`Error`。
只在状态变化时更新说明/事件，避免每分钟写入相同 annotations。

## 权限、日志与交付

- RBAC：PVC get/list/watch/patch；SC 和 ResourceQuota get/list/watch；Events create/patch；
  安装 namespace 内 Lease get/list/watch/create/update/patch。不授予用户 PVC 删除权限。
  namespace 限定模式同时限制缓存范围与 namespaced RoleBindings；SC 保持集群只读，
  不能只限制配置列表却仍授予全局 PVC patch 权限。
- 指标 URL 必须启动校验；TLS 证书校验默认开启，可挂载 CA 和认证 Secret，Controller
  不需要任意读取集群 Secret 的 RBAC。多集群 selector 无法确定时拒绝启用该指标配置。
- 使用统一 observability 协作者记录决策、Kubernetes 与指标查询操作；日志不包含凭据。
  指标使用有界 reason/result，不把每个 PVC 名作为 metric label；资源详情通过 Events/日志查询。
- Sealos 集群镜像包含 Controller 运行镜像缓存、安装入口与部署资源；使用现有 CI 双架构流程。
- 安装时不自动开启任何用户 SC/PVC 策略。升级保留配置与策略；卸载仅删除控制器管理资源，
  不删除用户 PVC、SC、ResourceQuota，也不撤回已有容量申请。
- 安装入口用管理身份检查已存在的控制器安装、作用域和 Lease 身份；检测到重叠范围且
  选主身份不兼容时拒绝安装/升级，不给运行时新增部署资源扫描权限。
- 本期不修改 Storage Manager 仓库；不实现 UI、账户服务、CRD、webhook、缩容或预测扩容。

## 开发里程碑与验收

| 里程碑 | 交付与验证 |
| --- | --- |
| M0 集群核查 | 只读确认 Kubernetes/CSI/SC、原生配额和指标；固定支持范围、容差及最低版本 |
| M1 策略与指标 | 上游来源记录、参数解析、整数容量计算、完整/过期/冲突指标判断；本地单元回归 |
| M2 协调与配额 | 原子扩容更新、原生 quota 预检查与 admission 拒绝处理、扩容中和冷却恢复；fake API/envtest 回归 |
| M3 独立运行与打包 | 运行入口、配置、选主、健康检查、事件指标、最小 RBAC、Makefile、Dockerfile、部署和 Sealos Kubefile |
| M4 集群验收 | 从 CI 产出集群镜像安装；真实写入触发扩容、内容完整性、配额拒绝、并发、故障、切主、升级和卸载回归 |

M1/M2 可小步本地提交；Go 代码合入 main 时必须一起具备 CI 要求的构建/部署入口和保护逻辑，
不发布无实际功能的占位 Controller。未来 Makefile 需要提供 `verify`、`deploy-verify`、
`prepare-cluster-image IMAGE=...`，并提供显式 kubeconfig 的集群集成测试入口。

验收必须包含：未启用不动作、空间/inode 触发、无 inode 时显式关闭 inode 判断、固定/比例增量、
上限截断、配额完整步长不足、多个相关配额、SC 专属配额、配额 API 读取失败、并发抢占剩余额度、
人工扩容与目标变化、allocated/request 恢复状态、运行记录复制或丢失、API 响应丢失、
确认完成写入失败、同名重建旧指标、CSI 扩容未完成、重启/切主以及全程不安装 Storage Manager。
测试本地编写并运行，不纳入提交；交付记录保留命令、结果、提交号、镜像 digest 与验证缺口。

## 参考

- [上游源码基线](https://github.com/topolvm/pvc-autoresizer/tree/ed15d8abc676e746aa9174e83d8d2af83349b255)
- [Kubernetes 存储配额](https://kubernetes.io/docs/concepts/policy/resource-quotas/#quota-for-storage)
- [Kubernetes PVC 扩容及失败恢复](https://kubernetes.io/docs/concepts/storage/persistent-volumes/#expanding-persistent-volumes-claims)
