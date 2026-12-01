# Native volume statistics implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Deliver and verify a standalone native-statistics controller as a Sealos cluster image.

**Architecture:** Explicit native kubelet or Prometheus provider implements the existing VolumeReader. Native HTTPS summary data is joined to uncached Pod/PVC/PV/Node identities; existing reconciliation and quota safety remain shared.

**Tech Stack:** Existing Go/client-go/controller-runtime; Python installer; Docker/Sealos; no new runtime dependencies.

**Spec:** docs/superpowers/specs/2026-12-01-native-volume-stats-design.md

## Global Constraints

- No CRDs; annotations use resize.sealos.io. Final delivery is a Sealos cluster image.
- No credentials, kubeconfigs, local artifacts or test files in commits.
- No nodes/proxy, exec, PVC deletion or automatic user-Pod restarts.
- Verify TLS and original measurement times; missing or uncertain data stops expansion.
- Test designated Kubernetes 1.28/OpenEBS cluster; report unsupported hardware/CSI scope honestly.

## Review Focus

- Recreated PVC under surviving Pod: reject ambiguous identity.
- Multiple mounts/nodes and stale failures: missing sources must block, never use a subset.
- Source switch during expansion: native resize fields must prevent duplicate requests.
- Kubelet server certificate/redirect: no insecure transport or credential forwarding.
- Namespace restrictions: Pod access and PVC mutations remain scoped despite cluster stats reads.

### Task 1: Native provider and runtime configuration

**Files:** internal/metrics/native.go; internal/config/config.go; cmd/storage-autoresize-controller/main.go; local-only native/config tests.

**Interfaces:** NativeProvider implements Volume(context.Context,*core.PersistentVolumeClaim,bool)(Volume,error), consumes client.Reader and Summary(context.Context,*core.Node)([]byte,error). KubeletClient provides Summary with rest.Config credentials, CA, timeout and response limits. Config.Source() returns selected mode.

- [ ] Write local TestNativeIdentityAndSamples, TestNativeCacheFailures and TestKubeletTransport; run to observe missing provider RED.
- [ ] Implement exact spec identity checks, integer validation, full source aggregation, bounded per-node cache and verified authenticated transport.
- [ ] Write mode/default/rejection tests RED; implement config and main wiring; run go test ./... and go test -race ./... GREEN.
- [ ] Commit explicit production files with verification trailers, excluding tests.

### Task 2: Installer and documented native mode

**Files:** deploy/render.py; deploy/config.example.json; README.md; AGENTS.md; local-only deployment tests.

**Interfaces:** Native runtime fields from Task 1; kubeletCAConfigMap mounts ca.crt at /etc/kubelet-ca/ca.crt. METRICS_SOURCE and KUBELET_CA_CONFIGMAP environment overrides.

- [ ] Add executable render tests asserting restricted Pods, Node/PV/stats permissions, no proxy, custom CA mount/preservation, no native URL prerequisite; observe RED.
- [ ] Implement native defaults, backwards-compatible URL selection and conditional RBAC; update README with certificate and CSI prerequisites.
- [ ] Run make verify, make deploy-verify, shellcheck, actionlint and git diff --check GREEN; commit explicit production/docs files.

### Task 3: Expanded boundary regression

**Files:** existing local-only *_test.go and .local acceptance harness; production fixes only when failing tests identify defects.

**Interfaces:** Existing policy/quota/state/metrics APIs; NativeProvider from Task 1.

- [ ] Isolate zero-duration and quota synchronization cases; add numeric limits, applicability, timestamp/skew/range/multi-source, state recovery, API faults and TLS/auth negative matrices.
- [ ] Execute full local suites and race checks; for defects use RED-to-GREEN focused tests then rerun suite; record commands/results and commit any minimal fixes.

### Task 4: Cluster-image build, live acceptance and review

**Files:** docs/delivery/2026-12-01-native-acceptance.md; ignored local and remote acceptance logs/fixtures.

**Interfaces:** Exact runtime image cached inside Sealos cluster image; scoped native install config with CA ConfigMap.

- [ ] Build amd64/arm64 runtime and cluster images; validate cache blob digests/ELF and manifest architecture. Preserve GitHub CI behavior.
- [ ] Install/update via cluster image; execute isolated live space/inode/multi-cycle writes, quota contention, leader restart, identity/source changes, failure and scope/ownership/preservation checks; retain timestamps, resource IDs and results.
- [ ] Run final full quality gates, review branch with a fresh reviewer, fix important findings using RED/GREEN; rerun affected live regressions.
- [ ] Record exact image tag/digest, test matrix and genuine remaining limits; commit coherent delivery evidence, leaving a healthy native-mode deployment.
