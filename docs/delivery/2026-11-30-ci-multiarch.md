# CI 双架构 Sealos 集群镜像验收

日期：2026-11-30（Asia/Shanghai）。代码与 CI 修复已推送至 `codex/standalone-controller`，未合并 main。

构建提交：`388c00fff448a6e8183b6e2fbdddfb360f6b5231`。
有效工作流：[images / 46388901733](https://github.com/sealos-apps/storage-autoresize-controller/actions/runs/46388901733)，结果 **success**。
本次实际完成两个架构的运行镜像、集群镜像、manifest 合并、归档上传及内容校验；
CI 产出的 amd64 集群镜像已在指定环境更新并通过回归。

## 镜像地址与索引

```text
ghcr.io/sealos-apps/storage-autoresize-controller/storage-autoresize-controller-cluster:sha-388c00f
```

集群镜像 index digest：`sha256:50cb3f39dfa6be119cb97ca5a27b5f13061733eadb4a059e5582a215bed9069e`。
运行镜像 index digest：`sha256:0334ff0e5a968dbd7eed7b5401a230163020410481d58ea4e2d68a0d35ed52a7`。

两者均实际包含 `linux/amd64` 和 `linux/arm64`。索引中另外的 `unknown/unknown`
记录带有 `attestation-manifest` 标识，是 Buildx 构建证明，不是运行平台。
匿名读取 GHCR manifest 已验证。

## 发现并修复的 CI 缺陷

[首次运行 46386382550](https://github.com/sealos-apps/storage-autoresize-controller/actions/runs/46386382550)
虽然所有 job 为绿色，但集群镜像的全部 filesystem layers 只有 **5996 bytes**，没有运行镜像缓存。
该次 `sha-cb6c028` 集群镜像不作为合格交付物，不应使用。

原因：Sealos 在命令有位置参数 `.` 时优先扫描上下文，忽略同时传入的 `--images`。
JSON 格式的部署资源没有在这条扫描路径中被提取出镜像，空缓存仍返回成功。
测试主机复现了原命令产生 0 个文件，去掉 `.` 后实际产生运行镜像缓存。

修复后的命令只使用显式镜像模式：

```sh
sealos registry save --registry-dir=registry_amd64 --arch=amd64 --images=<runtime-image>
```

新增构建门禁：

- 缓存必须有一个实际 tag，并校验其 manifest/config/layer 的 SHA256 和可读性。
- 缓存 runtime 的 OS/architecture 必须匹配当前 matrix，两个架构均实际校验了 13 层。
- 运行镜像及集群镜像的合并索引都必须包含 amd64、arm64。
- 归档改用 GitHub 官方 artifact 上传/下载，已用 `gh run download` 下载两份归档。

本地负向验证确认空缓存和单架构索引被拒绝；实际 amd64/arm64 缓存以及双架构索引通过。
`actionlint`、`make deploy-verify` 和 5 项本地部署断言通过。测试脚本留在 `.local/ci/`，没有提交。

## 两份归档的实物检查

以下均为本次 CI 下载的归档，原始 MD5 文件校验通过，同时计算 SHA256：

| 架构 | 集群镜像 metadata | 内部 runtime metadata | Controller ELF machine |
| --- | --- | --- | --- |
| amd64 | linux/amd64 | linux/amd64 | 62（x86-64） |
| arm64 | linux/arm64 | linux/arm64 | 183（AArch64） |

amd64：`storage-autoresize-controller-cluster-sha-388c00f-amd64.tar.gz`

```text
SHA256 f39b575210a093b59894a15423a0f449e7fc69a403f6a4cca8a54ecb8b804e02
Runtime manifest sha256:271c3638ee8c60e68c59977285de4c530af62b98e93e7e014fbe9b7641f74e82
```

arm64：`storage-autoresize-controller-cluster-sha-388c00f-arm64.tar.gz`

```text
SHA256 40572bc24df0c46fd63ba1bd8bdf755b844ffd2eb0dca889001dea6fd0e4c9e0
Runtime manifest sha256:3028c6430376c03a4eb2a4fe89d1e05254b70dad3eee8309d29be2ef482328f1
```

检查确认两份文件均包含 `entrypoint.sh`、`render.py`、实际 Deployment、安装镜像引用和 registry
缓存；Deployment 的 image 与 image.json 一致，所有 registry blobs 的摘要正确。
进一步打开缓存 runtime 的层，读取 `/controller` 的 ELF 头，确认不是只有架构标签不同。
原始归档和校验结果保留在本地 `.local/ci/fixed-artifacts/` 与 `.local/ci/*validation.json`。
GitHub Actions 归档按当前约定保留 1 天；镜像以 GHCR tag/digest 标识。

## 指定集群更新

环境仍为 `192.168.129.31`、`192.168.129.30`，Kubernetes 1.28.15 / OpenEBS LVM 1.4.0。

将 CI 的 amd64 原始 Docker 归档上传测试主机后执行 `sealos load`，仅为保持原验收 app 的
更新身份增加本地 alias，再从该集群镜像执行安装入口；没有改变镜像内容：

```sh
sealos load -i storage-autoresize-controller-cluster-sha-388c00f-amd64.tar.gz
sealos tag ghcr.io/sealos-apps/storage-autoresize-controller/storage-autoresize-controller-cluster:sha-388c00f-amd64 storage-autoresize-controller-cluster:ci-sha-388c00f
sealos run storage-autoresize-controller-cluster:ci-sha-388c00f --force --env ACTION=install --env CONTROLLER_CONFIG=/path/to/local/config.json
```

结果：安装成功，namespace `storage-autoresize-system` 的 Deployment 实际运行
`ghcr.io/sealos-apps/storage-autoresize-controller/storage-autoresize-controller:sha-388c00f`。
两副本分别位于两个节点，均 Running / Ready，重启次数 0。原五个验收 PVC 的申请容量和状态保持稳定。

显式 kubeconfig 的 4 项只读集成回归全部通过；900MiB 随机文件校验值仍为：

```text
db4b4b02cc64599be96dbb63c6cd8b60ae6f2549e4078e028e08ce8f6e4695df
```

主机保留 `ci-load-388c00f.log`、`ci-install-388c00f.log`；本地保留完整 CI 日志、
元数据、归档检查和 `.local/ci/ci-live-388c00f.log`。

## 剩余边界

- 合格交付产物使用 `sha-388c00f`；没有创建发行标签、更新 latest 或合并 main。
- 真实环境只有 amd64；arm64 完成 CI 构建、归档/缓存/ELF 检查，尚无 arm64 Kubernetes 节点验收。
- OSS 未配置，上传步骤明确跳过；GHCR 和 GitHub artifacts 已验证。
- 首次功能验收中的指标身份与其他 CSI 支持边界仍适用，见原验收报告。
