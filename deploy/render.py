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


def template(values, namespace, release=APP, files=()):
    import tempfile
    with tempfile.TemporaryDirectory() as directory:
        path = Path(directory) / "values.json"
        path.write_text(json.dumps(values))
        args = ["template", release, str(Path(__file__).resolve().parent / "charts" / APP), "--namespace", namespace, "-f", str(path)]
        for name in files:
            args.extend(["-f", str(name)])
        return parse_manifest(helm(*args))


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


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=["prepare", "install", "uninstall"])
    parser.add_argument("--image")
    parser.add_argument("--config")
    parser.add_argument("--output")
    args = parser.parse_args()
    here = Path(__file__).resolve().parent
    c = dict(DEFAULTS)
    ns = os.environ.get("INSTALL_NAMESPACE", c["leaderNamespace"])
    c["leaderNamespace"] = ns
    existing = None
    if args.action != "prepare":
        existing = json.loads(kubectl("get", "configmap", APP, "-n", ns, "--ignore-not-found", "-o", "json") or "null")
        if existing:
            c.update(recorded_settings(existing))
    if args.action == "uninstall":
        if not existing:
            raise ValueError("no recorded installation; refusing uninstall")
        owner = hashlib.sha256(ns.encode()).hexdigest()[:12]
        check_owned(existing, owner)
        inventory = json.loads(existing["metadata"].get("annotations", {}).get("resize.sealos.io/inventory", "[]"))
        if not inventory:
            raise ValueError("missing installation inventory; refusing uninstall")
        objects = []
        for item in inventory:
            current = get_resource(item)
            if current:
                check_owned(current, owner)
                if current["metadata"]["uid"] != item["metadata"]["uid"]:
                    raise ValueError("resource UID changed; refusing uninstall")
                objects.append(current)
        for obj in sorted(objects, key=lambda o: o["kind"] != "Deployment"):
            delete_owned(obj)
        print("Controller uninstalled; user storage and configuration preserved")
        return
    if args.config:
        merge_settings(c, json.loads(Path(args.config).read_text()))
    if "METRICS_SOURCE" in os.environ:
        merge_settings(c, {"metricsSource": os.environ["METRICS_SOURCE"]})
    for env, key in [("KUBELET_CA_CONFIGMAP", "kubeletCAConfigMap"), ("METRICS_URL", "metricsURL"), ("METRICS_SELECTOR", "metricsSelector"), ("METRICS_SECRET", "metricsSecret")]:
        if env in os.environ:
            c[key] = os.environ[env]
    if "METRICS_SINGLE_CLUSTER" in os.environ:
        if os.environ["METRICS_SINGLE_CLUSTER"] not in ("true", "false"):
            raise ValueError("METRICS_SINGLE_CLUSTER must be true or false")
        c["singleCluster"] = os.environ["METRICS_SINGLE_CLUSTER"] == "true"
    if "WATCH_NAMESPACES" in os.environ:
        c["namespaces"] = [s for s in os.environ["WATCH_NAMESPACES"].split(",") if s]
    if c["leaderNamespace"] != ns:
        raise ValueError("config leaderNamespace must match INSTALL_NAMESPACE")
    image = args.image or json.loads((here / "image.json").read_text())["image"]
    resources = render(c, image)
    if args.action == "prepare":
        dest = Path(args.output or here / "rendered")
        dest.mkdir(parents=True, exist_ok=True)
        manifests = dest.parent / "manifests"
        manifests.mkdir(parents=True, exist_ok=True)
        deployment = next(r for r in resources if r["kind"] == "Deployment")
        # Bind the reviewable deployment to the exact installation image reference.
        (manifests / "controller.yaml").write_text(json.dumps(deployment, indent=2)+"\n")
        (dest / "image.json").write_text(json.dumps({"image": image})+"\n")
        (dest / "resources.json").write_text(json.dumps({"apiVersion": "v1", "kind": "List", "items": resources}, indent=2)+"\n")
        return
    if source(c) == "prometheus" and not c.get("metricsURL"):
        raise ValueError("set METRICS_URL or provide --config with metricsURL")
    # Administrative preflight: runtime service account does not list Deployments.
    deployments = json.loads(kubectl("get", "deployments", "-A", "-l", "app.kubernetes.io/name="+APP, "-o", "json"))["items"]
    for dep in deployments:
        a = dep["metadata"].get("annotations", {})
        other = json.loads(a.get("resize.sealos.io/namespaces", "[]"))
        overlap = not other or not c["namespaces"] or bool(set(other) & set(c["namespaces"]))
        identity = ns+"/"+c["leaderID"]
        if overlap and a.get("resize.sealos.io/lease") != identity:
            raise ValueError("overlapping installation uses an incompatible leader lease")
        if dep["metadata"]["namespace"] == ns and other != c["namespaces"]:
            raise ValueError("changing watch scope requires uninstall then reinstall to remove old RBAC")
    owner = hashlib.sha256(ns.encode()).hexdigest()[:12]
    for obj in resources:
        if obj["kind"] == "Namespace":
            continue
        current = get_resource(obj)
        if current:
            check_owned(current, owner)
    kubectl("apply", "-f", "-", data=json.dumps({"apiVersion": "v1", "kind": "List", "items": resources}))
    inventory = []
    for obj in resources:
        if obj["kind"] not in ("Namespace", "ConfigMap"):
            current = get_resource(obj)
            inventory.append({"apiVersion": current["apiVersion"], "kind": current["kind"], "metadata": {k: v for k, v in current["metadata"].items() if k in ("name", "namespace", "uid")}})
    patch = {"metadata": {"annotations": {"resize.sealos.io/inventory": json.dumps(inventory)}}}
    kubectl("patch", "configmap", APP, "-n", ns, "--type=merge", "-p", json.dumps(patch))
    kubectl("rollout", "status", "deployment/"+APP, "-n", ns, "--timeout=180s")
    print("Controller installed from Sealos cluster image")

if __name__ == "__main__":
    try:
        main()
    except (ValueError, RuntimeError, OSError, json.JSONDecodeError) as error:
        print(str(error), file=sys.stderr)
        sys.exit(1)
