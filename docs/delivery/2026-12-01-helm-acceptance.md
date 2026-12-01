# Helm 内置部署验收记录（2026-12-01）

状态：本次部署变更的验收矩阵已完成，最终健康核验为 2026-12-01 14:07（Asia/Shanghai）。原始日志记录 UTC；覆盖边界见文末。

## 交付范围与产物

按本次要求，`sealos run` 使用集群镜像内的原生 Helm Chart 执行 `helm upgrade --install`；对保留历史的已卸载 release，显式使用 `helm install --replace`。Chart 是唯一资源渲染来源；Python 只负责配置适配、归属/UID 检查、旧安装迁移和受保护卸载。保留独立部署、原生 kubelet 数据源及 `resize.sealos.io/*` 策略，未修改 Go 业务逻辑。无需 Storage Manager、Cloud tools.sh 或在线 Chart 仓库。

- 功能及修复提交：`dd1c015`；验收文档单独提交。
- [最终双架构 CI #46585807059](https://github.com/sealos-apps/storage-autoresize-controller/actions/runs/46585807059)：成功。
- 集群镜像：`ghcr.io/sealos-apps/storage-autoresize-controller/storage-autoresize-controller-cluster:sha-dd1c015`。
- 集群多架构摘要：`sha256:843224c4c2ba1f418569d6a4e1fa40d51c184cbcccc155620646c0183afb5d3e`。
- 运行镜像：`ghcr.io/sealos-apps/storage-autoresize-controller/storage-autoresize-controller:sha-dd1c015`。
- 运行多架构摘要：`sha256:d64ba0d9b4786cf67a67a2c394f6a521c6f6bc5ed9ab72f1a1a455683ed59264`。

| 实际归档检查 | amd64 | arm64 |
| --- | --- | --- |
| 归档 SHA256 | `1fab086ebfbacb6333961239a97e29fc88df4a49ad2dfda6c03c03bced7b2a49` | `88f8ff4b1b819b1932393263ccd76c67a5ddf654ca64b81a588e3cb5c003c737` |
| 缓存运行 manifest | `sha256:43cf75c5c7bc35c32cecf912837929990c23264a9ff0906df4d79ad15503b2c7` | `sha256:4db3e1cbc05bb64b7434b6e835c44c8cbcb3e6e6798285fe30079ef765ac011e` |
| ELF e_machine | 62 | 183 |
| 二进制 | Go 1.27.4 / x/net 0.62.0；govulncheck 无漏洞 | 同左 |
| Chart、入口与缓存 | 从归档逐文件检查，渲染 image 与 image.json 一致，逐 blob 校验 | 同左 |

两个 OCI index 的 linux/amd64、linux/arm64 均由 CI 的 imagetools inspect 与断言核实，并从 GHCR 匿名 API 独立读取 HTTP 200、核对 digest 和平台。归档独立下载并核验 MD5、SHA256、缓存配置/层和实际 ELF。OSS 未配置，相关同步步骤按设计跳过，不作为镜像交付依据。

## 本地质量门禁

通过：`make test-integration KUBECONFIG=<ignored explicit path>`（4 项只读集成）、`make verify`、`make test-race`、`make deploy-verify`、`actionlint`、`shellcheck deploy/entrypoint.sh .github/scripts/install.sh`、`git diff --check`。

31 项本地部署断言覆盖 Chart 原生/Prometheus 渲染、全局/受限 RBAC、稳定 selector、外部 CA 挂载与移除、受保护标记、不拥有 Namespace/Lease/PVC/SC/Quota/Secret、镜像绑定、values 优先级与内部快照隔离、归属/UID/完整清单、迁移基线先于失败升级、首次失败历史保留、卸载重试/重装及 Helm 3/4 参数。

先观察失败测试，再实现和修复。独立评审发现并修复了首次原子安装丢失历史、重装旧 UID、清单遗漏、Deployment 缺失绕过 scope 和 Helm 4 list 参数五项问题。后续真实集群又发现并修复 Helm 3.16 在 revision≥10 的重装判断问题；另加回归，禁止 failed 新安装向已退役 scope 的历史版本回滚。Helm 3.16 lint 的多文档 JSON 解析差异也经过实际复现修复。测试文件按约定只保留本地，未加入 Git。

## 指定集群实测

环境：指定两台 amd64 主机，Kubernetes 1.28 / OpenEBS LVM；Sealos 5.1.2-rc6，主机 Helm 3.16.2。使用 CI 实际 amd64 集群镜像归档 `sealos load`，标记本地别名 `storage-autoresize-controller-cluster:helm-sha-dd1c015` 后执行安装入口。前段迁移、数据源和归属场景使用 sha-535955b 验证；后续改动只涉及安装失败恢复。最终 sha-dd1c015 重新验证了真实镜像升级、全局/受限卸载重装、revision≥10、跨 scope 失败重试、Helm 4 及数据流程。Helm 3.16 历史排序问题出现后，曾使用修正源码入口配合同一已验证运行镜像临时恢复测试安装；这次救援不计为最终镜像验收，之后已用最终归档完整复测。

每次 `sealos run` 使用 `--force`、显式配置文件及非交互输入；没有用源码替代镜像完成主验收。

| 场景 | 结果与证据 |
| --- | --- |
| 旧 YAML 安装迁移且请求配置无效 | 通过：Helm revision 1 记录原工作基线，2 失败，3 回滚 deployed；旧 Pod 和 Deployment UID 不变 |
| 从回滚版本升级到阶段镜像 | 通过：revision 4，2/2 Ready，镜像 sha-535955b；最终 dd1c015 又完成真实镜像升级与卸载重装 |
| PVC、数据、CA 和 Lease 保护 | 通过：原有 23 个 PVC 的 UID/request、原 Lease UID、CA UID/内容及 data 校验和在迁移/回滚后保持一致 |
| 缺少 Deployment 清单项时卸载 | 通过：修改 Helm 状态前拒绝 |
| 清单 UID 不匹配时卸载 | 通过：修改 Helm 状态前拒绝 |
| 资源归属被改为其他安装 | 通过：拒绝安装；上述拒绝前后 revision 均为 4 |
| values 覆盖、缓存镜像强制绑定 | 通过：interval 变为 12s，恶意 image 值被打包镜像覆盖；恢复 10s |
| 普通 values 注入 legacyObjects | 通过：未创建指定 Secret，普通安装强制清空内部快照 |
| 独立安装首次配置无效 | 通过：20s 超时，失败 release 历史保留；修正后 revision 2 deployed |
| Deployment 已缺失时更改 watch scope | 通过：拒绝，先要求完成卸载；清理后允许更改 scope 重装 |
| 卸载中断与幂等 | 通过：先原生 helm uninstall --keep-history，再删除测试 Service 模拟部分清理；入口可继续卸载、重复卸载并重装 |
| 独立测试安装最终清理 | 通过：无剩余 Pod；保留 namespace 和配置 |
| Helm 4.3.1 打包入口 | 通过：从最终归档提取的同一入口连接真实集群，完成安装、无效升级自动回滚及卸载；此附加检查通过本地 Helm 4 执行，主 Sealos 路径使用主机 Helm 3 |
| Native/Prometheus 切换与 CA 移除/恢复 | 通过：移除 CA 后不残留路径/挂载；Prometheus 模式移除 native 集群权限，恢复 native 后 watch 内 PVC patch 为 yes、default 为 no、Secret GET 为 no |
| 主安装完整卸载/重装 | 通过：controller 资源清理后重装 2/2 Ready；23 个原有 PVC UID/request、用户 CA 和 data 校验和保持一致；仅 controller 的 Deployment/Lease 重建 |
| 无监控网络下扩容与上限 | 通过：1→2→3→4Gi，达到 LimitReached 后停止；持续写入时间记录覆盖 3→4Gi，Pod UID 不变。显式调高上限后 4→5Gi，118 次读回 SHA256 全部与扩容前一致 |
| 最终归档的新一轮数据校验与配额回归 | 通过：5→6Gi，达到 LimitReached；持久化的扩容前 SHA256、全部读回与扩容后 SHA256 一致，Pod/PVC UID 不变；3Gi namespace 配额下 race-b 保持 1Gi/QuotaBlocked |
| 全局/受限 watch scope 切换 | 通过：已退役 release 的 revision 超过 10，显式 install --replace 成功；全局 cache/RBAC 生效，再卸载重装恢复受限权限；44 个现有 PVC UID/request 均不变。全局权限/启动测试临时设 maxVolumeSize=1Gi 防止触发原有测试卷，扩容数据流程在受限 namespace 验证 |
| 新 scope 重复安装失败 | 通过：两次无效配置均保留 failed 状态，旧 scope patch=no、新 scope patch=yes；没有回滚旧权限；修正后安装成功并清理 |

原有数据文件 `/data/payload` 的 SHA256：`db4b4b02cc64599be96dbb63c6cd8b60ae6f2549e4078e028e08ce8f6e4695df`。

## 安装与运维约定

```sh
sealos run ghcr.io/sealos-apps/storage-autoresize-controller/storage-autoresize-controller-cluster:sha-dd1c015 --force --env ACTION=install --env INSTALL_NAMESPACE=storage-autoresize-system --env CONTROLLER_CONFIG=/absolute/path/controller.json
helm status storage-autoresize-controller -n storage-autoresize-system
helm history storage-autoresize-controller -n storage-autoresize-system
```

测试集群的 kubelet 使用额外签发根，配置引用用户管理的 `kubelet-serving-ca` ConfigMap（key `ca.crt`），不关闭 TLS 校验。原生模式无需 Prometheus/VM。配置/values 的完整优先级和命名空间参数见 README。

Sealos 管理的资源带 `helm.sh/resource-policy: keep`，避免 Helm 按名称删除绕过 UID 防护。完整卸载必须用同一集群镜像的 `ACTION=uninstall`，入口先核验清单，再保留 Helm 历史、按 UID 删除控制器资源；先等待 Deployment 结束，再移除 Lease。裸 `helm uninstall` 会留下受保护资源。PVC、SC、Quota、用户 CA/Secret、namespace 和配置均不属于删除范围。

首次安装没有可回滚的工作版本，失败时保留 failed release 供修正/清理；只有存在工作版本的升级启用自动回滚。完成卸载后显式记录生命周期，之后才允许废弃旧 UID 并更改 scope 重装。不要并发执行多个安装器。

## 留痕与边界

本地原始证据在忽略目录 `.local/helm/`，远端镜像、配置与逐次 Sealos 日志在 `/root/storage-autoresize-acceptance/helm/`。主要命令由本地 `accept.py migration|fixture|main-cycle`、`guards.py`、`helm4.py`、`providers.py`、`growth.py` 执行，JSONL 逐条记录时间、预期、结果和日志文件。凭据和 kubeconfig 不进入证据包或 Git。

最终共有 88 个命名验收断言的最新结果通过，保留 102 次原始执行记录，包含故障注入、修复前失败和修复后重跑。31 项本地部署断言另行保留。证据包 `helm-dd1c015-evidence.tar.gz` 的 SHA256：`7cebc1f487fe961886541c25b1c7bac1c7309ccefcff7d7f6ccd85154ba08189`。证据包与两份镜像归档均保存到指定测试主机的上述目录；镜像归档还分别通过远端 MD5 复核。

最终运行 namespace 为 `storage-autoresize-system`，Helm release 为 `storage-autoresize-controller`，两个 Pod 分布在两台测试节点：

- `storage-autoresize-controller-6fcb98df7b-j5d49`
- `storage-autoresize-controller-6fcb98df7b-kwjjw`

两者 `/healthz`、`/readyz` 均为 ok，重启次数为 0，实际 imageID 均与 amd64 缓存 manifest `sha256:43cf75c5c7bc35c32cecf912837929990c23264a9ff0906df4d79ad15503b2c7` 一致。成功采集 kubelet summary 的指标已保存。所有测试写入进程已停止；最后一次 Sealos 操作明确恢复为主 namespace 的 ACTION=install，并通过幂等安装验证。

共享集群中现有 VM 没有被卸载；最终 controller 使用 kubelet、空 metricsURL，并通过 NetworkPolicy 只允许 API/DNS/kubelet 端口，8481 不在允许列表。最终归档上的 5→6Gi 扩容在此条件下完成。

验收脚本曾在恢复 NetworkPolicy 时携带旧 resourceVersion，API 正确返回 Conflict。已保留失败日志，改用新读取的 UID/RV 预条件补丁恢复，确认只允许 API/DNS/kubelet 端口且 8481 被重新阻断后才继续后续测试；这是本地验收脚本修正，未改动交付代码。脚本的纳秒时间解析、上限状态名和 I/O 时间边界也经过纠正，原始失败记录保留；最终判断使用持久化 SHA、全部读回数据和真实请求/完成时间，未修改控制器状态来制造通过。

物理 ARM64 主机、其他 CSI、真实节点断电和长时间 soak 不在本次环境覆盖范围。跨 release 并发安装没有全局锁，明确要求管理员串行操作。此前原生统计/异常边界测试记录继续保留在 [原生模式验收报告](2026-12-01-native-acceptance.md)，本次没有修改这些 Go 行为，也不将未重跑的边界称为新增实测。
