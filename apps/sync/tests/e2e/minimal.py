#!/usr/bin/env python3
"""Only HUB_TOKEN: real isolated Zot delivery/copy, plus Harbor HTTP fixtures.

Never connects to cloud registries. Harbor payload replay is not a real Harbor UI test.
"""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
import time
import base64
from urllib.parse import urljoin, urlparse
import uuid

ROOT = Path(__file__).resolve().parents[2]
IMAGE = os.environ.get('REGISTRY_SYNC_TEST_IMAGE', 'xfer-sync:1.3.2-local.20261210.1')
OUT = Path(os.environ['REGISTRY_SYNC_EVIDENCE_DIR']).resolve()
OUT.mkdir(parents=True, exist_ok=True)
project = 'xfer-minimal-' + uuid.uuid4().hex[:10]
token = 'isolated-minimal-webhook'
probe_container = ''
http_probe = '''const fs=require('node:fs');const p=JSON.parse(fs.readFileSync(0,'utf8'));(async()=>{const r=await fetch(p.url,{method:p.method,headers:p.headers,body:p.body===null?undefined:Buffer.from(p.body,'base64'),signal:AbortSignal.timeout(5000)});console.log(JSON.stringify({status:r.status,headers:Object.fromEntries(r.headers),body:Buffer.from(await r.arrayBuffer()).toString('base64')}))})().catch(e=>{console.error(e);process.exit(1)})'''


def request(url, body=None, auth=None, content_type='application/json', method=None, with_headers=False):
    headers = {'Content-Type': content_type, 'Accept': 'application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json'}
    if auth is not None:
        headers['Authorization'] = 'Bearer ' + auth
    payload = {'url': url, 'method': method or ('GET' if body is None else 'POST'), 'headers': headers,
               'body': None if body is None else base64.b64encode(body).decode()}
    response = subprocess.run(['docker', 'exec', '-i', probe_container, 'node', '-e', http_probe],
                              input=json.dumps(payload), capture_output=True, text=True, check=True, timeout=15)
    data = json.loads(response.stdout)
    result = (data['status'], base64.b64decode(data['body']))
    return (*result, data['headers']) if with_headers else result


