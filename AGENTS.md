# Storage Autoresize Controller Agent Guide

## Development and delivery

- This is a standalone Go Kubernetes controller. Do not import Storage Manager or
  Encore packages, add CRDs/webhooks, or require a Storage Manager installation.
- User policy lives in `resize.sealos.io/*` annotations. No legacy-prefix fallback.
- Final delivery must be a Sealos cluster image containing the exact runtime
  image cache and installation entrypoint. Containers, charts or YAML alone do
  not satisfy delivery. Exercise actual cluster-image install/update/uninstall.
- Embed the native Helm chart and install through Helm 3/4. Do not restore a
  parallel kubectl-apply resource builder. Keep the Lease outside Helm, migrate
  legacy resources through a working snapshot baseline, and retain protected
  manifests plus UID-precondition cleanup for Sealos uninstall. Normal values
  must never enable internal legacyObjects. Run one installer at a time.
- Test against the designated hosts `192.168.129.31` and `192.168.129.30`. Keep
  credentials and kubeconfigs in ignored local files; never print or commit them.
- Define acceptance checks, run local and real-cluster regression tests, and
  record commands, results, image tags/digests and gaps in `docs/delivery/`.
- Commit small verified milestones locally; push only when explicitly requested.
- Tests are mandatory but all test-file changes remain local. Never stage new or
  modified `*_test.go`, frontend `*.test.*`/`*.spec.*`, or other test-only files.
  Preserve any existing tracked tests. Inspect both staged filenames and diff.
- Stage explicit task files only. Do not commit `.local/`, credentials, generated
  deployment/cache files, debug output, unused code or unrelated changes.

## Safety and architecture

- Native PVC/SC opt-in, positive explicit PVC ceiling and expandable filesystem
  volumes are required. Never shrink/delete/recreate user resources, modify quota
  or restart user Pods from controller code.
- Use integer quantities and independently check every applicable ResourceQuota.
  The API server remains authoritative; prechecks never reserve capacity.
- Fresh uncached reads and optimistic resourceVersion patches protect mutations.
  Persist target and operation record atomically. Never replay a stale target.
- Preserve native legacy/current resize recovery fields; incomplete or failed
  resizing blocks additional requests. Completion requires native and post-request
  filesystem evidence followed by a successfully persisted cooldown timestamp.
- Native mode uses verified kubelet HTTPS with nodes/stats GET, never nodes/proxy.
  Join current Pod/PV/PVC UIDs; require Pod creation strictly after PVC creation.
  Require Pod start strictly after PV creation; compare complete mount sets
  again at collection completion. Retain native measurement times and require
  every active mount source. Never discard known pending growth on source changes.
- In Prometheus mode, pair metrics by full source labels, require valid original scrape timestamps,
  and fail closed on missing/stale/conflicting/malformed observations.
- A scrape timestamp does not identify the CSI measurement. Historical series
  predating PVC creation block auto-resize. Never automatically manufacture the
  administrator's `metrics-identity=<PVC UID>` acknowledgement.
- Prometheus mode requires explicit single-cluster metrics scope or cluster label matching. Verify
  TLS; bearer credentials require HTTPS and come from mounted Secret files.
- Namespace configuration must scope both cache and RBAC. Overlapping independent
  leases are forbidden. Installation owns labelled resources and records their
  UIDs; uninstall uses that inventory and deletion preconditions, not guessed names.
- Bound logs/metrics and annotation state; no secrets in events or telemetry.

## Quality gates

```sh
go mod tidy
make verify
make test-race
make deploy-verify
shellcheck deploy/entrypoint.sh .github/scripts/install.sh
actionlint
git diff --check
make test-integration KUBECONFIG=/absolute/path/to/ignored/config
```

The integration harness is local-only (`.local/integration.py`). Its absence is a
failed prerequisite, not a passing test. Never claim acceptance from builds alone.
