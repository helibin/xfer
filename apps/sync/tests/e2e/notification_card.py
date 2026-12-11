#!/usr/bin/env python3
"""Official serve -> real local OCI destinations -> durable outbox -> local HTTPS capture."""
import hashlib
import http.server
import json
import os
from pathlib import Path
import re
import shutil
import sqlite3
import ssl
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid

ROOT = Path(__file__).resolve().parents[2]
OUT = ROOT / "artifacts" / ("notification-card-" + time.strftime("%Y%m%dT%H%M%S"))
OUT.mkdir(parents=True)
WORK = Path(tempfile.mkdtemp(prefix="registry-sync-notice-"))
RUN = "registry-sync-notice-" + uuid.uuid4().hex[:8]
ZOT = os.environ.get("ZOT_TEST_IMAGE", "ghcr.io/project-zot/zot-linux-amd64:v2.1.23")
MEDIA = "application/vnd.oci.image.manifest.v1+json"
IMAGES = {"fixed": os.environ.get("REGISTRY_SYNC_TEST_IMAGE", "registry-sync:1.3.1-xfer-local")}
assert not sys.argv[1:], "local capture only; no external send mode"
TEST_TAG = "sync-test-notification-card"
containers, volumes, captures, results = [], [], {}, {}
capture_lock = threading.Lock()


def run(*args):
    result = subprocess.run(args, capture_output=True, text=True)
    with (OUT / "commands.log").open("a") as log:
        log.write("$ " + " ".join(args) + "\n" + result.stdout + result.stderr + f"[exit {result.returncode}]\n")
    assert result.returncode == 0, (args[:3], result.returncode)
    return result.stdout.strip()


def request(method, url, body=None, headers=None):
    try:
        with urllib.request.urlopen(urllib.request.Request(url, data=body, headers=headers or {}, method=method), timeout=10) as response:
            return response.status, dict(response.headers), response.read()
    except urllib.error.HTTPError as error:
        return error.code, dict(error.headers), error.read()


def wait(check, label, seconds=60):
    until = time.monotonic() + seconds
    while time.monotonic() < until:
        try:
            if check():
                return
        except (OSError, urllib.error.URLError):
            pass
        time.sleep(.1)
    raise AssertionError("timeout: " + label)


def digest(body):
    return "sha256:" + hashlib.sha256(body).hexdigest()


class Capture(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        payload = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        lane = self.path.rsplit("/", 1)[-1]
        with capture_lock:
            captures.setdefault(lane, []).append(payload)
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b'{"code":0}')

    def log_message(self, *_):
        pass


def assert_layout(payload, dig, tag="sync-test-notification-card"):
    card = payload["card"]
    assert card["header"]["title"]["content"] == "✅ 镜像同步成功 · 2/2"
    assert card["config"]["wide_screen_mode"] is True
    elements = card["elements"]
    rows = [row for row in elements if row["tag"] == "column_set"]
    target_rows = [row for row in rows if "✅ **" in json.dumps(row, ensure_ascii=False)]
    assert len(target_rows) == 2
    for row, name, host in zip(target_rows, ("ACR", "TCR"), ("target-a:5000", "target-b:5000")):
        columns = row["columns"]
        content = columns[0]["elements"][0]["content"]
        assert "✅ **" + name + "**" in content and "成功" in content
        assert host + "/work/registry-sync-smoke:" + tag in content
        elapsed = columns[1]["elements"][0]
        assert elapsed["text_align"] == "right" and elapsed["content"] and elapsed["content"].endswith(("s", "ms", "µs"))
    short = dig[:13] + "…" + dig[-6:]
    assert len(short) == 20
    digest_row = next(row for row in rows if row["columns"][0]["elements"][0].get("content") == "Digest")
    assert digest_row["columns"][0]["width"] == "auto"
    assert digest_row["columns"][1]["elements"][0] == {"tag": "markdown", "content": short, "text_align": "right"}
    index = next(i for i, element in enumerate(elements) if element["tag"] == "note" and element["elements"][0]["content"] == dig)
    assert elements[index]["elements"][0]["tag"] == "plain_text"
    columns = elements[index - 1]["columns"]
    assert len(columns) == 2 and all(c["width"] == "weighted" and c["weight"] == 1 and c["vertical_align"] == "center" for c in columns)
    assert columns[0]["elements"][0] == {"tag": "markdown", "content": "完整摘要（见下方）", "text_align": "left"}
    source = columns[1]["elements"][0]
    assert source == {"tag": "markdown", "content": "[查看镜像源仓库]($source_registry)", "text_align": "right", "href": {"source_registry": {"url": "https://hub.example.invalid"}}}
    assert "同步批次 #19" in json.dumps(card, ensure_ascii=False)


