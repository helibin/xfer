#!/usr/bin/env python3
"""Run each clipboard verification block against private, isolated local Zot registries."""
import base64
import hashlib
import json
import os
from pathlib import Path
import pty
import select
import subprocess
import sys
import tempfile
import time
from urllib.parse import urljoin
import urllib.request
import uuid

blocks = json.loads(Path(sys.argv[1]).read_text())
out = Path(sys.argv[2]).resolve()
image = 'ghcr.io/project-zot/zot-linux-amd64:v2.1.23'
network = 'xfer-digest-' + uuid.uuid4().hex[:10]
containers = []
auth = 'Basic ' + base64.b64encode(b'fixture-user:fixture-pass').decode()
media = 'application/vnd.oci.image.manifest.v1+json'


def command(args):
    return subprocess.check_output(args, text=True).strip()


def request(method, url, body=None, headers=None):
    req = urllib.request.Request(url, data=body, headers={'Authorization': auth, **(headers or {})}, method=method)
    with urllib.request.urlopen(req, timeout=10) as response:
        return response.status, dict(response.headers), response.read()


def digest(data):
    return 'sha256:' + hashlib.sha256(data).hexdigest()


def put(base, ref, doc):
    raw = json.dumps(doc, separators=(',', ':')).encode()
    assert request('PUT', base + '/v2/public/smoke/manifests/' + ref, raw, {'Content-Type': doc['mediaType']})[0] == 201
    return {'mediaType': doc['mediaType'], 'digest': digest(raw), 'size': len(raw)}


# Same OCI fixture shape as apps/sync/tests/e2e/run.py:multiarch; no service or cloud writes.
def seed(base, revision, single=False):
    children = []
    for arch in ('amd64', 'arm64'):
        cfg = json.dumps({'architecture': arch, 'os': 'linux', 'rootfs': {'type': 'layers', 'diff_ids': []}, 'config': {'Labels': {'fixture_revision': revision}}}, separators=(',', ':')).encode()
        _, headers, _ = request('POST', base + '/v2/public/smoke/blobs/uploads/')
        location = urljoin(base, headers['Location'])
        assert request('PUT', location + ('&' if '?' in location else '?') + 'digest=' + digest(cfg), cfg, {'Content-Type': 'application/octet-stream'})[0] == 201
        doc = {'schemaVersion': 2, 'mediaType': media, 'config': {'mediaType': 'application/vnd.oci.image.config.v1+json', 'digest': digest(cfg), 'size': len(cfg)}, 'layers': []}
        descriptor = put(base, digest(json.dumps(doc, separators=(',', ':')).encode()), doc)
        descriptor['platform'] = {'architecture': arch, 'os': 'linux'}
        children.append(descriptor)
        if single:
            return put(base, 'v1', doc)['digest']
    return put(base, 'v1', {'schemaVersion': 2, 'mediaType': 'application/vnd.oci.image.index.v1+json', 'manifests': children})['digest']


def verify(script, config, log):
    config.mkdir()
    (config / 'config.json').write_text('{}')
    # Keep the installed tool available without importing any real login state.
    plugin = Path.home() / '.docker/cli-plugins/docker-buildx'
    if plugin.exists():
        (config / 'cli-plugins').mkdir()
        (config / 'cli-plugins/docker-buildx').symlink_to(plugin.resolve())
    master, slave = pty.openpty()
    process = subprocess.Popen(['sh', '-c', script], stdin=slave, stdout=slave, stderr=slave, env={**os.environ, 'DOCKER_CONFIG': str(config)})
    os.close(slave)
    output, handled = b'', 0
    deadline = time.monotonic() + 60
    try:
        while time.monotonic() < deadline:
            if select.select([master], [], [], .2)[0]:
                try:
                    chunk = os.read(master, 65536)
                except OSError:
                    break
                if not chunk:
                    break
                output += chunk
                text = output.decode(errors='replace')
                prompts = text.count('Username:') + text.count('Password:')
                if prompts > handled:
                    os.write(master, b'fixture-user\n' if handled % 2 == 0 else b'fixture-pass\n')
                    handled += 1
            if process.poll() is not None:
                # Drain the final PASS / FAIL before the PTY closes.
                while select.select([master], [], [], .1)[0]:
                    try:
                        output += os.read(master, 65536)
                    except OSError:
                        break
                break
        else:
            process.kill()
            raise AssertionError('interactive login timeout')
        code = process.wait(timeout=5)
    finally:
        os.close(master)
    text = output.decode(errors='replace')
    log.write_text(script + '\n' + text + f'\n[exit {code}]\n')
    return code, text, json.loads((config / 'config.json').read_text())


