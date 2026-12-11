#!/usr/bin/env python3
"""Run page-provided Sync config in a disposable, egress-isolated Compose project."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import uuid
import re

page = sys.argv[1]
if len(sys.argv) > 2:
    blocks = json.loads(Path(sys.argv[2]).read_text())
else:
    response = json.loads(subprocess.check_output([
        os.environ.get('ORCA_CLI_COMMAND', 'orca'), 'eval', '--page', page,
        '--expression', 'JSON.stringify(Object.fromEntries(["sync-build","sync-env","sync-config","sync-compose","sync-http-env","sync-http-config"].map(id=>[id,document.getElementById(id).textContent])))', '--json',
    ]))
    assert response['ok'], response
    blocks = json.loads(response['result']['result'])
assert 'hub.example.invalid' in blocks['sync-config'] and 'CHANGE_ME_HUB_TOKEN' in blocks['sync-env']
assert not re.search(r'^(ADMIN_TOKEN|METRICS_TOKEN)=', blocks['sync-env'], re.M)
assert not re.search(r'^\s*(ADMIN_TOKEN_ENV|METRICS_TOKEN_ENV):', blocks['sync-config'], re.M)
assert not any(token in blocks[key] for key in ['sync-env', 'sync-config'] for token in ['ADMIN_TOKEN', 'METRICS_TOKEN', 'NOVA_STACK_API_TOKEN', 'HARBOR_TOKEN', 'ZOT_TOKEN'])
project = 'xfer-guide-' + uuid.uuid4().hex[:12]
with tempfile.TemporaryDirectory(prefix='xfer-sync-public-') as directory:
    root = Path(directory)
    subprocess.run(['sh', '-ec', blocks['sync-build']], cwd=root, check=True)
    print('PASS page HTTP image archive download, SHA256 verification, docker load and architecture inspection', flush=True)
    bad_download = re.sub(r'http://(?:127\.0\.0\.1|localhost):\d+', 'http://127.0.0.1:1', blocks['sync-build'])
    failed = subprocess.run(['sh', '-ec', bad_download], cwd=root, capture_output=True, text=True)
    assert failed.returncode != 0 and 'linux/amd64' not in failed.stdout, failed
    print('PASS failed archive download stops the command before docker load or successful architecture inspection', flush=True)
    for key, filename in [('sync-env', '.env'), ('sync-config', 'config.yaml'), ('sync-compose', 'compose.yaml')]:
        (root / filename).write_text(blocks[key])
    # Preserve the example service/config; isolate egress and avoid binding any host port.
    (root / 'isolation.yaml').write_text('services:\n  xfer-sync:\n    ports: !reset []\nnetworks:\n  default:\n    internal: true\n')
    base = ['docker', 'compose', '-p', project, '--env-file', '.env', '-f', 'compose.yaml', '-f', 'isolation.yaml']
    def compose(*args):
        return subprocess.check_output(base + list(args), cwd=root, text=True).strip()
    def probe(path, token=None, expected=200):
        args = ['docker', 'run', '--rm', '--pull', 'never', '--network', project + '_default', 'busybox:latest', 'wget', '-S', '-O', '-']
        if token:
            args += ['--header', 'Authorization: Bearer ' + token]
        result = subprocess.run(args + ['http://xfer-sync:8080' + path], capture_output=True, text=True)
        assert f' {expected} ' in result.stderr, (path, result.returncode, result.stderr)
        assert result.returncode == (0 if expected < 400 else 1), (path, result.returncode, result.stderr)
        print(f'PASS isolated HTTP {path}: {expected} (probe exit {result.returncode})', flush=True)
    def enable(text, keys):
        for key in keys:
            text, count = re.subn(r'(?m)^(\s*)# (' + re.escape(key) + r':.*)$', r'\1\2', text)
            assert count, key
        return text
    def check_case(name, config, values, field=None):
        (root / 'config.yaml').write_text(config)
        (root / '.env').write_text(blocks['sync-env'] + '\n' + blocks['sync-http-env'] + '\n' + '\n'.join(k + '=' + v for k, v in values.items()) + '\n')
        result = subprocess.run(base + ['run', '--pull', 'never', '--rm', '--no-deps', 'xfer-sync', 'check'], cwd=root, capture_output=True, text=True)
        if field:
            assert result.returncode == 1 and 'invalid_configuration' in result.stdout and '"field":"' + field + '"' in result.stdout, (name, result)
        else:
            assert result.returncode == 0, (name, result)
        print(f'PASS {name}: check exit {result.returncode}' + (f', field {field}' if field else ''), flush=True)
    def webhook(provider, token, expected):
        fixture = json.loads((Path(__file__).resolve().parents[2] / 'sync/contracts/fixtures' / ('harbor-v2.14.0-default-tag.json' if provider == 'harbor' else 'zot-v2.1.23-binary.json')).read_text())
        if provider == 'zot':
            fixture['headers']['Ce-Source'] = 'https://hub.example.invalid'
        args = ['docker', 'run', '--rm', '--pull', 'never', '--network', project + '_default', 'busybox:latest', 'wget', '-S', '-O', '-', '--header', 'Authorization: Bearer ' + token]
        for name, value in fixture['headers'].items():
            args += ['--header', name + ': ' + value]
        result = subprocess.run(args + ['--post-data', json.dumps(fixture['body']), 'http://xfer-sync:8080/v1/events/' + provider + '/hub'], capture_output=True, text=True)
        assert f' {expected} ' in result.stderr and result.returncode == (0 if expected == 202 else 1), result
        assert ('accepted' if expected == 202 else 'unauthorized') in (result.stdout + result.stderr).lower(), result
        print(f'PASS {provider} inherited HUB_TOKEN {"accepted" if expected == 202 else "wrong token rejected"}: HTTP {expected}, probe exit {result.returncode}', flush=True)
    try:
        compose('config', '--quiet')
        print('PASS page Compose/config/.env extracted; isolated Compose config valid', flush=True)
        compose('run', '--pull', 'never', '--rm', '--no-deps', 'xfer-sync', 'check')
        print('PASS pinned local candidate image container check; public pull not asserted', flush=True)
        compose('up', '--pull', 'never', '-d', '--wait', '--wait-timeout', '60')
        print('PASS isolated Compose startup and healthy state', flush=True)
        compose('exec', '-T', 'xfer-sync', '/registry-sync', 'healthcheck')
        for endpoint in ['live', 'ready']:
            compose('exec', '-T', '-e', f'REGISTRY_SYNC_HEALTH_URL=http://127.0.0.1:8080/health/{endpoint}', 'xfer-sync', '/registry-sync', 'healthcheck')
            print(f'PASS /health/{endpoint} HTTP200 via in-container healthcheck', flush=True)
        container = compose('ps', '-q', 'xfer-sync')
        details = json.loads(subprocess.check_output(['docker', 'inspect', container]))[0]
        assert details['State']['Health']['Status'] == 'healthy'
        print('PASS running image ' + details['Config']['Image'], flush=True)
        probe('/health/live')
        probe('/health/ready')
        probe('/metrics', expected=404)
        probe('/v1/batches', expected=404)
        # Environment injection by itself does not register HTTP routes.
        tokens = {'ADMIN_TOKEN': 'fixture-admin', 'METRICS_TOKEN': 'fixture-metrics', 'NOVA_STACK_API_TOKEN': 'fixture-client'}
        (root / '.env').write_text(blocks['sync-env'] + '\n' + '\n'.join(k + '=' + v for k, v in tokens.items()) + '\n')
        compose('up', '--pull', 'never', '-d', '--force-recreate', '--wait', '--wait-timeout', '60')
        probe('/metrics', expected=404)
        probe('/v1/batches', expected=404)
        print('PASS secrets in .env alone leave routes disabled', flush=True)
        # Merge only the optional HTTP fields; retain the complete default files.
        original = blocks['sync-config'].replace('  MAX_BODY_BYTES: 1048576', '  MAX_BODY_BYTES: 1048576\n' + blocks['sync-http-config'])
        for key, variable in [('ADMIN_TOKEN_ENV', 'ADMIN_TOKEN'), ('METRICS_TOKEN_ENV', 'METRICS_TOKEN')]:
            config = enable(original, [key])
            check_case(key + ' enabled', config, {variable: tokens[variable]})
            check_case(key + ' missing', config, {}, 'HTTP.' + key)
            check_case(key + ' empty', config, {variable: ''}, 'HTTP.' + key)
        enabled_http = enable(original, ['ADMIN_TOKEN_ENV', 'METRICS_TOKEN_ENV'])
        check_case('duplicate admin/event token rejected', enabled_http, {'ADMIN_TOKEN': 'CHANGE_ME_HUB_TOKEN', 'METRICS_TOKEN': tokens['METRICS_TOKEN']}, 'SOURCES[0].PROVIDERS[0].WEBHOOK_TOKEN_ENV')
        check_case('duplicate metrics/event token rejected', enabled_http, {'ADMIN_TOKEN': tokens['ADMIN_TOKEN'], 'METRICS_TOKEN': 'CHANGE_ME_HUB_TOKEN'}, 'SOURCES[0].PROVIDERS[0].WEBHOOK_TOKEN_ENV')
        check_case('duplicate admin/metrics token rejected', enabled_http, {'ADMIN_TOKEN': tokens['METRICS_TOKEN'], 'METRICS_TOKEN': tokens['METRICS_TOKEN']}, 'HTTP.ADMIN_TOKEN_ENV')
        check_case('admin and metrics enabled with distinct secrets', enabled_http, tokens)
        compose('up', '--pull', 'never', '-d', '--force-recreate', '--wait', '--wait-timeout', '60')
        probe('/metrics', expected=401)
        probe('/metrics', tokens['METRICS_TOKEN'])
        probe('/v1/batches', expected=401)
        probe('/v1/batches', tokens['ADMIN_TOKEN'])
        probe('/v1/batches', tokens['METRICS_TOKEN'], expected=401)
        # Uncomment exactly the four documented API list lines, retaining YAML indentation.
        api = original.replace('  # API_CLIENTS:', '  API_CLIENTS:').replace('  #   - ID: nova-stack', '    - ID: nova-stack').replace('  #     TOKEN_ENV:', '      TOKEN_ENV:').replace('  #     PERMISSIONS:', '      PERMISSIONS:')
        check_case('API client read-only without admin', api, {'NOVA_STACK_API_TOKEN': tokens['NOVA_STACK_API_TOKEN']})
        check_case('API client missing', api, {}, 'HTTP.API_CLIENTS[0].TOKEN_ENV')
        check_case('duplicate API client/event token rejected', api, {'NOVA_STACK_API_TOKEN': 'CHANGE_ME_HUB_TOKEN'}, 'HTTP.API_CLIENTS[0].TOKEN_ENV')
        (root / 'config.yaml').write_text(api)
        (root / '.env').write_text(blocks['sync-env'] + '\nNOVA_STACK_API_TOKEN=' + tokens['NOVA_STACK_API_TOKEN'] + '\n')
        compose('up', '--pull', 'never', '-d', '--force-recreate', '--wait', '--wait-timeout', '60')
        probe('/metrics', expected=404)
        probe('/v1/batches', expected=401)
        probe('/v1/batches', tokens['NOVA_STACK_API_TOKEN'])
        probe('/v1/batches', tokens['ADMIN_TOKEN'], expected=401)
        private = enable(original, ['USERNAME_ENV', 'PASSWORD_ENV'])
        credentials = {prefix + suffix: 'fixture-' + prefix.lower() + suffix.lower() for prefix in ['HUB', 'ACR', 'TCR'] for suffix in ['_USERNAME', '_PASSWORD']}
        check_case('all three private credential pairs', private, credentials)
        for prefix, field in [('HUB', 'SOURCES[0]'), ('ACR', 'TARGETS[0]'), ('TCR', 'TARGETS[1]')]:
            for suffix in ['USERNAME', 'PASSWORD']:
                check_case(prefix + ' missing ' + suffix, private, {k: v for k, v in credentials.items() if k != prefix + '_' + suffix}, field + '.' + suffix + '_ENV')
        # Enable the documented Zot entry; neither provider gets a token override.
        zot = blocks['sync-config'].replace('      # - TYPE: zot', '      - TYPE: zot').replace('      #   ', '        ')
        check_case('Harbor and Zot inherit source HUB_TOKEN', zot, {})
        compose('up', '--pull', 'never', '-d', '--force-recreate', '--wait', '--wait-timeout', '60')
        for provider in ['harbor', 'zot']:
            webhook(provider, 'fixture-wrong-token', 401)
            webhook(provider, 'CHANGE_ME_HUB_TOKEN', 202)
        probe('/metrics', expected=404)
        probe('/v1/batches', expected=404)
        start, end = original.index('# CHANNELS:'), original.index('POLICIES:')
        notice = original[:start] + re.sub(r'(?m)^# ?', '', original[start:end]) + original[end:]
        notice = enable(notice, ['NOTIFY'])
        urls = {'FEISHU_WEBHOOK_URL': 'https://feishu.example.invalid/hook/fixture', 'FEISHU_SIGNING_SECRET': 'fixture-feishu-signing', 'DINGTALK_WEBHOOK_URL': 'https://dingtalk.example.invalid/hook/fixture', 'DINGTALK_SIGNING_SECRET': 'fixture-dingtalk-signing'}
        check_case('both signed notification channels', notice, urls)
        for variable, field in [('FEISHU_WEBHOOK_URL', 'CHANNELS[0].WEBHOOK_ENV'), ('FEISHU_SIGNING_SECRET', 'CHANNELS[0].SIGNING_SECRET_ENV'), ('DINGTALK_WEBHOOK_URL', 'CHANNELS[1].WEBHOOK_ENV'), ('DINGTALK_SIGNING_SECRET', 'CHANNELS[1].SIGNING_SECRET_ENV')]:
            check_case(variable + ' missing', notice, {k: v for k, v in urls.items() if k != variable}, field)
        unsigned = notice.replace('    SIGNING_SECRET_ENV: FEISHU_SIGNING_SECRET\n', '')
        check_case('unsigned Feishu allowed when field omitted', unsigned, {k: v for k, v in urls.items() if k != 'FEISHU_SIGNING_SECRET'})
        check_case('unsigned DingTalk rejected', notice.replace('    SIGNING_SECRET_ENV: DINGTALK_SIGNING_SECRET\n', ''), urls, 'CHANNELS[1].SIGNING_SECRET_ENV')
    finally:
        compose('down', '--volumes', '--remove-orphans')
        print('PASS removed only disposable project ' + project, flush=True)
