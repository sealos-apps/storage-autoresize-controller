# 原生卷统计与独立部署验收记录（2026-12-01）

状态：指定环境验收矩阵已完成。最终健康、隔离与 RBAC 核验时间为 2026-12-01 11:44（Asia/Shanghai）；原始日志保留 UTC 时间。支持范围与未覆盖项见文末。

## 交付范围

独立 `storage-autoresize-controller`，无需 Storage Manager、CRD、Prometheus、VictoriaMetrics 或 metrics-server。用户策略继续使用 `resize.sealos.io/*` annotations；通过原生 namespace ResourceQuota 限制完整扩容增量。默认直接访问经过 TLS 验证的 kubelet `/stats/summary`，可显式选择 Prometheus。无自动数据源降级。

验收使用指定两台 amd64 主机上的 Kubernetes 1.28 / OpenEBS LVM。共享集群的监控组件没有被卸载；通过 Cilium NetworkPolicy 阻断 controller 到实际 VictoriaMetrics 8481 端口，证明原生模式不依赖它。隔离探针在策略前得到 HTTP 200，策略后超时（HTTP 000）。最终运行配置没有监控 URL、selector 或 singleCluster 声明。

最终产物是 **Sealos 集群镜像**，包含实际运行镜像缓存、安装脚本和部署资源；容器镜像仅为内部组成部分。

## 最终产物

