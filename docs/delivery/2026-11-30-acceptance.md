# 独立 Controller 开发与验收记录

日期：2026-11-30（Asia/Shanghai）。代码提交：`4f95a67`；分支：`codex/standalone-controller`。

独立 Controller 已实现，并通过指定集群的功能验收。交付物为实际包含运行镜像缓存、
安装入口和部署资源的 Sealos 集群镜像。本报告记录首次本地验收快照，当时尚未推送或运行完整 CI。
后续代码提交、CI 缺陷修复、双架构发布及 CI 产物部署结果见
[CI 双架构补充验收](2026-11-30-ci-multiarch.md)。

## 环境与安装范围

- 指定节点：`192.168.129.31`、`192.168.129.30`，均为 amd64。
- Kubernetes `1.28.15`，OpenEBS LVM `1.4.0`，csi-resizer `1.8.0`。
- VictoriaMetrics `1.124.0`，Sealos `5.1.2-rc6`。
- 安装 namespace：`storage-autoresize-system`；两副本，分布在两个节点，共享 Lease。
- 本次只管理 `storage-autoresize-e2e`，使用同名专用 StorageClass 与原生 ResourceQuota。
- 验收周期 `10s`、冷却 `10s`、新 PVC 观察窗口 `1m`；正式默认值分别为 `1m`、`5m`、`5m`。
- Controller 未安装或调用 Storage Manager；原 Storage Manager 仓库没有本次工作树修改。
- 测试策略、配额、Pod 均放在独立验收范围内；未修改已有租户配额或默认 StorageClass。

## 首次本地验收交付物

以下为本地构建快照；最新 CI 发布产物见上方补充验收记录。

集群镜像：`localhost/storage-autoresize-controller-cluster:validated-r4-20261130`。

运行镜像：`docker.io/library/storage-autoresize-controller:validated-r4-20261130`。
此运行镜像引用由集群镜像内的缓存提供，不代表已推送到 Docker Hub。

OCI 归档：

```text
storage-autoresize-controller-cluster-validated-r4-20261130.tar
SHA256: 628d3f2341a63732da3063524ac6646db34d4903f700a74d443e17813c03b772
OCI manifest: sha256:5c2de7c30210f15991d358ee2a1c655aad9c639b627a95c50e29cc0f3df5f7a9
```

本地文件：`.local/artifacts/storage-autoresize-controller-cluster-validated-r4-20261130.tar`。
测试主机文件：`/root/storage-autoresize-acceptance/` 下同名归档。
已验证归档、manifest 和 layer 的 SHA256；确认含安装脚本、实际 Deployment、运行镜像缓存，
且安装引用与缓存引用相同，没有打包 kubeconfig 或本地验收配置。实际执行过 `sealos load`。

安装示例（使用目标集群自己的指标地址）：

```sh
sealos load -i storage-autoresize-controller-cluster-validated-r4-20261130.tar
sealos run storage-autoresize-controller-cluster:validated-r4-20261130 \
  --env METRICS_URL=http://prometheus.monitoring.svc:9090 \
  --env METRICS_SINGLE_CLUSTER=true
```

已有安装重复执行同一标签时，Sealos 会询问覆盖；本次自动验收在明确的专用安装上使用
`--force`，安装入口仍执行资源归属与作用域检查。自定义 namespace、监控认证和升级说明见 README。

## 本地质量与故障注入

以下命令均已通过；故意先运行失败的回归用例用于证明缺陷，随后修复并运行完整绿色套件。

```sh
go mod tidy
make verify
make deploy-verify
go test -race -count=1 ./...
shellcheck deploy/entrypoint.sh .github/scripts/install.sh
actionlint
python3 .local/test_deploy.py
python3 .local/test_ownership.py
python3 .local/test_packaging.py
make test-integration KUBECONFIG=/absolute/path/to/ignored/kubeconfig
git diff --check
```

本地 Go 覆盖策略参数/整数容量、百分比和固定阈值、上限/溢出、配额多对象与 SC 键、
配额未同步/未知用量/不支持的 scope、指标时间/来源/缺失 inode/错误响应/完整来源容量冲突、
历史序列断点、冷启动/重启/冷却、人工目标变化、复制 UID、allocated/legacy resizeStatus、
原生 resize 条件 True/Unknown/False，以及冲突、响应丢失、配额读取失败、完成写入失败、
quota admission 与 RBAC 拒绝区分。TLS 测试验证不信任自签名证书、挂载 CA、Bearer 与凭据轮换。

部署断言 5 项通过；最终显式 kubeconfig 的只读集成断言 4 项通过。
Linux amd64 运行镜像和集群镜像完成实际构建；Linux arm64 运行镜像构建及 `--help` 启动通过。
所有测试文件、凭据和验收脚本仅留在忽略目录/本地测试文件中，没有提交测试文件。

## 真实集群流程

