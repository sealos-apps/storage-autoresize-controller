# Helm cluster-image implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Make sealos run install and update the standalone controller through Helm while preserving data and ownership safety.

**Architecture:** Native Helm chart owns controller resources. Python only bridges configuration, validates ownership/UIDs, migrates existing installations and coordinates protected deletion. Sealos image embeds chart and exact runtime cache.

**Tech Stack:** Helm 3/4, Go controller unchanged, Bash, Python stdlib, Sealos/buildx.

**Spec:** docs/superpowers/specs/2026-12-01-helm-cluster-image-design.md

## Global Constraints

- Final deliverable is a dual-architecture Sealos cluster image; no Cloud tools.sh dependency.
- No test files, credentials, kubeconfigs, rendered output or raw logs in Git.
- Keep resize.sealos.io annotations, native source, quotas and namespace-scoped permissions.
- Preserve existing names/selectors and the runtime Lease; no user PVC/SC/quota/CA/Secret ownership.
- Sealos uninstall retains UID-precondition protection; no broad take-ownership flag.

## Review Focus

- Legacy migration failure must restore working runtime/config rather than strand invalid Pods.
- Helm uninstall by name must not bypass UID replacement protection.
- Preserved values, source changes and custom CA removal must match effective runtime settings.
- Cache/deployment image mismatch and hidden online chart dependencies must fail verification.
- In-place scope or release-name changes must not leave stale privileges or steal resources.

### Task 1: Chart and offline packaging

**Files:** deploy/charts/storage-autoresize-controller/{Chart.yaml,values.yaml,values.schema.json,templates/*}; deploy/render.py adapter render/prepare; Makefile; local chart tests.
**Interfaces:** render(settings,image, release=APP) returns Helm-rendered JSON resources. Runtime config remains current JSON schema; Namespace and Lease excluded from chart. image.json remains exact cached reference.

- [x] Write local Helm render assertions for all/restricted RBAC, source/CA mounts, protected annotations, stable selector and no owned storage/Lease; observe missing chart RED.
- [x] Implement chart templates/defaults/schema and render/prepare through helm template; remove Python resource builder.
- [x] Run helm lint, chart tests, make verify/deploy-verify GREEN; commit explicit production files only.

### Task 2: Helm lifecycle and migration

**Files:** deploy/render.py orchestration; deploy/entrypoint.sh; local CLI/migration tests.
**Interfaces:** installation preflight consumes rendered resource metadata and preserved ConfigMap inventory. Legacy snapshot chart mode provides exact baseline; Helm status/get values/get manifest identify current release; uninstall invokes protected Helm + UID deletion.

- [x] Add tests for migration ownership/UID checks, baseline-to-upgrade order, unchanged Lease, failure inventory, protected cleanup, values precedence and Helm 3/4 flags; observe RED.
- [x] Implement requested orchestration, environment aliases and optional values files, preserving standalone configuration and external resources.
- [x] Run full local tests/race, shellcheck, deploy checks GREEN; commit coherent installer change.

### Task 3: Sealos/CI and deployment documentation

**Files:** deploy/Kubefile; .github/workflows/images.yml; README.md; AGENTS.md; local packaging tests.
**Interfaces:** built image contains charts, installer and image.json; CI installs Helm before chart preparation. Existing architecture/cache validation remains authoritative.

- [x] Add local package-input checks; update Kubefile/CI with Helm setup and chart lint/template gates.
- [x] Document Helm release/values precedence, migration, protected uninstall and standalone requirements.
- [x] Run actionlint, shellcheck, make verify/deploy-verify and diff checks; commit and build dual-architecture cluster images via existing CI.

### Task 4: Cluster acceptance, fresh review and handoff

**Files:** docs/delivery/2026-12-01-helm-acceptance.md; local-only logs/fixtures.
**Interfaces:** exact cluster image from Task 3, real legacy installation and unchanged application data in designated cluster.

- [x] Verify archive caches/ELF and both binary scans; migrate through sealos run; verify Helm history/ownership and data/Lease identities.
- [x] Exercise upgrade, invalid-config rollback, source/CA/scope changes, protected uninstall/reinstall, foreign/UID guards and no-Prometheus expansion/quota/checksum regression.
- [x] Dispatch fresh whole-branch reviewer; reproduce/fix important findings with RED/GREEN; rerun affected checks.
- [x] Record exact image digests/commands/results/gaps, update PR scope and retain healthy native-mode Helm deployment.