with tempfile.TemporaryDirectory(prefix='xfer-digest-guide-') as directory:
    root = Path(directory)
    # Internal bridges in this Docker do not publish ports for host-side buildx.
    command(['docker', 'network', 'create', network])
    try:
        (root / 'htpasswd').write_text(command(['docker', 'run', '--rm', '--pull', 'never', '--network', 'none', 'httpd:2.4-alpine', 'htpasswd', '-Bbn', 'fixture-user', 'fixture-pass']) + '\n')
        (root / 'zot.json').write_text(json.dumps({'distSpecVersion': '1.1.1', 'storage': {'rootDirectory': '/var/lib/registry'}, 'http': {'address': '0.0.0.0', 'port': '5000', 'auth': {'htpasswd': {'path': '/etc/zot/htpasswd'}}}, 'log': {'level': 'error'}}))
        endpoints = {}
        for role in ('hub', 'tcr', 'acr'):
            name = network + '-' + role
            containers.append(name)
            command(['docker', 'run', '-d', '--pull', 'never', '--name', name, '--network', network, '-p', '127.0.0.1::5000', '--mount', f'type=bind,source={root / "zot.json"},target=/etc/zot/config.json,readonly', '--mount', f'type=bind,source={root / "htpasswd"},target=/etc/zot/htpasswd,readonly', image, 'serve', '/etc/zot/config.json'])
            endpoints[role] = 'http://' + command(['docker', 'port', name, '5000/tcp'])
            deadline = time.monotonic() + 30
            while True:
                try:
                    assert request('GET', endpoints[role] + '/v2/')[0] == 200
                    break
                except OSError:
                    assert time.monotonic() < deadline, 'local Zot unavailable'
                    time.sleep(.2)
        expected = seed(endpoints['hub'], 'equal')
        for target in ('tcr', 'acr'):
            script = blocks['sync-verify-' + target]
            for role in ('hub', target):
                script = script.replace(role + '.example.invalid', endpoints[role].removeprefix('http://'))
            assert (('acr' if target == 'tcr' else 'tcr') + '.example.invalid') not in script
            for case in ('equal-index', 'different-index', 'child-vs-index', 'equal-manifest'):
                if case == 'equal-manifest':
                    expected = seed(endpoints['hub'], 'single', single=True)
                    actual = seed(endpoints[target], 'single', single=True)
                else:
                    expected = seed(endpoints['hub'], 'equal')
                    actual = seed(endpoints[target], 'different' if case == 'different-index' else 'equal', single=case == 'child-vs-index')
                code, text, login = verify(script, root / (target + '-' + case), out / f'{target}-{case}.log')
                should_match = case.startswith('equal-')
                assert code == (0 if should_match else 1), (case, code, text)
                assert ('PASS:' if should_match else 'FAIL:') in text, text
                assert expected in text and actual in text, text
                assert set(login['auths']) == {endpoints[role].removeprefix('http://') for role in ('hub', target)}, login['auths'].keys()
                print(f'PASS {target} {case}: fresh private source/target logins only; exit {code}; source {expected}; target {actual}', flush=True)
        print('PASS both exact clipboard blocks run independently with local hostname substitutions only; real Docker/buildx and OCI manifest/index responses, no cloud credentials or public writes', flush=True)
    finally:
        for name in containers:
            subprocess.run(['docker', 'rm', '-f', name], check=True, stdout=subprocess.DEVNULL)
        subprocess.run(['docker', 'network', 'rm', network], check=True, stdout=subprocess.DEVNULL)
        print('PASS removed disposable registry containers and dedicated network', flush=True)
