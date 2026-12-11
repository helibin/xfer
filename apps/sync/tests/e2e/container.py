#!/usr/bin/env python3
"""Isolated Docker acceptance for the Registry Sync deployment image."""
import hashlib
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import stat
import tempfile
import time
import urllib.error
import urllib.request
import uuid

ROOT = Path(__file__).resolve().parents[2]
IMAGE = os.environ.get("REGISTRY_SYNC_TEST_IMAGE", "registry-sync:1.3.1-xfer-local")
ZOT_IMAGE = os.environ.get("ZOT_TEST_IMAGE", "ghcr.io/project-zot/zot-linux-amd64:v2.1.23")
ROLLBACK_IMAGE = os.environ.get("REGISTRY_SYNC_ROLLBACK_IMAGE")
RUN = uuid.uuid4().hex[:10]
PROJECT = "registry-sync-accept-" + RUN
OUT = Path(os.environ["REGISTRY_SYNC_EVIDENCE_DIR"]).expanduser().resolve() if os.environ.get("REGISTRY_SYNC_EVIDENCE_DIR") else ROOT / "artifacts" / ("container-" + time.strftime("%Y%m%dT%H%M%S") + "-" + RUN)
WORK = Path(tempfile.mkdtemp(prefix="registry-sync-container-"))
OUT.mkdir(parents=True, exist_ok=False)
LOG = OUT / "commands.log"
passed, failures = [], []
BASE = ""
RESTORE_CONTAINER = "registry-sync-restore-" + RUN
PUSH_IMAGES = []
verified_image = None
compose = ["docker", "compose", "-p", PROJECT, "-f", str(ROOT / "deploy/compose.yaml"), "-f", str(WORK / "ports.yaml"), "--env-file", str(WORK / ".env")]