| 场景 | 实际结果 |
| --- | --- |
| Sealos 集群镜像安装/更新 | 两副本正常运行；配置更新触发滚动更新，无 Cloud tools/Helm 依赖 |
| 空间不足与内容完整性 | 写入 900MiB 随机文件，PVC 1Gi → 2Gi；文件系统增长，SHA256 始终一致 |
| inode 独立触发 | 空间阈值关闭，创建 1000 个小文件，inode 阈值触发 1Gi → 2Gi |
| SC 关闭/PVC 移除上限 | 在强制触发阈值下仍保持 2Gi；恢复正常策略后继续受控运行 |
| SC 配额与总配额 | 两种限制分别触发 QuotaBlocked；没有缩小步长耗尽余额 |
| 同时满足条件/额度竞争 | 仅剩 1Gi 时两个候选只成功一个；总申请未突破 9Gi，另一个被阻止；实际资源版本冲突恢复 |
| 上限截断及 CSI 取整 | request 截断为 1500Mi，CSI/native/filesystem 为 2Gi；确认完成并 LimitReached，request 没有被改为 2Gi |
| 人工扩容/未挂载 | request 为 2Gi、capacity 为 1Gi、FileSystemResizePending 时不追加；恢复挂载后完成 |
| 硬终止 leader | Lease holder 切换；人工进行中的请求仍为 2Gi，没有重复追加 |
| 指标服务断连 | 通过集群镜像更新不可达指标地址；五个 PVC 均 WaitingForMetrics，所有 requests 不变；恢复配置后恢复 |
| 同名 PVC 重建/复制旧记录 | 新 UID 的 1Gi PVC 超过观察窗口仍因历史序列阻塞；旧 UID 的确认无效 |
| 当前 UID 人工确认 | 核对新卷文件系统和指标一致后设置当前 UID；重新建立基线，再申请一次 2Gi，最终 LimitReached |
| 不兼容重复安装 | 不同 Lease 的重叠部署被安装前检查拒绝，原控制器继续运行 |
| 权限边界 | 无权删除 PVC；无权 patch 验收 namespace 之外的 PVC |
| 卸载/重装 | 通过集群镜像入口卸载、重装；PVC、配额、SC、配置和文件数据保留 |
| 最终归档 | 最终镜像安装、导出、重新加载以及归档内容/哈希校验通过 |

随机文件 SHA256：

```text
db4b4b02cc64599be96dbb63c6cd8b60ae6f2549e4078e028e08ce8f6e4695df
```

最终保留的验收资源便于复核：

| PVC | request | native capacity | 状态 |
| --- | --- | --- | --- |
| data | 2Gi | 2Gi | Ready |
| inodes | 2Gi | 2Gi | LimitReached |
| quota | 2Gi | 2Gi | Ready |
| race-a | 1500Mi | 2Gi | LimitReached |
| race-b | 2Gi | 2Gi | LimitReached |

未删除这些隔离的验收卷或测试 namespace。最终两个 Controller Pod 均 Running、Ready，分别位于两个节点。

## 审查及交付取舍

独立审查发现的身份、作用域、卸载归属、原生恢复、异常指标、HTTP Bearer、NotFound 重排队和
故障覆盖问题已修复并通过本地回归。现场进一步修复了 Sealos 扫描目录、CSI 取整、历史序列空洞
和原生 Resizing 字面值匹配；新增回归均在本地保留。

- 使用新独立仓库加 `codex/` 分支作为隔离边界，没有再创建 worktree。
  若边界判断错误可能干扰其他修改；实际原仓库工作树保持不变。
- 按提交约定不擅自 push；使用同一 Dockerfile/Kubefile 在本地及指定 Linux 主机构建、验收。
  代价是远程 CI 发布与 CI 双架构集群镜像链路仍需推送后独立验收。
- 将 quota admission 状态反馈问题从 Minor 提高到 Important 并修复，避免运维看见旧状态。
  代价是多一处小改动；额度最终仍由 API admission 裁决。

## 验证边界与后续发布门槛

- 首次本地验收时未 push 或发布 GHCR；后续已推送并验证 GHCR/CI，结果见补充记录。OSS 与 main 合并仍未执行。
- 真实集群只有 amd64；arm64 只有运行镜像构建/启动检查，没有 arm64 节点或集群镜像安装验收。
- 支持声明限于本次 Kubernetes/CSI 组合；其他 CSI 的取整、文件系统开销及刷新行为需要验收。
- 标准 kubelet 指标没有 PVC UID 和 CSI 底层统计生成时间。24h 历史检查依赖监控保留数据；
  无历史结果不是密码学意义的身份凭证。持续重导出旧 CSI 统计等来源问题仍需要可信监控与管理员核对。
  已知同名历史数据不会被有限等待窗口自动放行，Controller 不自动生成管理员的 UID 确认。
- TLS/挂载认证和恢复字段异常经过本地测试；本次实际监控为集群内 HTTP，未做真实监控认证集成。
  未通过破坏共享 CSI 服务来制造不可恢复故障；真实进行中保护由未挂载扩容验证，其他错误由本地注入覆盖。
- Storage Manager UI、联合安装及其授权流程仍是后续阶段。
