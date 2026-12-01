#!/usr/bin/env python3
"""Inspect the packaged Helm chart and guard its Sealos installation lifecycle."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
from contextlib import contextmanager

APP = "storage-autoresize-controller"
DEFAULTS = {
    "singleCluster": False, "metricsURL": "", "metricsSelector": "",
    "interval": "1m", "maxMetricAge": "2m", "maxSampleSkew": "30s",
    "httpTimeout": "5s", "identityWindow": "5m", "namespaces": [],
    "leaderNamespace": "storage-autoresize-system", "leaderID": APP,
}

def kubectl(*args, data=None):
    result = subprocess.run(["kubectl", *args], input=data, text=True, capture_output=True)
    if result.returncode:
        # Do not print resource bodies (they may contain configuration).
        raise RuntimeError("kubectl operation failed: " + " ".join(args[:2]) + ": " + result.stderr[:600])
    return result.stdout

def metadata(name, namespace=None, owner=None):
    obj = {"name": name, "labels": {"app.kubernetes.io/name": APP}}
    if owner:
        obj["labels"]["resize.sealos.io/installation"] = owner
    if namespace:
        obj["namespace"] = namespace
    return obj

def source(c):
    return c.get("metricsSource") or ("prometheus" if c.get("metricsURL") else "kubelet")

def merge_settings(c, updates):
    # An explicit source switch discards settings belonging to the old source.
    if updates.get("metricsSource") and updates["metricsSource"] != source(c):
        keys = ("metricsURL", "metricsSelector", "metricsCAFile", "metricsTokenFile", "metricsSecret", "singleCluster") if updates["metricsSource"] == "kubelet" else ("kubeletCAFile", "kubeletCAConfigMap")
        for key in keys:
            c.pop(key, None)
    c.update(updates)

def recorded_settings(existing):
    c = json.loads(existing["data"]["config.json"])
    a = existing["metadata"].get("annotations", {})
    c["metricsSecret"] = a.get("resize.sealos.io/metrics-secret", "")
    c["kubeletCAConfigMap"] = a.get("resize.sealos.io/kubelet-ca-configmap", "")
    if c["kubeletCAConfigMap"] and c.get("kubeletCAFile") == "/etc/kubelet-ca/ca.crt":
        c.pop("kubeletCAFile")
    return c

def parse_manifest(raw):
    # Our chart emits one JSON object per document; JSON is a YAML subset.
    # Refuse unknown output rather than silently omit a resource from preflight.
    objects = []
    for line in raw.splitlines():
        if not line.strip() or line.startswith(("#", "---")):
            continue
        obj = json.loads(line)
        if not isinstance(obj, dict) or "kind" not in obj:
            raise ValueError("invalid chart resource")
        objects.append(obj)
    return objects


def helm(*args):
    result = subprocess.run(["helm", *args], text=True, capture_output=True)
    if result.returncode:
        raise RuntimeError("helm operation failed: " + " ".join(args[:2]) + ": " + result.stderr[:600])
    return result.stdout


@contextmanager
def values_args(values, files=(), overrides=None):
    with tempfile.TemporaryDirectory() as directory:
        path = Path(directory) / "base.json"
        path.write_text(json.dumps(values))
        args = ["-f", str(path)]
        for name in files:
            if not Path(name).is_file():
                raise ValueError("Helm values file is missing")
            args.extend(["-f", str(name)])
        if overrides is not None:
            path = Path(directory) / "overrides.json"
            path.write_text(json.dumps(overrides))
            args.extend(["-f", str(path)])
        yield args


def template(values, namespace, release=APP, files=(), overrides=None):
    with values_args(values, files, overrides) as args:
        return parse_manifest(helm("template", release, str(Path(__file__).resolve().parent / "charts" / APP), "--namespace", namespace, *args))


def render(settings, image, release=APP):
    return template({"controller": settings, "image": image, "protectedResources": True}, settings.get("leaderNamespace") or DEFAULTS["leaderNamespace"], release)

def check_owned(obj, owner):
    labels = obj["metadata"].get("labels", {})
    if labels.get("resize.sealos.io/installation") != owner or labels.get("app.kubernetes.io/name") != APP:
        raise ValueError("refusing to adopt or delete a resource owned by another installation")


def get_resource(obj):
    args = ["get", obj["kind"], obj["metadata"]["name"], "--ignore-not-found", "-o", "json"]
    if obj["metadata"].get("namespace"):
        args.extend(["-n", obj["metadata"]["namespace"]])
    return json.loads(kubectl(*args) or "null")


def delete_owned(obj):
    plural = {"Deployment": "deployments", "ServiceAccount": "serviceaccounts", "Service": "services", "Role": "roles", "RoleBinding": "rolebindings", "ClusterRole": "clusterroles", "ClusterRoleBinding": "clusterrolebindings", "Lease": "leases"}[obj["kind"]]
    version = obj["apiVersion"]
    path = "/api/"+version if version == "v1" else "/apis/"+version
    if obj["metadata"].get("namespace"):
        path += "/namespaces/"+obj["metadata"]["namespace"]
    path += "/"+plural+"/"+obj["metadata"]["name"]
    body = {"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": {"uid": obj["metadata"]["uid"]}, "propagationPolicy": "Foreground"}
    kubectl("delete", "--raw", path, "-f", "-", data=json.dumps(body))


def identity(obj, uid=False):
    keys = ("name", "namespace", "uid") if uid else ("name", "namespace")
    return {"apiVersion": obj["apiVersion"], "kind": obj["kind"], "metadata": {k: v for k, v in obj["metadata"].items() if k in keys}}


def key(obj):
    return (obj["apiVersion"], obj["kind"], obj["metadata"].get("namespace", ""), obj["metadata"]["name"])


def check_uid(current, recorded):
    if not recorded["metadata"].get("uid") or current["metadata"]["uid"] != recorded["metadata"]["uid"]:
        raise ValueError("resource UID changed; refusing operation")


def check_release_owner(obj, ns, release):
    a = obj["metadata"].get("annotations", {})
    for name, expected in [("meta.helm.sh/release-name", release), ("meta.helm.sh/release-namespace", ns)]:
        if a.get(name) not in (None, expected):
            raise ValueError("resource belongs to another Helm release")
    manager = obj["metadata"].get("labels", {}).get("app.kubernetes.io/managed-by")
    if manager not in (None, "Helm"):
        raise ValueError("resource belongs to another manager")


def validate_inventory(items, resources):
    allowed = {key(o) for o in resources if o["kind"] != "ConfigMap"}
    seen = set()
    for item in items:
        k = key(item)
        if k not in allowed or k in seen or not item["metadata"].get("uid"):
            raise ValueError("invalid installation inventory; refusing operation")
        seen.add(k)
    if not items:
        raise ValueError("missing installation inventory; refusing operation")


def check_protected(resources):
    if not resources or any(o["metadata"].get("annotations", {}).get("helm.sh/resource-policy") != "keep" for o in resources):
        raise ValueError("Helm manifest is not protected; refusing name-based deletion")


def snapshots(resources, ns, release):
    import copy
    out = []
    for obj in resources:
        if obj["kind"] in ("Namespace", "Lease"):
            continue
        obj = copy.deepcopy(obj)
        obj.pop("status", None)
        m = obj["metadata"]
        for name in ("uid", "resourceVersion", "generation", "creationTimestamp", "managedFields", "selfLink"):
            m.pop(name, None)
        m.setdefault("labels", {})["app.kubernetes.io/managed-by"] = "Helm"
        a = m.setdefault("annotations", {})
        a.pop("kubectl.kubernetes.io/last-applied-configuration", None)
        a.update({"meta.helm.sh/release-name": release, "meta.helm.sh/release-namespace": ns, "helm.sh/resource-policy": "keep"})
        out.append(obj)
    return out


def patch_metadata(obj, labels=None, annotations=None):
    m = obj["metadata"]
    # Test both UID and revision, so read/patch races cannot adopt a replacement.
    patch = [{"op": "test", "path": "/metadata/uid", "value": m["uid"]},
             {"op": "test", "path": "/metadata/resourceVersion", "value": m["resourceVersion"]}]
    for field, updates in [("labels", labels), ("annotations", annotations)]:
        if updates is not None:
            patch.append({"op": "add", "path": "/metadata/"+field, "value": dict(m.get(field, {}), **updates)})
    args = ["patch", obj["kind"], m["name"], "--type=json", "-p", json.dumps(patch)]
    if m.get("namespace"):
        args.extend(["-n", m["namespace"]])
    return json.loads(kubectl(*args, "-o", "json"))


def lease_object(c):
    ns = c["leaderNamespace"]
    return {"apiVersion": "coordination.k8s.io/v1", "kind": "Lease", "metadata": metadata(c["leaderID"], ns, hashlib.sha256(ns.encode()).hexdigest()[:12])}


def ensure_lease(obj, owner):
    current = get_resource(obj)
    if current:
        check_owned(current, owner)
        return current
    # An atomic create reserves an owned Lease before the controller can start.
    return json.loads(kubectl("create", "-f", "-", "-o", "json", data=json.dumps(obj)))


def upgrade_flags(initial=False):
    version = helm("version", "--short")
    match = re.match(r"v([34])\.", version)
    if not match:
        raise ValueError("Helm 3 or 4 is required")
    timeout = os.environ.get("HELM_TIMEOUT", "180s")
    if not re.fullmatch(r"[1-9][0-9]*(s|m|h)", timeout):
        raise ValueError("HELM_TIMEOUT must be a positive integer with s, m or h suffix")
    wait = ["--wait"] if match[1] == "3" else ["--wait=legacy"]
    # Atomic first-install cleanup purges history while protected objects survive.
    # Keep a failed first revision so correction/guarded cleanup remain possible.
    rollback = [] if initial else (["--atomic"] if match[1] == "3" else ["--rollback-on-failure"])
    return rollback + wait + ["--timeout", timeout]


def release_state(ns, release):
    releases = json.loads(helm("list", "--deployed", "--failed", "--pending", "--uninstalled", "--superseded", "--uninstalling", "--namespace", ns, "--filter", "^"+release+"$", "-o", "json"))
    return releases[0]["status"] if releases else None


def upgrade(values, ns, release, files=(), overrides=None, initial=False, replace=False):
    with values_args(values, files, overrides) as args:
        chart = str(Path(__file__).resolve().parent / "charts" / APP)
        # Helm 3.16 upgrade --install checks unsorted history when deciding
        # whether a retained uninstalled release needs --replace (v10 vs v9).
        command = ["install", release, chart, "--replace"] if replace else ["upgrade", "--install", release, chart, "--reset-values"]
        print("Helm " + " ".join(command[:2]) + " in " + ns, flush=True)
        helm(*command, "--namespace", ns, "--create-namespace", *args, *upgrade_flags(initial))


def preflight(c, resources, ns, release, owner):
    deployments = json.loads(kubectl("get", "deployments", "-A", "-l", "app.kubernetes.io/name="+APP, "-o", "json"))["items"]
    for dep in deployments:
        a = dep["metadata"].get("annotations", {})
        other = json.loads(a.get("resize.sealos.io/namespaces", "[]"))
        overlap = not other or not c["namespaces"] or bool(set(other) & set(c["namespaces"]))
        if overlap and a.get("resize.sealos.io/lease") != ns+"/"+c["leaderID"]:
            raise ValueError("overlapping installation uses an incompatible leader lease")
        if dep["metadata"]["namespace"] == ns and other != c["namespaces"]:
            raise ValueError("changing watch scope requires uninstall then reinstall to remove old RBAC")
    for obj in resources:
        current = get_resource(obj)
        if current:
            check_owned(current, owner)
            check_release_owner(current, ns, release)


def verified_inventory(existing, resources, ns, release, owner):
    items = json.loads(existing["metadata"].get("annotations", {}).get("resize.sealos.io/inventory", "[]"))
    validate_inventory(items, resources)
    recorded = {key(o): o for o in items}
    out = []
    for ref in resources:
        if ref["kind"] == "ConfigMap":
            continue
        current = get_resource(ref)
        if current:
            check_owned(current, owner)
            check_release_owner(current, ns, release)
            if key(current) not in recorded:
                raise ValueError("live resource missing from installation inventory; refusing operation")
            check_uid(current, recorded[key(current)])
            out.append(current)
    return out


def record_inventory(resources, lease, ns, release, owner, prior=()):
    recorded = {key(o): o for o in prior}
    cm = get_resource({"kind": "ConfigMap", "metadata": {"name": APP, "namespace": ns}})
    if not cm:
        return
    check_owned(cm, owner)
    check_release_owner(cm, ns, release)
    items = []
    for obj in [*resources, lease]:
        if obj["kind"] == "ConfigMap":
            continue
        current = get_resource(obj)
        if current:
            check_owned(current, owner)
            check_release_owner(current, ns, release)
            if key(current) in recorded:
                check_uid(current, recorded[key(current)])
            items.append(identity(current, uid=True))
    patch_metadata(cm, annotations={"resize.sealos.io/inventory": json.dumps(items), "resize.sealos.io/lifecycle": "installed"})


def uninstall(existing, resources, ns, release, owner, state):
    objects = verified_inventory(existing, resources, ns, release, owner)
    if state:
        manifest = parse_manifest(helm("get", "manifest", release, "-n", ns))
        check_protected(manifest)
        allowed = {key(o) for o in resources}
        if any(key(o) not in allowed for o in manifest):
            raise ValueError("unexpected object in Helm manifest; refusing uninstall")
        if state.startswith("pending-"):
            raise ValueError("Helm operation pending; resolve it before uninstall")
        if state != "uninstalled":
            helm("uninstall", release, "-n", ns, "--keep-history", "--timeout", "180s")
    # If no Helm history exists (legacy or interrupted adoption), there is no
    # name-based Helm deletion to guard. Recorded UID cleanup remains safe.
    # Delete/wait for the controller before releasing its election Lease.
    ordered = sorted(objects, key=lambda o: {"Deployment": 0, "Lease": 2}.get(o["kind"], 1))
    for obj in ordered:
        current = get_resource(obj)
        if current:
            check_owned(current, owner)
            check_uid(current, obj)
            delete_owned(obj)
            deadline = time.monotonic() + 180
            while True:
                current = get_resource(obj)
                if not current:
                    break
                check_uid(current, obj)
                if time.monotonic() >= deadline:
                    raise RuntimeError("timed out waiting for owned resource deletion")
                time.sleep(0.5)
    cm = get_resource(existing)
    check_uid(cm, existing)
    patch_metadata(cm, annotations={"resize.sealos.io/lifecycle": "uninstalled"})
    print("Helm controller uninstalled; user storage and configuration preserved")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=["prepare", "install", "uninstall"])
    parser.add_argument("--image")
    parser.add_argument("--config")
    parser.add_argument("--output")
    args = parser.parse_args()
    here = Path(__file__).resolve().parent
    ns = os.environ.get("INSTALL_NAMESPACE") or os.environ.get("RELEASE_NAMESPACE") or DEFAULTS["leaderNamespace"]
    if os.environ.get("INSTALL_NAMESPACE") and os.environ.get("RELEASE_NAMESPACE", ns) != ns:
        raise ValueError("INSTALL_NAMESPACE and RELEASE_NAMESPACE must agree")
    release = os.environ.get("RELEASE_NAME", APP)
    if len(ns) > 63 or not re.fullmatch(r"[a-z0-9]([-a-z0-9]*[a-z0-9])?", ns):
        raise ValueError("invalid installation namespace")
    if len(release) > 53 or not re.fullmatch(r"[a-z0-9]([-a-z0-9]*[a-z0-9])?", release):
        raise ValueError("invalid Helm release name")
    owner = hashlib.sha256(ns.encode()).hexdigest()[:12]
    cm_ref = {"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": APP, "namespace": ns}}
    existing = get_resource(cm_ref) if args.action != "prepare" else None
    c = {"leaderNamespace": ns}
    state = None
    values = {}
    previous = []
    prior_inventory = []
    retired = False
    if existing:
        check_owned(existing, owner)
        check_release_owner(existing, ns, release)
        c.update(recorded_settings(existing))
        previous = render(c, "inventory:only", release) + [lease_object(c)]
        prior_inventory = json.loads(existing["metadata"].get("annotations", {}).get("resize.sealos.io/inventory", "[]"))
        if args.action == "install" and existing["metadata"].get("annotations", {}).get("resize.sealos.io/lifecycle") == "uninstalled":
            validate_inventory(prior_inventory, previous)
            if any(get_resource(o) for o in prior_inventory):
                raise ValueError("completed uninstall has unexpected remaining resources; refusing reinstall")
            prior_inventory = []
            retired = True
        else:
            live = verified_inventory(existing, previous, ns, release, owner)
            if args.action == "install" and len(live) != len(prior_inventory):
                raise ValueError("incomplete active installation; complete uninstall before reinstall or scope change")
    if args.action != "prepare":
        state = release_state(ns, release)
        if state and state.startswith("pending-"):
            raise ValueError("Helm operation pending; resolve it before retry")
        if state and not existing:
            raise ValueError("Helm release has no installation record; refusing adoption")
        if state:
            values = json.loads(helm("get", "values", release, "-n", ns, "-o", "json")) or {}
    if args.action == "uninstall":
        if not existing:
            raise ValueError("no recorded installation; refusing uninstall")
        uninstall(existing, previous, ns, release, owner, state)
        return
    values["controller"] = c
    # These internal fields cannot be injected through ordinary values files.
    values["legacyObjects"] = []
    files = []
    app_dir = Path(os.environ.get("APP_VALUES_DIR", "/root/.sealos/cloud/values/apps/"+APP))
    if args.action != "prepare" and app_dir.is_dir():
        files.extend(sorted(app_dir.glob("*-values.yaml")))
    if os.environ.get("HELM_VALUES_FILE"):
        files.append(Path(os.environ["HELM_VALUES_FILE"]))
    updates = json.loads(Path(args.config).read_text()) if args.config else {}
    if "METRICS_SOURCE" in os.environ:
        merge_settings(updates, {"metricsSource": os.environ["METRICS_SOURCE"]})
    for env, name in [("KUBELET_CA_CONFIGMAP", "kubeletCAConfigMap"), ("METRICS_URL", "metricsURL"), ("METRICS_SELECTOR", "metricsSelector"), ("METRICS_SECRET", "metricsSecret")]:
        if env in os.environ:
            updates[name] = os.environ[env]
    if "METRICS_SINGLE_CLUSTER" in os.environ:
        if os.environ["METRICS_SINGLE_CLUSTER"] not in ("true", "false"):
            raise ValueError("METRICS_SINGLE_CLUSTER must be true or false")
        updates["singleCluster"] = os.environ["METRICS_SINGLE_CLUSTER"] == "true"
    if "WATCH_NAMESPACES" in os.environ:
        updates["namespaces"] = [s for s in os.environ["WATCH_NAMESPACES"].split(",") if s]
    image = args.image or json.loads((here / "image.json").read_text())["image"]
    overrides = {"controller": updates, "image": image, "protectedResources": True, "legacyObjects": []}
    resources = template(values, ns, release, files, overrides)
    config_obj = next(o for o in resources if o["kind"] == "ConfigMap")
    c = recorded_settings(config_obj)
    if args.action == "prepare":
        dest = Path(args.output or here / "rendered")
        dest.mkdir(parents=True, exist_ok=True)
        manifests = dest.parent / "manifests"
        manifests.mkdir(parents=True, exist_ok=True)
        deployment = next(r for r in resources if r["kind"] == "Deployment")
        (manifests / "controller.yaml").write_text(json.dumps(deployment, indent=2)+"\n")
        (dest / "image.json").write_text(json.dumps({"image": image})+"\n")
        (dest / "resources.json").write_text(json.dumps({"apiVersion": "v1", "kind": "List", "items": resources}, indent=2)+"\n")
        return
    if existing and not retired:
        old = recorded_settings(existing)
        if old["namespaces"] != c["namespaces"] or old["leaderID"] != c["leaderID"]:
            raise ValueError("changing watch scope or leader lease requires completed uninstall then reinstall")
    preflight(c, resources, ns, release, owner)
    # Existing Helm manifests must also satisfy the UID-cleanup contract.
    if state:
        check_protected(parse_manifest(helm("get", "manifest", release, "-n", ns)))
    namespace = {"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": ns}}
    if not get_resource(namespace):
        kubectl("create", "namespace", ns)
    working_revision = state == "deployed"
    if state == "failed":
        history = json.loads(helm("history", release, "-n", ns, "-o", "json"))
        working_revision = any(r["status"] in ("deployed", "superseded") for r in history)
    lease = ensure_lease(lease_object(c), owner)
    for recorded in prior_inventory:
        if key(recorded) == key(lease):
            check_uid(lease, recorded)
    try:
        record_inventory(resources, lease, ns, release, owner, prior_inventory)
        old_deployment = next((o for o in previous if o["kind"] == "Deployment"), None)
        if not state and old_deployment and get_resource(old_deployment):
            live = verified_inventory(existing, previous, ns, release, owner)
            expected = {key(o) for o in previous if o["kind"] not in ("Lease", "ConfigMap")}
            if {key(o) for o in live if o["kind"] != "Lease"} != expected:
                raise ValueError("incomplete legacy installation; refusing migration")
            live.append(get_resource(cm_ref))
            baseline = snapshots(live, ns, release)
            for obj in live:
                if obj["kind"] == "Lease":
                    continue
                check_owned(obj, owner)
                check_release_owner(obj, ns, release)
                patch_metadata(obj, labels={"app.kubernetes.io/managed-by": "Helm"}, annotations={"meta.helm.sh/release-name": release, "meta.helm.sh/release-namespace": ns, "helm.sh/resource-policy": "keep"})
            upgrade({"legacyObjects": baseline, "protectedResources": True}, ns, release, initial=True)
            working_revision = True
        upgrade(values, ns, release, files, overrides, initial=not working_revision, replace=state == "uninstalled")
    finally:
        # Helm may have rolled back. Inspect actual objects, never desired UIDs.
        original_error = sys.exc_info()[0]
        try:
            record_inventory(resources, lease, ns, release, owner, prior_inventory)
        except (ValueError, RuntimeError):
            if not original_error:
                raise
            print("Inventory refresh failed after Helm failure; inspect retained installation before retry", file=sys.stderr)
    print("Controller installed through Helm from Sealos cluster image")


if __name__ == "__main__":
    try:
        main()
    except (ValueError, RuntimeError, OSError, KeyError, TypeError) as error:
        print(str(error), file=sys.stderr)
        sys.exit(1)