def run(args, check=True):
    result = subprocess.run(args, cwd=ROOT, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    with LOG.open("a") as f:
        f.write("$ " + " ".join(map(str, args)) + "\n" + result.stdout + f"[exit {result.returncode}]\n")
    if check and result.returncode:
        raise RuntimeError(f"exit {result.returncode}: {' '.join(map(str, args))}")
    return result


def request(path, token=None, method="GET"):
    headers = {"Authorization": "Bearer " + token} if token else {}
    try:
        with urllib.request.urlopen(urllib.request.Request(BASE + path, headers=headers, method=method), timeout=35) as response:
            return response.status, response.read().decode()
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode()


def wait_ready():
    deadline = time.monotonic() + 90
    while time.monotonic() < deadline:
        try:
            if request("/health/ready")[0] == 200:
                return
        except (OSError, urllib.error.URLError):
            pass
        time.sleep(.5)
    raise AssertionError("readiness timeout")


def record(name):
    passed.append(name)
    print("PASS " + name, flush=True)


def registry_request(url):
    req = urllib.request.Request(url, headers={"Accept": "application/vnd.docker.distribution.manifest.v2+json,application/vnd.oci.image.manifest.v1+json"})
    with urllib.request.urlopen(req, timeout=3) as response:
        return response.read()


def verify_zot_sync(source, target):
    global verified_image
    probe = WORK / ("docker-" + str(len(PUSH_IMAGES)))
    probe.mkdir()
    (probe / "probe.txt").write_text("compose Zot image sync acceptance " + RUN + " " + str(len(PUSH_IMAGES)) + "\n")
    (probe / "Dockerfile").write_text("FROM scratch\nCOPY probe.txt /probe.txt\n")
    push_image = source.removeprefix("http://") + "/team/probe:v1"
    PUSH_IMAGES.append(push_image)
    run(["docker", "build", "-t", push_image, str(probe)])
    run(["docker", "push", push_image])
    source_manifest = registry_request(source + "/v2/team/probe/manifests/v1")
    deadline = time.monotonic() + 60
    while time.monotonic() < deadline:
        try:
            target_manifest = registry_request(target + "/v2/mirror/probe/manifests/v1")
            if target_manifest == source_manifest:
                break
        except (OSError, urllib.error.URLError):
            pass
        time.sleep(.25)
    else:
        raise AssertionError("Compose Zot webhook image sync timeout")
    doc = json.loads(target_manifest)
    for blob in [doc["config"], *doc["layers"]]:
        data = registry_request(target + "/v2/mirror/probe/blobs/" + blob["digest"])
        assert "sha256:" + hashlib.sha256(data).hexdigest() == blob["digest"]
    _, metrics = request("/metrics", "fixture-metrics-token")
    assert 'registry_sync_webhook_events_total{outcome="accepted",source="zot"}' in metrics, metrics
    verified_image = {"source_digest": "sha256:" + hashlib.sha256(source_manifest).hexdigest(), "target_digest": "sha256:" + hashlib.sha256(target_manifest).hexdigest(), "blobs_verified": 1 + len(doc["layers"])}
    record("Compose network: Zot webhook -> container service -> target Zot, equal digest and complete blobs")
    second_tag = source.removeprefix("http://") + "/team/probe:latest"
    PUSH_IMAGES.append(second_tag)
    run(["docker", "tag", push_image, second_tag])
    run(["docker", "push", second_tag])
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        try:
            if registry_request(target + "/v2/mirror/probe/manifests/latest") == source_manifest:
                break
        except (OSError, urllib.error.URLError):
            pass
        time.sleep(.25)
    else:
        raise AssertionError("same manifest pushed as latest did not sync")
    record("same image digest pushed as latest triggers webhook-only sync")


def verify_public_api(source, target):
    reader, writer = "fixture-api-reader-token", "fixture-api-writer-token"
    assert request("/v1/batches")[0] == 401
    assert request("/v1/batches", "fixture-admin-token")[0] == 200
    assert request("/v1/batches", writer)[0] == 403
    assert request("/metrics", reader)[0] == 401
    status, body = request("/v1/batches?limit=1", reader)
    page = json.loads(body)
    assert status == 200 and len(page["items"]) == 1 and page.get("next_before_id"), body
    status, body = request("/v1/batches?limit=1&before_id=" + str(page["next_before_id"]), reader)
    assert status == 200 and json.loads(body)["items"][0]["id"] < page["items"][0]["id"], body
    record("public API independent client scopes, metrics isolation and cursor pagination")

    # A real unavailable target creates a failed batch without editing the queue.
    run(compose + ["stop", "target-zot"])
    image = source.removeprefix("http://") + "/team/probe:api-retry"
    PUSH_IMAGES.append(image)
    run(["docker", "tag", PUSH_IMAGES[0], image])
    run(["docker", "push", image])
    deadline = time.monotonic() + 75
    while time.monotonic() < deadline:
        status, body = request("/v1/batches?tag=api-retry", reader)
        assert status == 200, body
        batches = json.loads(body)["items"]
        if batches and batches[0]["state"] == "failed":
            parent = batches[0]
            break
        time.sleep(.25)
    else:
        raise AssertionError("offline target did not produce a terminal failed batch")
    path = "/v1/batches/" + str(parent["id"]) + "/retry"
    assert request(path, reader, "POST")[0] == 403
    status, body = request("/v1/batches/" + str(parent["id"]), reader)
    assert status == 200 and json.loads(body)["tasks"][0]["state"] == "failed", body
    record("real Docker push with offline target exposes failed batch through third-party API")
    run(compose + ["start", "target-zot"])
    # Docker can assign a new host port when a stopped container starts again.
    target = "http://" + run(compose + ["port", "target-zot", "5000"]).stdout.strip()
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        try:
            registry_request(target + "/v2/")
            break
        except (OSError, urllib.error.URLError):
            time.sleep(.25)
    else:
        raise AssertionError("restarted target Zot readiness timeout")
    # Failed-round cooldown is enforced by the service; wait before concurrent calls.
    time.sleep(5.1)
    with ThreadPoolExecutor(max_workers=4) as pool:
        replies = list(pool.map(lambda _: request(path, writer, "POST"), range(4)))
    assert sorted(code for code, _ in replies) == [200, 200, 200, 202], replies
    results = [json.loads(body) for _, body in replies]
    child_ids = {result["batch_id"] for result in results}
    assert len(child_ids) == 1 and sum(result["created"] for result in results) == 1, results
    child_id = child_ids.pop()
    assert all(set(result) == {"batch_id", "created"} for result in results), results
    deadline = time.monotonic() + 60
    while time.monotonic() < deadline:
        status, body = request("/v1/batches/" + str(child_id), reader)
        child = json.loads(body)
        if status == 200 and child["state"] == "succeeded":
            break
        time.sleep(.25)
    else:
        raise AssertionError("API retry did not recover the real Zot destination: " + body)
    assert child["retry_of"] == parent["id"], child
    assert registry_request(source + "/v2/team/probe/manifests/api-retry") == registry_request(target + "/v2/mirror/probe/manifests/api-retry")
    run(compose + ["restart", "sync"])
    wait_ready()
    status, body = request(path, writer, "POST")
    assert status == 200 and json.loads(body)["batch_id"] == child_id and not json.loads(body)["created"], body
    status, body = request("/v1/batches/" + str(parent["id"]), reader)
    original = json.loads(body)
    assert status == 200 and original["state"] == "failed" and original["retry_batch_id"] == child_id, body
    (OUT / "public-api.json").write_text(json.dumps({"parent": original, "retry": child, "concurrent_http_statuses": sorted(code for code, _ in replies), "restart_replay_status": 200}, indent=2) + "\n")
    record("concurrent retry creates one durable child; real target recovers and restart replay retains history")


def assert_container_security():
    raw = run(["docker", "inspect", PROJECT + "-sync-1", "--format", "{{json .HostConfig.SecurityOpt}} {{json .HostConfig.ReadonlyRootfs}} {{json .Config.User}} {{json .Mounts}}" ]).stdout
    assert '"65532:65532"' in raw, raw
    assert "true" in raw.lower(), raw
    assert "no-new-privileges:true" in raw, raw
    assert PROJECT + "_queue" in raw, raw


def verify_server_bind_compose(config):
    """Exercise the user's single-file Compose with both existing directory owners."""
    project = PROJECT + "-bind"
    # Bind a daemon-local path so Docker Desktop cannot remap fixture ownership.
    data_volume = project + "-data"
    run(["docker", "volume", "create", data_volume])
    data = run(["docker", "volume", "inspect", data_volume, "--format", "{{.Mountpoint}}"]).stdout.strip()
    helper = ["docker", "run", "--rm", "--user", "0:0", "--mount", "type=volume,source=" + data_volume + ",target=/data", "--entrypoint", "sh", os.environ.get("BUILD_IMAGE", "golang:1.27.3-bookworm"), "-c"]
    run(helper + ["chown 0:0 /data && chmod 755 /data"])
    server_config = WORK / "server-config.yaml"
    server_config.write_text(config.replace("REGISTRY: source-zot:5000", "REGISTRY: zot:5000"))
    source = json.loads((WORK / "source.json").read_text())
    source["extensions"]["events"]["sinks"][0]["address"] = "http://registry-sync:8080/v1/events/zot/zot"
    source_config = WORK / "server-zot.json"
    source_config.write_text(json.dumps(source))
    source_data = WORK / "server-zot-data"
    source_data.mkdir()
    htpasswd = WORK / "server-htpasswd"
    htpasswd.touch()
    override = WORK / "server-override.yaml"
    override.write_text('services:\n  zot:\n    image: ' + json.dumps(ZOT_IMAGE) + '\n    container_name: ' + project + '-zot\n    ports: !override ["127.0.0.1::5000"]\n    volumes: !override\n      - ' + json.dumps(str(source_config) + ':/etc/zot/config.json:ro') + '\n      - ' + json.dumps(str(source_data) + ':/var/lib/registry') + '\n      - ' + json.dumps(str(htpasswd) + ':/etc/zot/htpasswd:ro') + '\n  registry-sync:\n    image: ' + json.dumps(IMAGE) + '\n    env_file: !override\n      - ' + json.dumps(str(WORK / ".env")) + '\n    ports: !override ["127.0.0.1::8080"]\n    volumes: !override\n      - ' + json.dumps(str(server_config) + ':/etc/registry-sync/config.yaml:ro') + '\n      - ' + json.dumps(str(data) + ':/var/lib/registry-sync') + '\nnetworks:\n  default:\n    external: true\n    name: ' + PROJECT + '_default\n')
    server = ["docker", "compose", "-p", project, "--env-file", str(WORK / ".env"), "-f", str(ROOT / "deploy/compose.zot.yaml"), "-f", str(override)]
    global BASE
    previous_base = BASE
    try:
        run(server + ["up", "-d"])
        BASE = "http://" + run(server + ["port", "registry-sync", "8080"]).stdout.strip()
        wait_ready()
        metadata = json.loads(run(["docker", "inspect", project + "-registry-sync-1"]).stdout)[0]
        assert metadata["Config"]["User"] == "0:0", metadata["Config"]["User"]
        host = metadata["HostConfig"]
        caps = [cap.removeprefix("CAP_") for cap in host["CapAdd"]]
        assert host["ReadonlyRootfs"] and host["CapDrop"] == ["ALL"] and caps == ["DAC_OVERRIDE"], host
        assert "no-new-privileges:true" in host["SecurityOpt"], host
        assert run(helper + ["stat -c '%u:%g:%a' /data"]).stdout.strip() == "0:0:755"
        record("single-file Zot Compose starts from root-owned mode 0755 bind directory without chown or migrate")
        verify_zot_sync("http://" + run(server + ["port", "zot", "5000"]).stdout.strip(), "http://" + run(compose + ["port", "target-zot", "5000"]).stdout.strip())
        conflict = run(server + ["run", "--rm", "--no-deps", "registry-sync"], check=False)
        entries = [json.loads(line) for line in conflict.stdout.splitlines() if line.startswith("{")]
        assert conflict.returncode == 1 and entries[-1]["error"] == "data directory is already in use by another process", conflict.stdout
        record("second bind service rejected by directory lock with controlled diagnostic")
        run(server + ["stop", "registry-sync"])
        if ROLLBACK_IMAGE:
            import sqlite3
            def queue_snapshot(name):
                snapshot = WORK / name
                run(["docker", "cp", project + "-registry-sync-1:/var/lib/registry-sync/queue.db", str(snapshot)])
                with sqlite3.connect(snapshot) as db:
                    return db.execute("SELECT version,checksum FROM schema_migrations ORDER BY version").fetchall(), db.execute("SELECT id,source,ce_id,state FROM events ORDER BY id").fetchall()
            before = queue_snapshot("before-rollback.db")
            assert before[1], before
            rollback = WORK / "rollback-image.yaml"
            rollback.write_text("services:\n  registry-sync:\n    image: " + json.dumps(ROLLBACK_IMAGE) + "\n")
            run(server + ["-f", str(rollback), "up", "-d", "registry-sync"])
            BASE = "http://" + run(server + ["port", "registry-sync", "8080"]).stdout.strip()
            wait_ready()
            run(server + ["stop", "registry-sync"])
            assert queue_snapshot("after-rollback.db") == before
            record("old image rollback with unchanged root/capability Compose preserves schema and events")
        # Prepare the other ownership state shown in the user's screenshot.
        run(helper + ["chown -R 65532:65532 /data && chmod 700 /data"])
        assert run(helper + ["stat -c '%u:%g:%a' /data"]).stdout.strip() == "65532:65532:700"
        run(server + ["up", "-d", "registry-sync"])
        BASE = "http://" + run(server + ["port", "registry-sync", "8080"]).stdout.strip()
        wait_ready()
        assert run(helper + ["stat -c '%u:%g:%a' /data"]).stdout.strip() == "65532:65532:700"
        record("existing uid 65532 mode 0700 bind directory reopens without startup ownership changes")
    finally:
        (OUT / "server-bind.log").write_text(run(server + ["logs", "--no-color"], check=False).stdout)
        run(server + ["down", "-v", "--remove-orphans"], check=False)
        run(["docker", "volume", "rm", data_volume], check=False)
        BASE = previous_base


try:
    inspect = run(["docker", "image", "inspect", IMAGE, "--format", "{{.Id}} {{.Config.User}}" ]).stdout.strip()
    (OUT / "image.txt").write_text(inspect + "\n")
    host_port = socket.socket()
    host_port.bind(("127.0.0.1", 0))
    port = host_port.getsockname()[1]
    host_port.close()
    env_override = '    env_file: !override\n      - "' + str(WORK / ".env") + '"\n'
    (WORK / "ports.yaml").write_text('services:\n  sync:\n' + env_override + '    ports: !override\n      - "127.0.0.1:' + str(port) + ':8080"\n    volumes: !override\n      - "' + str(WORK / "config.yaml") + ':/etc/registry-sync/config.yaml:ro"\n      - queue:/var/lib/registry-sync\n')
    with (WORK / "ports.yaml").open("a") as override:
        for role in ("source", "target"):
            zot = {"distSpecVersion": "1.1.1", "storage": {"rootDirectory": "/var/lib/registry"}, "http": {"address": "0.0.0.0", "port": "5000", "compat": ["docker2s2"]}, "log": {"level": "error"}}
            if role == "source":
                zot["extensions"] = {"events": {"enable": True, "source": "zotregistry.dev", "sinks": [{"type": "http", "address": "http://sync:8080/v1/events/zot/zot", "credentials": {"token": "fixture-webhook-token"}}]}}
            zot_config = WORK / (role + ".json")
            zot_config.write_text(json.dumps(zot))
            override.write('  ' + role + '-zot:\n    image: ' + json.dumps(ZOT_IMAGE) + '\n    command: [serve, /etc/zot/config.json]\n    ports: ["127.0.0.1::5000"]\n    volumes:\n      - ' + json.dumps(str(zot_config) + ':/etc/zot/config.json:ro') + '\n')
    (WORK / ".env").write_text("REGISTRY_SYNC_IMAGE=" + IMAGE + "\nMETRICS_TOKEN=fixture-metrics-token\nADMIN_TOKEN=fixture-admin-token\nWEBHOOK_TOKEN=fixture-webhook-token\nAPI_READER_TOKEN=fixture-api-reader-token\nAPI_WRITER_TOKEN=fixture-api-writer-token\n")
    config = '''CONFIG_VERSION: 1
HTTP:
  LISTEN: ":8080"
  METRICS_TOKEN_ENV: METRICS_TOKEN
  ADMIN_TOKEN_ENV: ADMIN_TOKEN
  MAX_BODY_BYTES: 1048576
  API_CLIENTS:
    - ID: fixture-reader
      TOKEN_ENV: API_READER_TOKEN
      PERMISSIONS: ["tasks:read"]
    - ID: fixture-writer
      TOKEN_ENV: API_WRITER_TOKEN
      PERMISSIONS: ["tasks:retry"]
STORAGE:
  PATH: /var/lib/registry-sync/queue.db
WORKERS:
  SYNC: 1
  NOTIFY: 1
  TASK_TIMEOUT: 15s
  MAX_ATTEMPTS: 3
  RETRY_BASE: 1s
  RETRY_MAX: 3s
RECONCILE:
  ENABLED: false
  INTERVAL: 1s
SOURCES:
  - ID: zot
    REGISTRY: source-zot:5000
    TEST_ONLY_HTTP: true
    WEBHOOK_TOKEN_ENV: WEBHOOK_TOKEN
    EVENT_SOURCE: zotregistry.dev
    EVENT_TYPE_PREFIX: zotregistry
TARGETS:
  - ID: target
    REGISTRY: target-zot:5000
    TEST_ONLY_HTTP: true
CHANNELS: []
POLICIES:
  - ID: release
    ENABLED: true
    SOURCE: zot
    REPOSITORIES: ["team/**"]
    DESTINATIONS:
      - TARGET: target
        STRIP_PREFIX: "team/"
        PREFIX: "mirror/"
    NOTIFY: []
'''
    invalid_config = config.replace("CHANNELS: []", "CHANNELS:\n  - ID: invalid\n    TYPE: feishu")
    # Separate immutable fixtures avoid reusing a changing file across VM bind mounts.
    (WORK / "config.yaml").write_text(config)
    invalid_path = WORK / "invalid-config.yaml"
    invalid_path.write_text(invalid_config)
    unsigned_path = WORK / "unsigned-config.yaml"
    unsigned_path.write_text(config.replace("CHANNELS: []", "CHANNELS:\n  - ID: releases\n    TYPE: feishu\n    WEBHOOK_ENV: TEST_CHAT_URL"))
    with (WORK / ".env").open("a") as env:
        env.write("TEST_CHAT_URL=https://chat.fixture/hooks/private-url-fixture\n")
    invalid = run(compose + ["run", "--rm", "--no-deps", "--volume", str(invalid_path) + ":/etc/registry-sync/config.yaml:ro", "sync", "check"], check=False)
    entries = [json.loads(line) for line in invalid.stdout.splitlines() if line.startswith("{")]
    assert invalid.returncode == 1 and len(entries) == 1, invalid.stdout
    assert entries[0]["reason"] == "invalid_configuration" and entries[0]["field"] == "CHANNELS[0].WEBHOOK_ENV" and entries[0]["error"] == "required field is missing", entries
    assert "private-url-fixture" not in invalid.stdout and "fixture-webhook-token" not in invalid.stdout, invalid.stdout
    (OUT / "configuration-error.json").write_text(json.dumps(entries[0], indent=2) + "\n")
    record("deployment image reports missing webhook field without logging credential values")
    run(compose + ["run", "--rm", "--no-deps", "--volume", str(unsigned_path) + ":/etc/registry-sync/config.yaml:ro", "sync", "check"])
    record("deployment image accepts Feishu without a signing secret reference")
    run(compose + ["up", "-d", "source-zot", "target-zot"])
    endpoints = []
    for role in ("source", "target"):
        endpoint = "http://" + run(compose + ["port", role + "-zot", "5000"]).stdout.strip()
        deadline = time.monotonic() + 60
        while time.monotonic() < deadline:
            try:
                registry_request(endpoint + "/v2/")
                break
            except (OSError, urllib.error.URLError):
                time.sleep(.25)
        else:
            raise AssertionError(role + " Zot readiness timeout")
        endpoints.append(endpoint)
    run(compose + ["up", "-d", "sync"])
    BASE = "http://127.0.0.1:" + str(port)
    wait_ready()
    record("empty named volume initialized automatically without migration command")
    assert_container_security()
    record("compose service ready as uid 65532 with read-only rootfs and isolated volume")
    assert request("/metrics")[0] == 401
    status, metrics = request("/metrics", "fixture-metrics-token")
    assert status == 200
    record("metrics token enforced and Prometheus endpoint returned 200")
    if "registry_sync_queue_depth" not in metrics:
        failures.append("missing core metric registry_sync_queue_depth in current image")
        print("DEFECT missing core metric registry_sync_queue_depth", flush=True)
    else:
        record("core queue metric exported")
    verify_zot_sync(*endpoints)
    verify_public_api(*endpoints)
    deadline = time.monotonic() + 10
    while True:
        logs = run(["docker", "logs", PROJECT + "-sync-1"]).stdout
        entries = [json.loads(line) for line in logs.splitlines() if line.startswith("{")]
        results = [entry for entry in entries if entry.get("msg") == "sync_task_finished" and entry.get("state") == "succeeded" and entry.get("tag") == "v1"]
        if results:
            break
        if time.monotonic() >= deadline:
            raise AssertionError("missing committed sync result log")
        time.sleep(.25)
    result = results[-1]
    assert result["source"] == "zot" and result["repository"] == "team/probe" and result["tag"] == "v1", result
    assert result["target"] == "target" and result["target_repository"] == "mirror/probe" and result["digest"] == verified_image["target_digest"], result
    assert any(entry.get("msg") == "webhook_received" and entry.get("status") == "accepted" for entry in entries), entries
    assert any(entry.get("msg") == "sync_task_started" and entry.get("task_id") == result["task_id"] and entry.get("batch_id") == result["batch_id"] for entry in entries), entries
    assert all(token not in logs for token in ("fixture-webhook-token", "fixture-admin-token", "fixture-metrics-token", "fixture-api-reader-token", "fixture-api-writer-token")), logs
    record("Docker push logs webhook acceptance and correlated sync start/success without tokens")
    run(compose + ["restart", "sync"])
    wait_ready()
    db_check = run(compose + ["exec", "-T", "sync", "/registry-sync", "healthcheck"])
    assert db_check.returncode == 0
    record("docker compose restart retained migrated database and readiness")
    backup_container = "registry-sync-backup-" + RUN
    # Repeat backup in a retained one-shot container so the newly created file can be inspected.
    backup_dir = WORK / "backup"
    backup_dir.mkdir()
    backup_dir.chmod(0o777)
    run(["docker", "create", "--name", backup_container, "--read-only", "--user", "65532:65532", "--tmpfs", "/tmp:mode=1777,size=32m", "--mount", "type=volume,source=" + PROJECT + "_queue,target=/var/lib/registry-sync", "--mount", "type=bind,source=" + str(WORK / "config.yaml") + ",target=/etc/registry-sync/config.yaml,readonly", "--mount", "type=bind,source=" + str(backup_dir) + ",target=/backup", "--env-file", str(WORK / ".env"), "-e", "REGISTRY_SYNC_CONFIG=/etc/registry-sync/config.yaml", IMAGE, "backup", "/backup/backup.db"])
    run(["docker", "start", "-a", backup_container])
    copied = backup_dir / "backup.db"
    mode = oct(stat.S_IMODE(copied.stat().st_mode))
    assert mode == "0o600", mode
    # Native Linux keeps the container UID on bind files; Docker copies for the host user.
    copied = WORK / "backup-inspect.db"
    run(["docker", "cp", backup_container + ":/backup/backup.db", str(copied)])
    import sqlite3
    with sqlite3.connect(copied) as db:
        integrity = db.execute("PRAGMA integrity_check").fetchone()[0]
        version = db.execute("SELECT max(version) FROM schema_migrations").fetchone()[0]
        assert db.execute("SELECT count(*) FROM reconcile_runs").fetchone()[0] == 0
    assert integrity == "ok" and version is not None, (integrity, version)
    record("backup output mode 0600 and SQLite integrity/schema verified")
    record("webhook-only container sync and restart never start reconciliation")
    shutil.copy2(copied, OUT / "backup.db")
    run(compose + ["stop", "sync"])
    restore_dir = WORK / "restored-data"
    restore_dir.mkdir()
    restore_dir.chmod(0o777)
    shutil.copy2(copied, restore_dir / "queue.db")
    (restore_dir / "queue.db").chmod(0o666)
    restore_config = WORK / "restore.yaml"
    restore_config.write_text(config.replace("/var/lib/registry-sync/queue.db", "/restore/queue.db"))
    restore_port_sock = socket.socket()
    restore_port_sock.bind(("127.0.0.1", 0))
    restore_port = restore_port_sock.getsockname()[1]
    restore_port_sock.close()
    run(["docker", "run", "-d", "--name", RESTORE_CONTAINER, "--network", PROJECT + "_default", "--user", "65532:65532", "--read-only", "--tmpfs", "/tmp:mode=1777,size=32m", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "-p", "127.0.0.1:" + str(restore_port) + ":8080", "--mount", "type=bind,source=" + str(restore_dir) + ",target=/restore", "--mount", "type=bind,source=" + str(restore_config) + ",target=/etc/registry-sync/config.yaml,readonly", "--env-file", str(WORK / ".env"), "-e", "REGISTRY_SYNC_CONFIG=/etc/registry-sync/config.yaml", IMAGE])
    BASE = "http://127.0.0.1:" + str(restore_port)
    wait_ready()
    run(["docker", "exec", RESTORE_CONTAINER, "/registry-sync", "healthcheck"])
    record("stopped source service, restored backup into isolated bind directory, and recovered readiness")
    verify_server_bind_compose(config)
except Exception as exc:
    failures.append(str(exc))
    print("FAIL " + str(exc), flush=True)
finally:
    for role in ("source", "target"):
        (OUT / (role + "-zot.log")).write_text(run(compose + ["logs", "--no-color", role + "-zot"], check=False).stdout)
    restored_logs = run(["docker", "logs", RESTORE_CONTAINER], check=False).stdout
    if restored_logs:
        (OUT / "restore.log").write_text(restored_logs)
    logs = run(["docker", "logs", PROJECT + "-sync-1"], check=False).stdout
    (OUT / "service.log").write_text(logs)
    run(["docker", "rm", "-f", RESTORE_CONTAINER], check=False)
    run(["docker", "rm", "-f", "registry-sync-backup-" + RUN], check=False)
    run(compose + ["down", "-v", "--remove-orphans"], check=False)
    for image in PUSH_IMAGES:
        run(["docker", "image", "rm", image], check=False)
    report = {"image": IMAGE, "image_id": (OUT / "image.txt").read_text().strip() if (OUT / "image.txt").exists() else None, "passed": passed, "failures": failures, "zot_image": ZOT_IMAGE, "rollback_image": ROLLBACK_IMAGE, "verified_image": verified_image, "external_registries": "isolated local Zot source and target; no cloud services", "chat_notifications": "not configured"}
    (OUT / "report.json").write_text(json.dumps(report, indent=2) + "\n")
    shutil.rmtree(WORK, ignore_errors=True)
    print("Evidence: " + str(OUT), flush=True)

if failures:
    raise SystemExit(1)