- 源码提交：`e637b97`（功能与安全修复）；文档提交另行保留。
- [最终双架构 CI #46566711665](https://github.com/sealos-apps/storage-autoresize-controller/actions/runs/46566711665)。
- 集群镜像：`ghcr.io/sealos-apps/storage-autoresize-controller/storage-autoresize-controller-cluster:sha-e637b97`。
- 集群多架构摘要：`sha256:0c1b6927363c17871419b1981ee6aff18fc327528f65639fd9368690755e2f0a`。
- 运行镜像：`ghcr.io/sealos-apps/storage-autoresize-controller/storage-autoresize-controller:sha-e637b97`。
- 运行多架构摘要：`sha256:183805af73f09cf8fa47811f95659a7752441a94f1d5be4ae955a4155a3b8896`。

| 实际归档检查 | amd64 | arm64 |
| --- | --- | --- |
| 归档 SHA256 | `9771198d3f9dbec607595cfbdb5503ea4fc4fa681d2b46994d00f9b9e01bd53d` | `e9dc2cfad69f3698f230071bbc26cb3ec222ae338dc9867e323b72c4ee5bd476` |
| 缓存运行 manifest | `sha256:49a12203c9413b7028c46e0b943a3e189ecfb9ea91708a27e4d6d19963bd096d` | `sha256:2a1452601b7ed84b2b43daa6c0b6c0a4620c201a81dbbbb574103296392864c5` |
| ELF e_machine | 62 | 183 |
| 运行镜像缓存层 | 13，逐 blob 校验 | 13，逐 blob 校验 |
| 二进制构建信息 | Go 1.27.4 / x/net 0.62.0 | Go 1.27.4 / x/net 0.62.0 |
| 实际二进制 govulncheck | No vulnerabilities found | No vulnerabilities found |

同时检查归档 md5、安装入口、部署 image 与缓存引用一致、manifest/config/layer SHA256、OS/架构与实际 ELF。未把标签存在或 CI 绿色等同于缓存正确。OSS 未配置，上传明确跳过；不宣称已上传 OSS。Actions 归档保留 1 天，持久安装引用使用 GHCR 镜像。

中间产物 `sha-15ce080` 完成主体功能验收，但二进制扫描发现 x/net HTML 符号告警，随后升级并重建为上述最终产物，不将中间产物作为交付。

## 本地质量与边界

最终 `go test -json -count=1 ./...`：110 个通过用例（含子用例，47 个顶层测试）；另有 8 个 Python 部署/所有权/归档检查通过。显式集群 integration 4/4 通过。两个显式环境变量控制的真实集群用例单独执行；普通本地运行跳过它们，不将跳过当作集群通过。

| 领域 | 覆盖内容 | 结果 |
| --- | --- | --- |
| 配置 | 原生默认、旧 URL 模式保留、显式切换、未知数据源/字段、混用配置、namespace/leader、正时长、零时长单独验证 | 通过 |
| 身份 | 当前 PVC/PV ClaimRef UID、Pod UID/卷名/PVCRef、旧或同秒 Pod、重建 PV、采集中新增消费者、跨 namespace 同名、完整挂载集合二次检查 | 通过 |
| 原生统计 | 缺失/重复、负数/小数/溢出、零容量、available 超容量、inode 超界、过期/未来/创建前、来源冲突、采集结束时重新验证时效 | 通过 |
| 缓存 | TTL 共享、失败不复用过期数据、Node 无关状态变化不破坏共享、按节点身份/端点替换、64 节点与 32MiB 上限 | 通过代码与回归检查；非大规模实盘性能承诺 |
| Prometheus | 原始 timestamp、完整标签配对、缺失 inode 开关、多来源冲突、固定阈值 OR、重复值序列、NaN/Inf、500/坏 JSON/partial | 通过 |
| 传输 | 自定义 CA、默认不信任错误证书、必须提供有效根、DNS/IP SAN、过期/错误 SAN/错误根、零重定向命中、超时/取消、16MiB 响应限制、HTTP 403 | 通过 |
| 凭据 | HTTPS bearer、mounted token 读取/轮换、空/缺失/换行 token、坏或缺失 CA、禁止重定向 | 通过；原生 token 轮换使用 client-go 机制 |
| 数值策略 | 0/负数/分数字节、int64 边界、极端指数、百分比 0/1/100/101、严格小于阈值、Gi 取整/封顶、平台上限、降低上限不缩容 | 通过 |
| 原生状态 | Pending/Lost/Block/删除中、无 SC/SC 不扩容/禁用、无 limit、request/capacity 异步、allocated/legacy resizeStatus、ResizeError True/Unknown/False | 通过 |
| 操作记录 | UID 不匹配、坏/复制记录、手工扩容、丢响应、RV 冲突、完成写失败、冷却持久化、CSI 取整、数据源变更不得抹去未完成增长 | 通过 |
| 配额 | 总量与 SC 专属 key、多个独立 quota、spec/status 未同步的独立充分余额用例、usage 缺失、scope 不支持、完整步长不足、不合并额度、无 quota | 通过 |
| 部署 | 默认/受限 RBAC、CA mount 移除、外部 CA 不纳入卸载、归档引用一致、所有权保护 | 通过 |

执行命令与日志：

```sh
go mod tidy
make verify
go test -race -count=1 ./...
make deploy-verify
shellcheck deploy/entrypoint.sh .github/scripts/install.sh
actionlint
git diff --check
go run golang.org/x/vuln/cmd/govulncheck@latest ./...
go run golang.org/x/vuln/cmd/govulncheck@latest -mode=binary <extracted-controller-binary>
```

测试文件按用户要求只保留本地，未提交 `_test.go`、`.local/` 或其他 test-only 文件。CI 从新 checkout 执行源码/部署/构建检查，不宣称运行了这些未提交的本地用例。

## 指定集群实际验收

下表区分已完成的主体验收与最终安全产物复测。源码行为修复均在 `15ce080`，最终 `e637b97` 仅更新受影响依赖；最终镜像仍须重新经过真实安装与网络/扩容路径。

| 场景 | 观测与判定 | 证据 |
| --- | --- | --- |
| 无监控依赖 | kubelet 模式无 URL；实际 VM8481 从 200 变超时后仍可扩容 | `31-monitoring-isolation.log`、live-results |
| 持续空间增长 | `1Gi → 2Gi → 3Gi → 4Gi`，达到上限后停止，64MiB 随机校验文件不变 | `36-live-monitor.log`，最终产物在 `59-final-artifact-regression.log` 复测 |
| inode 触发 | 空间触发 0%，创建 2000 文件，1Gi → 2Gi 完成并 LimitReached | live-results |
| 同名不同 namespace | 两个 `same` PVC 独立完成；状态与 UID 不串用 | live-results |
| 真实配额并发 | 两个 1Gi PVC、3Gi 总量/SC quota，只一个到 2Gi，另一保持 1Gi/QuotaBlocked | live-results |
| 配额检查后被抢占 | 本地集群适配器在真实 quota List 后由外部客户端创建 1Gi PVC；API admission 返回 Forbidden；原申请不变 | `24-live-faults-final.log` |
| 已提交写的响应丢失 | 真实 API 已写入 2Gi，模拟丢响应；新读重试不再叠加 | `30-live-lost-final.log` |
| 完成记录写失败 | 真实 CSI/FS 完成后拒绝一次完成写；保留 pending，重试成功后才冷却 | `30-live-lost-final.log` |
| API 不可用 | 定向适配器模拟初始读取超时，真实 PVC 不变；未中断共享 API Server | `24-live-faults-final.log` |
| leader 故障 | 分别在 2Gi 与 3Gi 未完成阶段删除 leader Pod，Lease 转移，目标和 pending 时间不叠加 | `36-live-monitor.log`、`37-leader-restart.log` |
| 缺失挂载统计 | Bound PVC 删除消费者后 WaitingForMetrics，容量不变 | `missing` fixture / live-results |
| kubelet RBAC 拒绝 | 移除 nodes/stats、提高上限仍停在 2Gi；恢复权限后正常 | `40-auth-CA-recovery.log` / live-results |
| CA 移除/恢复 | 移除自定义 CA 后生成路径和 mount 同时移除，2 副本健康但拒绝不受信统计；恢复后 LimitReached | `42-CA-recovery-final.log` |
| 数据源切换 | pending 请求切到 Prometheus，保留 RequestedAt，确认增长后完成，再恢复原生并阻断 VM | `51-provider-switch-json.log`；最终产物 `59-final-artifact-regression.log` |
| 权限边界 | stats GET 允许；nodes/proxy、Secrets GET、PVC DELETE、范围外 PVC PATCH/Pod LIST 拒绝 | live-results |
| 安装冲突 | 外来资源不收养；正确 CSV 编码的 watch scope 变化拒绝，须卸载重装 | remote preflight logs |
| 卸载 UID 保护 | 替换 Service UID 后拒绝卸载；真实旧 UID DELETE precondition 返回冲突，新对象保留 | `46-lifecycle-final.log` |
| 篡改 inventory | 注入外来 ClusterRole，整个删除前检查拒绝，Deployment/外来对象保留 | `46-lifecycle-final.log` |
| 全集群/受限模式 | 全模式在原范围外、无 quota 的 namespace 完成扩容；恢复受限后提高范围外上限不扩容 | `53-lifecycle-restored.log`，最终产物复测 |
| 卸载/重装保留 | PVC UID、数据、SC/Quota、配置与用户 CA 保留；controller 资源按 inventory 删除/重建 | `53-lifecycle-restored.log`，最终产物复测 |
| 同名新 UID 重建 | 最终原生模式下复制旧 state/ack，建立新 PVC/PV/Pod 身份基线后 1Gi → 2Gi 完成 | `59-final-artifact-regression.log`，通过 |
| 混合控制面负载 | 100 个 1Mi Pending PVC、WFFC 无实际卷；同时完成真实连续扩容；100 个 fixture 全部清理 | `59-final-artifact-regression.log`，通过；不是 100 活跃卷压测 |

真实 API 故障用例使用相同 reconciler/native provider、实际 API 与 CSI，并仅在客户端边界定向注入故障。它们不是关停共享 API Server/CSI 或整节点断电测试。

安装、升级、卸载均使用下载并校验后的 Sealos 集群镜像；没有以直接应用 YAML 或只替换容器作为最终验收。

## 数据与留痕

- 既有 `storage-autoresize-e2e/data` 的 `/data/payload` SHA256：`db4b4b02cc64599be96dbb63c6cd8b60ae6f2549e4078e028e08ce8f6e4695df`。
- 主体验收 `cycles` 的不可变文件 SHA256：`f2106c8bcdac27bd3ca2965556ec93cad1e73041ec00653075896a1efd7b81b4`。
- 最终 `cycles-final` 不可变文件 SHA256：`c54947f4aeb4ccd6933d8fd9c5c02b3b9783fcc4551ccfc184869884f2cbbc1a`；请求序列 `1Gi → 2Gi → 3Gi → 4Gi`。
- 最终持续写入 PVC UID：`840bbbd3-aa08-43b9-a03c-d62b3b579931`；写入期间 Pod UID：`ad5c2388-ce74-4913-b093-3626a7df5fbe`，跨 controller 卸载/重装保持相同。
- 同名重建 PVC UID：`f21d90df-bc46-40d9-b0f7-113fca3f9680` → `80d5392a-e22e-44ab-9606-3c73d064bc36`；复制的旧 state/ack 没有绕过新身份与冷却。
- 写入器每 2 秒追加 32MiB，设置 128MiB 余量停写阈值，另有 64MiB 随机不可变文件用于 SHA256 校验；不把它当作无界写满吞吐或无磁盘耗尽保证。
- 混合负载时观测两副本 RSS 约 40MiB / 29MiB，restartCount 均 0；记录中的 0.14 秒是批量 apply 返回后的观测时间，不是端到端性能指标。
- 最终运行 namespace：`storage-autoresize-system`；Deployment：`storage-autoresize-controller`。
- 本地原始记录：ignored `.local/native/`；关键检查逐条写入 `live-results.jsonl`，包含 UTC 时间与结果。
- 集群主机记录：`/root/storage-autoresize-acceptance/native/`，保留实际 cluster-image 安装/升级/卸载日志、归档及配置；不含连接密码。
- 交付文档不包含 kubeconfig、bearer、SSH/Cloud 密码；提交前显式检查 staged paths/diff。

最终两副本实际 imageID 均来自 Sealos 镜像缓存，摘要为 `sha256:49a12203c9413b7028c46e0b943a3e189ecfb9ea91708a27e4d6d19963bd096d`。最终配置只管理 `storage-autoresize-e2e`、`storage-autoresize-native`、`storage-autoresize-native-peer`、`storage-autoresize-native-quota`；全 namespace 模式已另行验收。

| 最终 Pod | 节点 | 状态 |
| --- | --- | --- |
| `storage-autoresize-controller-57db8bb88-hlhzf` | `duxintian-np-cluster-node-002` | Ready，0 restart |
| `storage-autoresize-controller-57db8bb88-swftg` | `duxintian-np-cluster-node-001` | Ready，0 restart |

原始证据包：`native-e637b97-evidence.tar.gz`，包含 28 份日志/快照及逐文件 SHA256，保存在本地 ignored 目录和上述集群主机记录目录。证据包 SHA256：`564918efe8d93dbc2fe1c6bed6596a9548b037dda973ebf8428f79c3ea35e5ea`。安装归档另有独立校验，不混入证据包。

最终产物再次执行了原生/Prometheus pending 切换、监控隔离连续 4 轮容量观测、写入中卸载重装、global/scoped 模式、同名新 UID、100 Pending 负载与清理。所有 required final-artifact 检查通过；测试过程中修正的命令/测试驱动失败没有被当作通过，保留旧日志及重跑结果。

## 审阅后修复与实施取舍

独立审阅发现 7 项问题，均先复现 RED，再修复并跑全套及 race GREEN：未完成记录在切换来源时丢失、采集期间新增消费者、旧 Pod 对应重建 PV、开始时刻判断过期、Node 状态变动积累缓存、移除 CA 留下文件路径、无根配置回退系统信任。没有遗留 minor 项。

实施取舍：

1. 使用直接 kubelet TLS + nodes/stats GET，校验 NodeName 或 Node API 所选 IP SAN，避免 nodes/proxy 权限；代价是独立 kubelet 根需要用户提供 CA ConfigMap。
2. PVC/PV/Pod 无可信挂载身份时保守拒绝。Pod 创建必须晚于 PVC、Pod startTime 必须晚于 PV；秒精度相等也拒绝。代价是正常同秒创建也可能需用户稍后重建消费者；controller 永不代替用户重启 Pod。
3. 保留测量原始时间并在采集结束重新验证，来源变化先完成已有增长。CSI 内部是否缓存旧数据无法独立证明，不制造虚假的更强保证。
4. 遵循用户已授权的独立实现与验收流程，测试文件本地保留，生产代码/文档小步提交；代价是 GitHub 新 checkout 没有这些本地测试文件；若实现选择与预期不符，需要调整已记录的原生配置取舍。
5. 安全扫描从源码扩展到实际二进制，升级 Go 1.27.4、x/net 0.62.0 及其所需间接依赖；代价是新版编译器 pin 与重建/复测。
6. Sealos 环境参数存在 CSV 与 shell 两层解析；复杂字段使用 JSON，namespace 列表完整引用。代价是安装命令必须按 README 写法，不能丢失 selector 引号。
7. 声明证据范围，硬件/驱动/长稳缺口不当作通过；代价是本记录不承诺未具备环境的组合。

## 明确未覆盖或不作承诺

- 没有物理 ARM64 节点：验证了双架构索引、完整缓存、ELF、构建信息与二进制扫描，未宣称 ARM64 实机通过。
- OpenEBS 在 node001 没有可用配置存储，实际卷位于 node002：controller 跨节点 leader 转移已测，跨节点 CSI 卷迁移未测。
- 未验证其他 Kubernetes 版本、其他 CSI/文件系统、真实多节点 RWX。多来源错误/一致性/竞态做本地验证，不代替真实 RWX 验收。
- 100 Pending PVC 仅为控制面冒烟，不能替代上千活跃卷规模与持续生产压力测试；未宣称 24/72 小时长稳或断电/网络分区已完成。
- 指标源依赖 CSI 提供有效统计与扩容能力；原生模式不让不支持 NodeGetVolumeStats 的驱动自动具备该能力。
- Storage Manager UI、联合安装集成是后续阶段。没有修改原 Storage Manager 工作树。
- 节点统计和 PV 元数据属于集群级只读面，即使 PVC 写入限定 namespace 也存在这一权限范围；不暴露为跨租户用户 API。
- 安装/卸载不是跨 Kubernetes 对象的事务；UID precondition 阻止误删替换对象，但并发外部改动可能使过程需要重试/重装。
