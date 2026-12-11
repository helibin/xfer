#!/usr/bin/env python3
"""Real local Zot/Docker acceptance. Test credentials only; no cloud claims."""
import hashlib
import http.server
import json
import os
from pathlib import Path
import shutil
import socket
import sys
import sqlite3
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request
import uuid

ROOT = Path(__file__).resolve().parents[2]
IMAGE = os.environ.get("ZOT_TEST_IMAGE", "ghcr.io/project-zot/zot-linux-amd64:v2.1.23")
OUT = ROOT / "artifacts" / ("e2e-" + time.strftime("%Y%m%dT%H%M%S"))
OUT.mkdir(parents=True)
WORK = Path(tempfile.mkdtemp(prefix="registry-sync-e2e-"))
containers, image_tags, passed = [], [], []
process = None
captures = []
verified_images = {}


def command(*args, **kwargs):
    result = subprocess.run(args, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, **kwargs)
    with (OUT / "commands.log").open("a") as log:
        log.write("$ " + " ".join(args) + "\n" + result.stdout + "\n")
    if result.returncode:
        raise RuntimeError("command failed: " + args[0])
    return result.stdout.strip()


def request(method, url, body=None, headers=None):
    req = urllib.request.Request(url, data=body, headers=headers or {}, method=method)
    try:
        with urllib.request.urlopen(req, timeout=10) as res:
            return res.status, dict(res.headers), res.read()
    except urllib.error.HTTPError as err:
        return err.code, dict(err.headers), err.read()


def wait(check, label, seconds=90):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            if check():
                return
        except (OSError, urllib.error.URLError):
            pass
        time.sleep(.25)
    raise AssertionError("timeout: " + label)


def record(name):
    passed.append(name)
    print("PASS " + name, flush=True)


def digest(data):
    return "sha256:" + hashlib.sha256(data).hexdigest()


def manifest(base, repo, tag):
    status, headers, body = request("GET", f"{base}/v2/{repo}/manifests/{tag}", headers={"Accept": "application/vnd.oci.image.index.v1+json,application/vnd.oci.image.manifest.v1+json,application/vnd.docker.distribution.manifest.v2+json,application/vnd.docker.distribution.manifest.list.v2+json"})
    if status != 200:
        return None
    return digest(body), json.loads(body)


def put(base, repo, tag, data, media):
    body = json.dumps(data, separators=(",", ":")).encode()
    status, _, _ = request("PUT", f"{base}/v2/{repo}/manifests/{tag}", body, {"Content-Type": media})
    assert status == 201, status
    return {"mediaType": media, "digest": digest(body), "size": len(body)}


def multiarch(base, repo, tag, revision):
    children = []
    for arch in ("amd64", "arm64"):
        cfg = json.dumps({"architecture": arch, "os": "linux", "rootfs": {"type": "layers", "diff_ids": []}, "config": {"Labels": {"test_revision": revision}}}, separators=(",", ":")).encode()
        status, headers, _ = request("POST", f"{base}/v2/{repo}/blobs/uploads/")
        assert status == 202
        from urllib.parse import urljoin
        location = urljoin(base, headers["Location"])
        status, _, _ = request("PUT", location + ("&" if "?" in location else "?") + "digest=" + digest(cfg), cfg, {"Content-Type": "application/octet-stream"})
        assert status == 201, status
        child = {"schemaVersion": 2, "mediaType": "application/vnd.oci.image.manifest.v1+json", "config": {"mediaType": "application/vnd.oci.image.config.v1+json", "digest": digest(cfg), "size": len(cfg)}, "layers": []}
        raw = json.dumps(child, separators=(",", ":")).encode()
        desc = put(base, repo, digest(raw), child, child["mediaType"])
        desc["platform"] = {"architecture": arch, "os": "linux"}
        children.append(desc)
    index = {"schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json", "manifests": children}
    return put(base, repo, tag, index, index["mediaType"])["digest"]


def verify_tree(base, repo, reference):
    found = manifest(base, repo, reference)
    assert found
    doc = found[1]
    for child in doc.get("manifests", []):
        assert manifest(base, repo, child["digest"])[0] == child["digest"]
        verify_tree(base, repo, child["digest"])
    for blob in doc.get("layers", []) + ([doc["config"]] if "config" in doc else []):
        status, _, body = request("GET", f"{base}/v2/{repo}/blobs/{blob['digest']}")
        assert status == 200 and digest(body) == blob["digest"]