try:
    run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", str(WORK / "key.pem"), "-out", str(WORK / "ca.pem"), "-days", "1", "-subj", "/CN=registry-sync-local-capture", "-addext", "subjectAltName=DNS:host.docker.internal,IP:127.0.0.1")
    capture = http.server.ThreadingHTTPServer(("0.0.0.0", 0), Capture)
    tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    tls.load_cert_chain(WORK / "ca.pem", WORK / "key.pem")
    capture.socket = tls.wrap_socket(capture.socket, server_side=True)
    threading.Thread(target=capture.serve_forever, daemon=True).start()
    run("docker", "network", "create", RUN)
    registries = {}
    for alias in ("source-zot", "target-a", "target-b"):
        config_path = WORK / (alias + ".json")
        config_path.write_text(json.dumps({"distSpecVersion": "1.1.1", "storage": {"rootDirectory": "/var/lib/registry"}, "http": {"address": "0.0.0.0", "port": "5000"}, "log": {"level": "error"}}))
        name = RUN + "-" + alias
        run("docker", "run", "-d", "--name", name, "--network", RUN, "--network-alias", alias, "-p", "127.0.0.1::5000", "--mount", f"type=bind,source={config_path},target=/etc/zot/config.json,readonly", ZOT, "serve", "/etc/zot/config.json")
        containers.append(name)
        registries[alias] = "http://" + run("docker", "port", name, "5000/tcp")
        wait(lambda: request("GET", registries[alias] + "/v2/")[0] == 200, alias)
    for lane, image in IMAGES.items():
        identity = json.loads(run("docker", "image", "inspect", image))[0]
        assert identity["Config"]["Labels"]["org.opencontainers.image.revision"] == os.environ["REGISTRY_SYNC_TEST_REVISION"]
        repo, tag = "work/registry-sync-smoke", TEST_TAG
        source = registries["source-zot"]
        blob = json.dumps({"architecture": "amd64", "os": "linux", "rootfs": {"type": "layers", "diff_ids": []}, "config": {"Labels": {"fixture_lane": lane}}}).encode()
        status, headers, _ = request("POST", f"{source}/v2/{repo}/blobs/uploads/")
        assert status == 202
        location = urllib.parse.urljoin(source, headers["Location"])
        assert request("PUT", location + ("&" if "?" in location else "?") + "digest=" + digest(blob), blob, {"Content-Type": "application/octet-stream"})[0] == 201
        body = json.dumps({"schemaVersion": 2, "mediaType": MEDIA, "config": {"mediaType": "application/vnd.oci.image.config.v1+json", "digest": digest(blob), "size": len(blob)}, "layers": []}, separators=(",", ":")).encode()
        dig = digest(body)
        provider = {"TYPE": "zot", "EVENT_SOURCE": "https://hub.example.invalid", "EVENT_TYPE_PREFIX": "zotregistry"}
        src = {"ID": "hub", "REGISTRY": "source-zot:5000", "TEST_ONLY_HTTP": True, "WEBHOOK_TOKEN_ENV": "TEST_HUB"}
        src["PROVIDERS"] = [provider, {"TYPE": "harbor"}]
        cfg = {"CONFIG_VERSION": 1, "HTTP": {"LISTEN": ":8080", "MAX_BODY_BYTES": 1048576, "METRICS_TOKEN_ENV": "TEST_METRICS", "ADMIN_TOKEN_ENV": "TEST_ADMIN"}, "STORAGE": {"PATH": "/var/lib/registry-sync/queue.db"}, "WORKERS": {"SYNC": 4, "NOTIFY": 1, "TASK_TIMEOUT": "10s", "MAX_ATTEMPTS": 3, "RETRY_BASE": "100ms", "RETRY_MAX": "1s"}, "RECONCILE": {"ENABLED": False, "INTERVAL": "1h"}, "SOURCES": [src], "TARGETS": [{"ID": id, "REGISTRY": host + ":5000", "TEST_ONLY_HTTP": True} for id, host in (("acr", "target-a"), ("tcr", "target-b"))], "CHANNELS": [{"ID": "capture", "TYPE": "feishu", "WEBHOOK_ENV": "TEST_WEBHOOK", "STYLE": "standard", "FORMAT": "native", "LANGUAGE": "zh-CN", "TIMEZONE": "Asia/Taipei", "SOURCE_URLS": {"hub": "https://hub.example.invalid"}}], "POLICIES": [{"ID": "warm", "SOURCE": "hub", "ENABLED": True, "REPOSITORIES": [repo], "TAGS_INCLUDE": ["warm-*"], "DESTINATIONS": [{"TARGET": "acr"}]}, {"ID": "notice", "SOURCE": "hub", "ENABLED": True, "REPOSITORIES": [repo], "TAGS_INCLUDE": [tag], "DESTINATIONS": [{"TARGET": "acr"}, {"TARGET": "tcr"}], "NOTIFY": ["capture"]}]}
        config_path, env_path = WORK / (lane + ".json"), WORK / (lane + ".env")
        config_path.write_text(json.dumps(cfg))
        env_path.write_text(f"REGISTRY_SYNC_CONFIG=/etc/registry-sync/config.json\nSSL_CERT_FILE=/etc/ssl/certs/local-capture.pem\nTEST_HUB=synthetic-local-hub\nTEST_METRICS=synthetic-local-metrics\nTEST_ADMIN=synthetic-local-admin\nTEST_WEBHOOK=https://host.docker.internal:{capture.server_port}/capture/{lane}\n")
        name, volume = RUN + "-" + lane, RUN + "-" + lane + "-data"
        run("docker", "volume", "create", volume)
        volumes.append(volume)
        run("docker", "run", "-d", "--name", name, "--network", RUN, "--add-host", "host.docker.internal:host-gateway", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "--env-file", str(env_path), "-p", "127.0.0.1::8080", "--mount", f"type=bind,source={config_path},target=/etc/registry-sync/config.json,readonly", "--mount", f"type=bind,source={WORK / 'ca.pem'},target=/etc/ssl/certs/local-capture.pem,readonly", "--mount", f"type=volume,source={volume},target=/var/lib/registry-sync", image, "serve")
        containers.append(name)
        app = "http://" + run("docker", "port", name, "8080/tcp")
        wait(lambda: request("GET", app + "/health/ready")[0] == 200, lane + " ready")
        def submit(current_tag):
            assert request("PUT", f"{source}/v2/{repo}/manifests/{current_tag}", body, {"Content-Type": MEDIA})[0] == 201
            event = {"specversion": "1.0", "id": lane + "-" + current_tag, "source": "https://hub.example.invalid", "type": "zotregistry.image.updated", "data": {"name": repo, "reference": current_tag, "digest": dig, "mediaType": MEDIA}}
            assert request("POST", app + "/v1/events/zot/hub", json.dumps(event).encode(), {"Authorization": "Bearer synthetic-local-hub", "Content-Type": "application/cloudevents+json"})[0] == 202
        for number in range(1, 19):
            submit("warm-" + str(number))
        def last_batch():
            status, _, raw = request("GET", app + "/v1/batches?limit=1", headers={"Authorization": "Bearer synthetic-local-admin"})
            assert status == 200
            items = json.loads(raw)["items"]
            return items[0] if items else {}
        wait(lambda: last_batch().get("id") == 18, "18 real warmup batches")
        submit(tag)
        wait(lambda: last_batch().get("id") == 19 and last_batch().get("state") == "succeeded", "batch 19 succeeded")
        batch = last_batch()
        assert len(batch["tasks"]) == 2 and all(t["state"] == "succeeded" for t in batch["tasks"])
        for target in ("target-a", "target-b"):
            status, _, actual = request("GET", f"{registries[target]}/v2/{repo}/manifests/{tag}", headers={"Accept": MEDIA})
            assert status == 200 and digest(actual) == dig
        wait(lambda: bool(captures.get(lane)), "real outbox HTTPS delivery")
        wait(lambda: 'registry_sync_notification_results_total{channel="capture",state="sent"} 1' in request("GET", app + "/metrics", headers={"Authorization": "Bearer synthetic-local-metrics"})[2].decode(), "durable notification sent before stopping serve")
        assert len(captures[lane]) == 1
        payload = captures[lane][0]
        (OUT / (lane + "-payload.json")).write_text(json.dumps(payload, ensure_ascii=False, indent=2) + "\n")
        assert_layout(payload, dig, tag)
        run("docker", "stop", "--time", "10", name)
        run("docker", "cp", name + ":/var/lib/registry-sync/queue.db", str(OUT / (lane + "-queue.db")))
        with sqlite3.connect(OUT / (lane + "-queue.db")) as db:
            assert db.execute("SELECT state FROM notifications WHERE batch_id=19").fetchall() == [("sent",)]
        results[lane] = {"image": image, "image_id": identity["Id"], "revision": identity["Config"]["Labels"]["org.opencontainers.image.revision"], "batch": batch, "target_digests": [dig, dig], "outbox": "sent", "captures": 1, "approved_layout": True}
        print("PASS " + lane + ": official serve, real batch 19, two successful targets, outbox sent, captured HTTPS payload", flush=True)
    def normalized(lane):
        dig = results[lane]["target_digests"][0]
        text = json.dumps(captures[lane][0], ensure_ascii=False, sort_keys=True).replace(dig, "FULL_DIGEST").replace(dig[:13] + "…" + dig[-6:], "SHORT_DIGEST")
        text = re.sub(r"\d{4}-\d\d-\d\d \d\d:\d\d:\d\d", "COMPLETED_AT", text)
        return re.sub(r"\b\d+(?:\.\d+)?(?:ns|µs|ms|s)\b", "DURATION", text)
    approved = json.loads((ROOT / "tests/fixtures/notification-card.json").read_text())
    baseline = json.dumps(approved, ensure_ascii=False, sort_keys=True)
    baseline_digest = next(e["elements"][0]["content"] for e in approved["card"]["elements"] if e["tag"] == "note" and e["elements"][0]["content"].startswith("sha256:"))
    baseline = baseline.replace(baseline_digest, "FULL_DIGEST").replace(baseline_digest[:13] + "…" + baseline_digest[-6:], "SHORT_DIGEST")
    baseline = re.sub(r"\d{4}-\d\d-\d\d \d\d:\d\d:\d\d", "COMPLETED_AT", baseline)
    baseline = re.sub(r"\b\d+(?:\.\d+)?(?:ns|µs|ms|s)\b", "DURATION", baseline)
    assert normalized("fixed") == baseline, "candidate card differs from approved layout"
    (OUT / "normalized-approved-layout.json").write_text(baseline + "\n")
    print("PASS candidate card matches synthetic reference layout after normalizing measured values", flush=True)

finally:
    for name in reversed(containers):
        result = subprocess.run(["docker", "logs", name], capture_output=True, text=True)
        (OUT / (name + ".log")).write_text(result.stdout + result.stderr)
        subprocess.run(["docker", "rm", "-f", name], capture_output=True)
    for volume in volumes:
        subprocess.run(["docker", "volume", "rm", volume], capture_output=True)
    subprocess.run(["docker", "network", "rm", RUN], capture_output=True)
    if "capture" in globals():
        capture.shutdown()
        capture.server_close()
    (OUT / "report.json").write_text(json.dumps({"lanes": results, "external_messages": "not sent; local capture only", "transport": "local HTTPS with an explicitly trusted temporary certificate", "actual_screenshot_or_production_config_access": "not available; synthetic repository/batch19 reproduction"}, ensure_ascii=False, indent=2) + "\n")
    shutil.rmtree(WORK)
    print("Evidence: " + str(OUT), flush=True)