with tempfile.TemporaryDirectory(prefix='xfer-sync-minimal-') as directory:
    work = Path(directory)
    compose = ['docker', 'compose', '-p', project, '-f', str(work / 'compose.json')]

    def run(args, ok=True):
        result = subprocess.run(args, capture_output=True, text=True, timeout=120)
        with (OUT / 'commands.log').open('a') as log:
            log.write('$ ' + ' '.join(map(str, args)) + '\n' + result.stdout + result.stderr + f'\nexit={result.returncode}\n')
        if ok:
            assert result.returncode == 0, result.stdout + result.stderr
        return result

    cfg = '''CONFIG_VERSION: 1
HTTP: {LISTEN: ':8080', MAX_BODY_BYTES: 1048576}
STORAGE: {PATH: /var/lib/registry-sync/queue.db}
WORKERS: {SYNC: 1, NOTIFY: 1, TASK_TIMEOUT: 30s, MAX_ATTEMPTS: 3, RETRY_BASE: 1s, RETRY_MAX: 3s}
RECONCILE: {ENABLED: false, INTERVAL: 1m}
SOURCES:
  - ID: hub
    REGISTRY: source:5000
    TEST_ONLY_HTTP: true
    WEBHOOK_TOKEN_ENV: HUB_TOKEN
    PROVIDERS: [{TYPE: zot, EVENT_SOURCE: 'https://hub.fixture', EVENT_TYPE_PREFIX: zotregistry}, {TYPE: harbor}]
TARGETS: [{ID: mirror, REGISTRY: 'target:5000', TEST_ONLY_HTTP: true}]
POLICIES:
  - {ID: public-copy, ENABLED: true, SOURCE: hub, REPOSITORIES: ['public/**'], TAGS_INCLUDE: ['*'], DESTINATIONS: [{TARGET: mirror}]}
'''
    (work / 'config.yaml').write_text(cfg)
    services = {}
    for role in ['source', 'target']:
        zot = {'distSpecVersion': '1.1.1', 'storage': {'rootDirectory': '/var/lib/registry'}, 'http': {'address': '0.0.0.0', 'port': '5000', 'compat': ['docker2s2']}, 'log': {'level': 'info'}}
        if role == 'source':
            zot['extensions'] = {'events': {'enable': True, 'source': 'https://hub.fixture', 'typePrefix': 'zotregistry', 'sinks': [{'type': 'http', 'address': 'http://sync:8080/v1/events/zot/hub', 'credentials': {'token': token}}]}}
        path = work / f'{role}.json'
        path.write_text(json.dumps(zot))
        services[role] = {'image': 'ghcr.io/project-zot/zot-linux-amd64:v2.1.23', 'pull_policy': 'never', 'command': ['serve', '/etc/zot/config.json'], 'volumes': [f'{path}:/etc/zot/config.json:ro']}
    services['probe'] = {'image': 'node:22-bookworm-slim', 'pull_policy': 'never', 'command': ['sleep', 'infinity'], 'read_only': True, 'cap_drop': ['ALL'], 'security_opt': ['no-new-privileges:true']}
    services['sync'] = {'image': IMAGE, 'pull_policy': 'never', 'environment': {'REGISTRY_SYNC_CONFIG': '/etc/registry-sync/config.yaml', 'HUB_TOKEN': token}, 'volumes': [f'{work / "config.yaml"}:/etc/registry-sync/config.yaml:ro', 'queue:/var/lib/registry-sync'], 'read_only': True, 'tmpfs': ['/tmp:mode=1777,size=32m'], 'cap_drop': ['ALL'], 'security_opt': ['no-new-privileges:true'], 'healthcheck': {'test': ['CMD', '/registry-sync', 'healthcheck'], 'interval': '1s', 'timeout': '3s', 'retries': 30}}
    (work / 'compose.json').write_text(json.dumps({'services': services, 'networks': {'default': {'internal': True}}, 'volumes': {'queue': {}}}))
    try:
        run(compose + ['config', '--quiet'])
        run(compose + ['up', '-d', '--wait', '--wait-timeout', '60'])
        probe_container = run(compose + ['ps', '-q', 'probe']).stdout.strip()
        endpoints = {'source': 'http://source:5000', 'target': 'http://target:5000', 'sync': 'http://sync:8080'}
        base = endpoints['sync']
        assert request(base + '/health/ready')[0] == 200
        for route in ['/metrics', '/v1/batches', '/v1/batches/7']:
            for auth in [None, token, 'wrong']:
                assert request(base + route, auth=auth)[0] == 404, route
        for provider in ['zot', 'harbor']:
            for auth in [None, 'wrong']:
                assert request(base + '/v1/events/' + provider + '/hub', b'{}', auth)[0] == 401
        print('PASS only HUB_TOKEN starts; omitted metrics/admin are 404 even with webhook token; wrong/no webhook token are 401', flush=True)
        container = run(compose + ['ps', '-q', 'sync']).stdout.strip()
        env = json.loads(run(['docker', 'inspect', container]).stdout)[0]['Config']['Env']
        assert not any(value.startswith(('ADMIN_TOKEN=', 'METRICS_TOKEN=')) for value in env)
        # Publish a valid scratch OCI image entirely within the internal network.
        config_blob = json.dumps({'architecture': 'amd64', 'os': 'linux', 'rootfs': {'type': 'layers', 'diff_ids': []}, 'config': {'Labels': {'probe': project}}}).encode()
        config_digest = 'sha256:' + hashlib.sha256(config_blob).hexdigest()
        status, _, headers = request(endpoints['source'] + '/v2/public/probe/blobs/uploads/', b'', method='POST', with_headers=True)
        assert status == 202, status
        location = urljoin(endpoints['source'], headers['location'])
        assert urlparse(location).netloc == 'source:5000', location
        status, _ = request(location + ('&' if '?' in location else '?') + 'digest=' + config_digest, config_blob, content_type='application/octet-stream', method='PUT')
        assert status == 201, status
        manifest = json.dumps({'schemaVersion': 2, 'mediaType': 'application/vnd.oci.image.manifest.v1+json', 'config': {'mediaType': 'application/vnd.oci.image.config.v1+json', 'digest': config_digest, 'size': len(config_blob)}, 'layers': []}).encode()
        status, _ = request(endpoints['source'] + '/v2/public/probe/manifests/v1', manifest, content_type='application/vnd.oci.image.manifest.v1+json', method='PUT')
        assert status == 201, status
        source_manifest = request(endpoints['source'] + '/v2/public/probe/manifests/v1')[1]
        digest = 'sha256:' + hashlib.sha256(source_manifest).hexdigest()
        deadline = time.monotonic() + 45
        while time.monotonic() < deadline:
            status, target_manifest = request(endpoints['target'] + '/v2/public/probe/manifests/v1')
            if status == 200 and target_manifest == source_manifest:
                break
            time.sleep(.2)
        else:
            raise AssertionError('real Zot webhook did not produce matching target manifest')
        print('PASS real Zot 2.1.23 configured HTTP sink delivered and copied manifest ' + digest, flush=True)
        assert request(endpoints['target'] + '/v2/public/probe/blobs/' + config_digest)[1] == config_blob
        # Replay both first-party Harbor formats against the real candidate HTTP server.
        for kind in ['default', 'cloudevents']:
            fixture = json.loads((ROOT / f'contracts/fixtures/harbor-v2.14.0-{kind}-tag.json').read_text())
            body = fixture['body']
            data = body['event_data'] if kind == 'default' else body['data']
            data['repository'].update({'name': 'probe', 'namespace': 'public', 'repo_full_name': 'public/probe'})
            data['resources'] = [{'digest': digest, 'tag': 'v1', 'resource_url': 'source:5000/public/probe:v1'}]
            if kind == 'cloudevents':
                body['id'] = project
            status, response = request(base + '/v1/events/harbor/hub', json.dumps(body).encode(), token, fixture['headers']['Content-Type'])
            assert status == 202, (kind, status, response)
            print(f'PASS Harbor 2.14 {kind} HTTP fixture accepted (not a real Harbor deployment)', flush=True)
        time.sleep(.5)
        logs = run(compose + ['logs', '--no-color', 'sync']).stdout
        assert 'sync_task_finished' in logs and 'webhook_received' in logs
        (OUT / 'sync.log').write_text(logs.replace(token, '[redacted]'))
        (OUT / 'summary.json').write_text(json.dumps({'image': IMAGE, 'manifest_digest': digest, 'only_secret': 'HUB_TOKEN', 'zot': 'real isolated Zot 2.1.23 source/target', 'harbor': 'HTTP fixture replay only', 'cloud_writes': False}, indent=2))
    finally:
        run(compose + ['logs', '--no-color'], ok=False)
        run(compose + ['down', '--volumes', '--remove-orphans'], ok=False)