class Capture(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        captures.append((dict(self.headers), body))
        self.send_response(204)
        self.end_headers()

    def log_message(self, *_):
        pass


try:
    capture = http.server.ThreadingHTTPServer(("0.0.0.0", 0), Capture)
    threading.Thread(target=capture.serve_forever, daemon=True).start()
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    app = f"http://127.0.0.1:{port}"
    endpoints = []
    for role in ("source", "target1", "target2"):
        name = "registry-sync-e2e-" + role + "-" + uuid.uuid4().hex[:8]
        cfg = {"distSpecVersion": "1.1.1", "storage": {"rootDirectory": "/var/lib/registry"}, "http": {"address": "0.0.0.0", "port": "5000", "compat": ["docker2s2"]}, "log": {"level": "error"}}
        if role == "source":
            cfg["extensions"] = {"events": {"enable": True, "source": "zotregistry.dev", "sinks": [{"type": "http", "address": f"http://host.docker.internal:{port}/v1/events/zot/zot", "credentials": {"token": "fixture-webhook"}}, {"type": "http", "address": f"http://host.docker.internal:{capture.server_port}/capture", "credentials": {"token": "fixture-webhook"}}]}}
        config_file = WORK / (role + ".json")
        config_file.write_text(json.dumps(cfg))
        with socket.socket() as registry_socket:
            registry_socket.bind(("127.0.0.1", 0))
            registry_port = registry_socket.getsockname()[1]
        command("docker", "run", "-d", "--name", name, *(["--add-host", "host.docker.internal:host-gateway"] if sys.platform.startswith("linux") else []), "-p", f"127.0.0.1:{registry_port}:5000", "--mount", f"type=bind,source={config_file},target=/etc/zot/config.json,readonly", IMAGE, "serve", "/etc/zot/config.json")
        containers.append(name)
        endpoint = "http://" + command("docker", "port", name, "5000/tcp")
        endpoints.append(endpoint)
        wait(lambda: request("GET", endpoint + "/v2/")[0] == 200, role)
    source, target1, target2 = endpoints
    cfg = {"CONFIG_VERSION": 1, "HTTP": {"LISTEN": f"0.0.0.0:{port}", "METRICS_TOKEN_ENV": "TEST_METRICS", "ADMIN_TOKEN_ENV": "TEST_ADMIN", "MAX_BODY_BYTES": 1048576}, "STORAGE": {"PATH": str(WORK / "queue.db")}, "WORKERS": {"SYNC": 2, "NOTIFY": 1, "TASK_TIMEOUT": "15s", "MAX_ATTEMPTS": 3, "RETRY_BASE": "1s", "RETRY_MAX": "3s"}, "RECONCILE": {"INTERVAL": "2s"}, "SOURCES": [{"ID": "zot", "REGISTRY": source.removeprefix("http://"), "TEST_ONLY_HTTP": True, "WEBHOOK_TOKEN_ENV": "TEST_WEBHOOK", "EVENT_SOURCE": "zotregistry.dev", "EVENT_TYPE_PREFIX": "zotregistry"}], "TARGETS": [{"ID": "t1", "REGISTRY": target1.removeprefix("http://"), "TEST_ONLY_HTTP": True}, {"ID": "t2", "REGISTRY": target2.removeprefix("http://"), "TEST_ONLY_HTTP": True}], "CHANNELS": [], "POLICIES": [{"ID": "release", "ENABLED": True, "SOURCE": "zot", "REPOSITORIES": ["team/**"], "TAGS_INCLUDE": ["*"], "TAGS_EXCLUDE": ["*-dev"], "DESTINATIONS": [{"TARGET": "t1", "STRIP_PREFIX": "team/", "PREFIX": "mirror/"}, {"TARGET": "t2", "STRIP_PREFIX": "team/", "PREFIX": "mirror/"}], "NOTIFY": []}]}
    config_file = WORK / "sync.yaml"
    config_file.write_text(json.dumps(cfg))
    env = dict(os.environ, REGISTRY_SYNC_CONFIG=str(config_file), TEST_WEBHOOK="fixture-webhook", TEST_ADMIN="fixture-admin", TEST_METRICS="fixture-metrics")
    binary = str(ROOT / "bin/registry-sync")
    log = (OUT / "service.log").open("a")

    def start():
        global process
        process = subprocess.Popen([binary], env=env, stdout=log, stderr=subprocess.STDOUT)
        wait(lambda: request("GET", app + "/health/ready")[0] == 200, "ready")

    def synced(repo, tag, expected):
        actual = [(manifest(t, repo, tag) or (None,))[0] for t in (target1, target2)]
        if all(d == expected for d in actual):
            verified_images[repo + ":" + tag] = {"source_digest": expected, "target_digests": actual}
            return True
        return False

    start()
    assert request("POST", app + "/v1/events/zot/zot", b"{}")[0] == 401
    assert request("GET", app + "/metrics")[0] == 401
    record("unauthorized webhook and metrics rejected")
    build_dir = WORK / "docker"
    build_dir.mkdir()
    (build_dir / "probe.txt").write_text("real docker push acceptance\n")
    (build_dir / "Dockerfile").write_text("FROM scratch\nCOPY probe.txt /probe.txt\n")
    tag = source.removeprefix("http://") + "/team/docker:v1"
    image_tags.append(tag)
    command("docker", "build", "-t", tag, str(build_dir))
    command("docker", "push", tag)
    expected = manifest(source, "team/docker", "v1")[0]
    wait(lambda: synced("mirror/docker", "v1", expected), "docker push two targets")
    for target in (target1, target2):
        verify_tree(target, "mirror/docker", "v1")
    record("real docker push to Zot -> two targets, complete blobs and equal digest")
    update = next((h, b) for h, b in captures if json.loads(b).get("reference") == "v1")
    headers = {k: v for k, v in update[0].items() if k.lower().startswith("ce-") or k.lower() in ("authorization", "content-type")}
    assert request("POST", app + "/v1/events/zot/zot", update[1], headers)[0] == 200
    record("captured real webhook replay is idempotent")
    expected = multiarch(source, "team/multi", "latest", "A")
    wait(lambda: synced("mirror/multi", "latest", expected), "multiarch")
    for target in (target1, target2):
        verify_tree(target, "mirror/multi", "latest")
    record("amd64/arm64 OCI index, child manifests and configs complete")
    multiarch(source, "team/multi", "test-dev", "filtered")
    time.sleep(3)
    assert all(manifest(t, "mirror/multi", "test-dev") is None for t in (target1, target2))
    record("tag exclusion")
    for rev in ("B", "A", "C"):
        expected = multiarch(source, "team/multi", "latest", rev)
    wait(lambda: synced("mirror/multi", "latest", expected), "rapid updates")
    time.sleep(3)
    assert synced("mirror/multi", "latest", expected)
    record("rapid same-tag updates converge without subsequent old-task overwrite")
    command("docker", "stop", containers[2])
    expected = multiarch(source, "team/multi", "recovery", "network")
    time.sleep(2)
    process.kill()
    process.wait(timeout=10)
    command("docker", "start", containers[2])
    assert "http://" + command("docker", "port", containers[2], "5000/tcp") == target2
    wait(lambda: request("GET", target2 + "/v2/")[0] == 200, "target restart ready")
    start()
    wait(lambda: synced("mirror/multi", "recovery", expected), "restart recovery")
    record("target outage and process kill recover persisted work")
    process.terminate()
    process.wait(timeout=20)
    expected = multiarch(source, "team/multi", "missed", "compensation")
    start()
    wait(lambda: synced("mirror/multi", "missed", expected), "lost webhook compensation")
    record("lost webhook recovered by source reconciliation")
    backup_path = WORK / "backup.db"
    command(binary, "backup", str(backup_path), env=env)
    with sqlite3.connect(backup_path) as db:
        assert db.execute("PRAGMA integrity_check").fetchone()[0] == "ok"
    record("online SQLite consistent backup integrity")
finally:
    if process is not None and process.poll() is None:
        process.terminate()
        try:
            process.wait(timeout=20)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait()
    for name in containers:
        result = subprocess.run(["docker", "logs", name], capture_output=True, text=True)
        (OUT / (name + ".log")).write_text(result.stdout + result.stderr)
        subprocess.run(["docker", "rm", "-f", name], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    for tag in image_tags:
        subprocess.run(["docker", "image", "rm", tag], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    (OUT / "report.json").write_text(json.dumps({"passed": passed, "verified_images": verified_images, "image": IMAGE, "external_cloud_and_chat": "not executed"}, indent=2))
    for path in WORK.glob("*.db*"):
        shutil.copy2(path, OUT / path.name)
    shutil.rmtree(WORK)
    print("Evidence: " + str(OUT), flush=True)
