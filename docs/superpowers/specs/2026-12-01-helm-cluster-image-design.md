# Helm deployment inside the Sealos cluster image

The user explicitly requests changing the current component to Helm deployment, following Storage Manager. Continue the current isolated feature branch/PR; do not modify Storage Manager. The deliverable remains a dual-architecture Sealos cluster image with the exact runtime cache.

## Approach

Package a native Helm v2 application chart under deploy/charts/storage-autoresize-controller and invoke helm upgrade --install from the cluster-image entrypoint. Keep the existing standalone Go controller unchanged. Copy Storage Manager's chart/values/release structure, but do not require Cloud tools.sh, account services, domains or app-value directories to exist. Support the actual environments: Helm 3.16.2 in the test cluster and Helm 4.3.1 locally. Use --atomic for Helm 3 and --rollback-on-failure for Helm 4, with readiness waiting and bounded timeout.

The chart is the sole resource renderer. Templates emit Kubernetes JSON documents (valid YAML); this permits stdlib-only Python to inspect the same Helm-rendered resources without a second resource builder or a PyYAML host dependency. Python remains a thin configuration/migration/ownership guard, not an alternative apply installer. No kubectl apply installation path remains. Default release name is storage-autoresize-controller, default namespace storage-autoresize-system. Resource names/selector app+installation hash remain unchanged to allow in-place migration.

Values expose image, replicaCount, imagePullPolicy, resources, and controller configuration. Sealos always pins image to packaged image.json, preventing the installed default from diverging from its runtime cache. Precedence: chart defaults, preserved effective runtime configuration plus prior Helm presentation values, optional sorted app *-values.yaml files / explicit HELM_VALUES_FILE, CONTROLLER_CONFIG JSON, explicit legacy environment overrides, packaged image/protection override. Provider-specific inactive fields are omitted from effective config/mounts on explicit source selection. Source fallback semantics remain URL-based when source is empty. No arbitrary HELM_OPTS or take-ownership bypass.

## Safe migration and lifecycle

Reject foreign owner labels, foreign Helm release annotations, changed inventory UIDs, overlapping independent leases and in-place watch-scope changes before adoption. Migrate only resources recorded by the current installation plus its ConfigMap. Add Helm ownership metadata with UID/resourceVersion optimistic checks. Do not take ownership of PVCs, SCs, ResourceQuotas, Namespace, user CA ConfigMaps or Secrets.

Legacy migration first installs a Helm baseline from sanitized exact snapshots of the current controller resources (no Namespace/Lease), preserving deployment spec, runtime image and configuration bytes. Then a normal Helm upgrade applies requested chart values/current packaged image. A failing requested upgrade can roll back to the working baseline. Snapshot mode is an internal one-operation chart value, cleared for normal operations. Capture inventory even after a Helm failure when owned objects remain, without replacing the original error.

The leader Lease stays runtime-owned/outside Helm templates so adoption/rollback never resets holderIdentity or lease spec. The installer labels and records its UID after controller readiness; existing leases must pass ownership checks. Runtime Lease CRUD permissions remain namespaced.

For Sealos-managed releases, managed chart resources carry helm.sh/resource-policy=keep. This is required because plain Helm deletion uses names rather than the existing UID-precondition contract. ACTION=uninstall verifies every recorded owner/UID and the protected release manifest, runs helm uninstall --keep-history (preserving chart resources), then deletes recorded controller resources using UID preconditions and waits for original objects to disappear. Configuration, namespace and all user storage/credentials remain. A raw helm uninstall on this protected release removes Helm release state but intentionally leaves resources; documented Sealos ACTION=uninstall performs complete guarded cleanup. Direct chart installs may use standard Helm cleanup, while Sealos forces protection. Do not silently weaken UID safeguards to imitate generic Helm uninstall.

## Acceptance

Local tests: Helm lint/template on both versions as available, native/Prometheus/all/restricted resources, image binding, values/env precedence, CA removal, release metadata, missing tools, foreign objects, UID replacement, migration snapshot/no lease spec, protected uninstall and failed-upgrade command flags. Tests stay ignored/local-only. Full Go/race and current packaging/static gates remain mandatory.

Real designated cluster: migrate existing native installation via the built Sealos image, verify helm list/status/history and unchanged PVC/data/Lease UID; regular Helm upgrade and deliberate bad-config atomic rollback; both namespace scopes and providers; uninstall/reinstall preserves data/CA/config; owner/UID/inventory failures block deletion. Final image must drive actual no-Prometheus expansion with monitoring egress blocked, continuous writes/cooldown/ceiling, quota boundaries, readiness and checksum checks. Verify both cache architectures and binary metadata/scans; do not claim physical ARM64, other CSI, or long soak.

This follows the user's chosen Helm approach. Builder calls (JSON chart output, migration baseline, protected Sealos uninstall) preserve existing standalone and UID safety contracts; the user is informed of the lifecycle tradeoff rather than asked to re-authorize the requested work.
