# Standalone controller implementation plan

> Use superpowers:executing-plans; execute the approved design continuously.

**Execution status:** Local implementation and designated amd64 cluster-image acceptance completed. Remote CI multiarch publication and CI amd64 archive installation are now verified; arm64 Kubernetes installation remains unverified. See `docs/delivery/2026-11-30-ci-multiarch.md`.

**Goal:** Deliver an independent annotation-driven PVC controller, installed and verified through a Sealos cluster image in the designated test cluster.
**Architecture:** controller-runtime coordinates native PVCs, StorageClasses and ResourceQuotas. A batch Prometheus client supplies independently paired source measurements; optimistic PVC patches persist recovery state. Deployment and scoped RBAC are rendered into the cluster image.
**Tech Stack:** Go, controller-runtime, Kubernetes client, Prometheus HTTP API, Sealos, Docker buildx.
**Spec:** `docs/superpowers/specs/2026-11-30-standalone-controller-design.md`

## Global Constraints

- `resize.sealos.io/*`, no CRDs, no Storage Manager dependency or UI changes.
- Explicit opt-in on SC and PVC; no shrinking, deleting user resources or modifying quota.
- Quantity/integer capacity arithmetic; 1Gi rounding; complete step quota checks.
- Metrics freshness, source pairing, conservative recovery and durable cooldown.
- Tests and credentials stay local; stage explicit production/documentation files only.
- Final acceptance uses a Sealos cluster image on 192.168.129.31 / 192.168.129.30.
- Current dedicated repository is the isolation boundary; use codex/standalone-controller rather than another worktree.

## Review Focus

- Same-name recreation and stale kubelet stats must never inherit old operation records.
- Response loss and resourceVersion conflicts must not submit a second expansion.
- Every storage quota key and allocated-resource recovery state must be respected.
- Missing inodes, duplicate sources, HTTP errors and malformed values must fail closed.
- Upgrade, namespace scope, leader takeover and uninstall must preserve user data.

### Task 1: Environment and policy/metrics primitives

**Files:** `.go-version`, `go.mod`, `internal/policy/policy.go`, `internal/metrics/client.go`, `LICENSE`, `NOTICE`, `docs/delivery/environment.md`.
**Interfaces:** `policy.Parse(annotations,maxBytes) (Policy,error)`; `Policy.Target(request,capacity) (int64,error)`; `metrics.Client.Snapshot(ctx) (Snapshot,error)`; `Snapshot.Volume(namespace,name,needInodes,createdAt) (Volume,error)`.

- [x] Read-only inventory; record versions, source labels, timestamp behavior, capacity tolerance and observation constraints.
- [x] Local failing policy cases: 10Gi+10%=11Gi, max clamp, quantity overflow, disabled triggers and invalid duration.
- [x] Implement integer policy and run `go test ./internal/policy` → PASS.
- [x] Local failing HTTP metric cases: source timestamp stale, missing inode, source conflict, malformed response and recreation boundary.
- [x] Implement batched values plus timestamp queries with strict finite/range/source/freshness checks; `go test ./internal/metrics` → PASS.
- [x] Explicit staged diff review and coherent local commit, excluding tests.

### Task 2: Quota and durable reconciliation

**Files:** `internal/quota/quota.go`, `internal/controller/controller.go`, `internal/controller/state.go`, `internal/observability/recorder.go`.
**Interfaces:** `quota.Check(quotas,storageClass,delta) error`; `controller.Reconciler.Reconcile(ctx,request) (result,error)` using uncached reader before mutations and optimistic merge patches.

- [x] Local failing quota cases: multiple objects, SC key, unsynced status, scoped quota, exact fit and no quota.
- [x] Implement quota checks; `go test ./internal/quota` → PASS.
- [x] Local failing fake API cases: cold baseline, request, inflight, cooldown, restart, missing/corrupt record, copied UID, manual target change, quota rejection, patch conflict and failed completion write.
- [x] Implement bounded record and reason annotations, fresh prewrite validation, leader-coordinated loop, no PVC status mutation; `go test ./internal/controller` → PASS.
- [x] Commit verified production files only.

### Task 3: Runtime and cluster image

**Files:** `cmd/storage-autoresize-controller/main.go`, `internal/config/config.go`, `Makefile`, `Dockerfile`, `.dockerignore`, `deploy/Kubefile`, `deploy/entrypoint.sh`, `deploy/render.py`, `deploy/config.example.json`, README and operations docs.
**Interfaces:** `make verify`, `make deploy-verify`, `make prepare-cluster-image IMAGE=...`; install/uninstall accept explicit config, preserve installation identity and reject incompatible overlaps.

- [x] Local failing config and render checks for TLS, scoped RBAC, replica/leader identity and runtime image stamping.
- [x] Implement validated runtime config, health/readiness, bounded metrics, read-only root filesystem and two replicas.
- [x] Render native Kubernetes resources inside cluster image; no cloud tools dependency.
- [x] Run `go mod tidy`, `make verify`, `make deploy-verify`, shellcheck, actionlint, `git diff --check` → PASS.
- [x] Build actual runtime and Sealos cluster image; record digests and stage production files explicitly.

### Task 4: Designated cluster acceptance and branch review

**Files:** `docs/delivery/2026-11-30-acceptance.md`, local-only integration scripts under `.local/`.
**Interfaces:** cluster-image install/update/uninstall entrypoint; isolated test namespace and cloned opt-in StorageClass.

- [x] Install the Sealos cluster image without Storage Manager; verify two replicas and least-privilege permissions.
- [x] Real writes trigger expansion; verify filesystem size and content checksum.
- [x] Exercise disabled/invalid policies, byte/inode triggers, limit, full-step quota block, multiple/SC quotas, simultaneous PVCs, missing metrics and manual expansion.
- [x] Verify durable completion, restart/leader failover, same-name replacement, image update and uninstall; no user PVC deletion by uninstall.
- [x] Run complete local checks/race suite; fresh-context whole-branch reviewer checks failure paths and spec.
- [x] Fix important review findings with RED→GREEN local regression tests; record all remaining gaps honestly.
- [x] Commit final verification report with commands, commits, images/digests and results. No claim of full acceptance for skipped required checks.
