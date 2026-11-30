#!/usr/bin/env python3
"""Render native resources and install them through a Sealos cluster-image entrypoint."""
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
    "metricsURL": "", "metricsSelector": 'job="kubelet",metrics_path="/metrics"',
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

def render(settings, image):
    c = dict(DEFAULTS, **settings)
    ns = c["leaderNamespace"]
    if not re.fullmatch(r"[a-z0-9]([-a-z0-9]*[a-z0-9])?", ns):
        raise ValueError("invalid installation namespace")
    for name in c["namespaces"]:
        if not re.fullmatch(r"[a-z0-9]([-a-z0-9]*[a-z0-9])?", name):
            raise ValueError("invalid watch namespace")
    if not image or any(x.isspace() for x in image):
        raise ValueError("invalid runtime image")
    owner = hashlib.sha256(ns.encode()).hexdigest()[:12]
    name = APP + "-" + owner
    out = []
    def add(kind, objname, body=None, namespace=None, api="v1"):
        obj = {"apiVersion": api, "kind": kind, "metadata": metadata(objname, namespace, owner)}
        if body:
            obj.update(body)
        out.append(obj)
        return obj
    add("Namespace", ns)
    add("ServiceAccount", APP, namespace=ns)
    pvc = {"apiGroups": [""], "resources": ["persistentvolumeclaims"], "verbs": ["get", "list", "watch", "patch"]}
    quota = {"apiGroups": [""], "resources": ["resourcequotas"], "verbs": ["get", "list", "watch"]}
    events = {"apiGroups": [""], "resources": ["events"], "verbs": ["create", "patch"]}
    sc = {"apiGroups": ["storage.k8s.io"], "resources": ["storageclasses"], "verbs": ["get", "list", "watch"]}
    rules = [sc] if c["namespaces"] else [sc, pvc, quota, events]
    add("ClusterRole", name, {"rules": rules}, api="rbac.authorization.k8s.io/v1")
    subject = [{"kind": "ServiceAccount", "name": APP, "namespace": ns}]
    def binding(kind, role, namespace=None):
        add(kind, name, {"roleRef": {"apiGroup": "rbac.authorization.k8s.io", "kind": role, "name": name}, "subjects": subject}, namespace, "rbac.authorization.k8s.io/v1")
    binding("ClusterRoleBinding", "ClusterRole")
    for watch in c["namespaces"]:
        add("Role", name, {"rules": [pvc, quota, events]}, watch, "rbac.authorization.k8s.io/v1")
        binding("RoleBinding", "Role", watch)
    add("Role", APP+"-leader", {"rules": [{"apiGroups": ["coordination.k8s.io"], "resources": ["leases"], "verbs": ["get", "list", "watch", "create", "update", "patch"]}]}, ns, "rbac.authorization.k8s.io/v1")
    add("RoleBinding", APP+"-leader", {"roleRef": {"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": APP+"-leader"}, "subjects": subject}, ns, "rbac.authorization.k8s.io/v1")
    runtime = {k: v for k, v in c.items() if k not in ("metricsSecret",)}
    config_data = json.dumps(runtime, sort_keys=True, indent=2)
    cm = add("ConfigMap", APP, {"data": {"config.json": config_data}}, ns)
    cm["metadata"]["annotations"] = {"resize.sealos.io/metrics-secret": c.get("metricsSecret", "")}
    volumes = [{"name": "config", "configMap": {"name": APP}}]
    mounts = [{"name": "config", "mountPath": "/etc/storage-autoresize", "readOnly": True}]
    if c.get("metricsSecret"):
        volumes.append({"name": "metrics-auth", "secret": {"secretName": c["metricsSecret"]}})
        mounts.append({"name": "metrics-auth", "mountPath": "/etc/metrics-auth", "readOnly": True})
    container = {"name": "controller", "image": image, "imagePullPolicy": "IfNotPresent",
                 "args": ["--config=/etc/storage-autoresize/config.json"], "volumeMounts": mounts,
                 "ports": [{"name": "metrics", "containerPort": 8080}, {"name": "health", "containerPort": 8081}],
                 "securityContext": {"allowPrivilegeEscalation": False, "readOnlyRootFilesystem": True, "capabilities": {"drop": ["ALL"]}},
                 "resources": {"requests": {"cpu": "50m", "memory": "64Mi"}, "limits": {"cpu": "500m", "memory": "256Mi"}},
                 "livenessProbe": {"httpGet": {"path": "/healthz", "port": "health"}, "initialDelaySeconds": 10},
                 "readinessProbe": {"httpGet": {"path": "/readyz", "port": "health"}, "initialDelaySeconds": 5}}
    labels = {"app.kubernetes.io/name": APP, "resize.sealos.io/installation": owner}
    dep = add("Deployment", APP, {"spec": {"replicas": 2, "selector": {"matchLabels": labels}, "template": {
        "metadata": {"labels": labels, "annotations": {"checksum/config": hashlib.sha256(config_data.encode()).hexdigest()}},
        "spec": {"serviceAccountName": APP, "terminationGracePeriodSeconds": 30, "securityContext": {"runAsNonRoot": True, "runAsUser": 65532, "runAsGroup": 65532, "seccompProfile": {"type": "RuntimeDefault"}}, "containers": [container], "volumes": volumes,
                 "affinity": {"podAntiAffinity": {"preferredDuringSchedulingIgnoredDuringExecution": [{"weight": 100, "podAffinityTerm": {"labelSelector": {"matchLabels": labels}, "topologyKey": "kubernetes.io/hostname"}}]}}}}}}, ns, "apps/v1")
    dep["metadata"]["annotations"] = {"resize.sealos.io/namespaces": json.dumps(c["namespaces"]), "resize.sealos.io/lease": ns+"/"+c["leaderID"]}
    add("Service", APP, {"spec": {"selector": labels, "ports": [{"name": "metrics", "port": 8080, "targetPort": "metrics"}]}}, ns)
    return out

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
    if args.action != "prepare":
        existing = json.loads(kubectl("get", "configmap", APP, "-n", ns, "--ignore-not-found", "-o", "json") or "null")
        if existing:
            c.update(json.loads(existing["data"]["config.json"]))
            c["metricsSecret"] = existing["metadata"].get("annotations", {}).get("resize.sealos.io/metrics-secret", "")
    if args.config:
        c.update(json.loads(Path(args.config).read_text()))
    for env, key in [("METRICS_URL", "metricsURL"), ("METRICS_SELECTOR", "metricsSelector"), ("METRICS_SECRET", "metricsSecret")]:
        if env in os.environ:
            c[key] = os.environ[env]
    if "WATCH_NAMESPACES" in os.environ:
        c["namespaces"] = [s for s in os.environ["WATCH_NAMESPACES"].split(",") if s]
    if c["leaderNamespace"] != ns:
        raise ValueError("config leaderNamespace must match INSTALL_NAMESPACE")
    image = args.image or json.loads((here / "image.json").read_text())["image"]
    resources = render(c, image)
    if args.action == "prepare":
        dest = Path(args.output or here / "rendered")
        dest.mkdir(parents=True, exist_ok=True)
        (dest / "image.json").write_text(json.dumps({"image": image})+"\n")
        (dest / "resources.json").write_text(json.dumps({"apiVersion": "v1", "kind": "List", "items": resources}, indent=2)+"\n")
        return
    if args.action == "uninstall":
        # Never delete a namespace or any PVC/StorageClass/Quota. Preserve ConfigMap for reinstall.
        removable = [r for r in resources if r["kind"] not in ("Namespace", "ConfigMap")]
        # Delete in reverse order so the workload stops before permission removal.
        kubectl("delete", "--ignore-not-found", "-f", "-", data=json.dumps({"apiVersion": "v1", "kind": "List", "items": removable[::-1]}))
        kubectl("delete", "lease", c["leaderID"], "-n", ns, "--ignore-not-found")
        print("Controller uninstalled; user storage and configuration preserved")
        return
    if not c["metricsURL"]:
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
    kubectl("apply", "-f", "-", data=json.dumps({"apiVersion": "v1", "kind": "List", "items": resources}))
    kubectl("rollout", "status", "deployment/"+APP, "-n", ns, "--timeout=180s")
    print("Controller installed from Sealos cluster image")

if __name__ == "__main__":
    try:
        main()
    except (ValueError, RuntimeError, OSError, json.JSONDecodeError) as error:
        print(str(error), file=sys.stderr)
        sys.exit(1)
