#!/usr/bin/env python3
"""Real CLI, PTY init, local curl release and loopback SSH/SFTP acceptance.

Uses only the standard library. Official qshell network checks are opt-in via
--proxy and use that already configured proxy without adding credentials.
"""
import argparse
import base64
from functools import partial
import hashlib
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
import json
import os
import platform
from pathlib import Path
import pty
import select
import shlex
import shutil
import signal
import socketserver
import subprocess
import tempfile
import threading
import time

REPO = Path(__file__).resolve().parents[3]
VERSION = '0.1.0-local.20261210.3'


def run(args, env=None, cwd=None, code=0, timeout=90):
    result = subprocess.run(args, env=env, cwd=cwd, capture_output=True, timeout=timeout)
    print(f'$ {shlex.join(map(str,args))}\nexit={result.returncode}', flush=True)
    if result.stdout:
        print(result.stdout.decode(errors='replace').strip(), flush=True)
    if result.stderr:
        print(result.stderr.decode(errors='replace').strip(), flush=True)
    assert result.returncode == code, (args, result.returncode, code)
    return result


class Terminal:
    def __init__(self, binary, env):
        self.master, slave = pty.openpty()
        self.process = subprocess.Popen([binary, 'init'], stdin=slave, stdout=slave,
                                        stderr=slave, env=env, start_new_session=True)
        os.close(slave)
        self.pending = b''
        self.output = b''

    def read(self, timeout):
        if select.select([self.master], [], [], timeout)[0]:
            try:
                data = os.read(self.master, 65536)
            except OSError:
                return
            self.pending += data
            self.output += data

    def expect(self, text, timeout=20):
        token = text.encode()
        end = time.monotonic() + timeout
        while token not in self.pending:
            assert time.monotonic() < end and self.process.poll() is None, (text, self.output.decode(errors='replace'))
            self.read(.05)
        self.pending = self.pending.split(token, 1)[1]

    def send(self, text):
        os.write(self.master, text.encode())

    def line(self, prompt, value):
        self.expect(prompt)
        self.send(value + '\r')

    def finish(self, code=0, timeout=35):
        end = time.monotonic() + timeout
        try:
            while self.process.poll() is None:
                assert time.monotonic() < end, 'init timed out'
                self.read(.05)
            self.read(0)
            assert self.process.returncode == code, (self.process.returncode, self.output.decode(errors='replace'))
            assert b'first-use-test-ak' not in self.output and b'first-use-test-sk' not in self.output, 'credentials echoed'
            print(f'$ {self.process.args[0]} init [PTY]\nexit={self.process.returncode}\n' + self.output.decode(errors='replace'), flush=True)
        finally:
            if self.process.poll() is None:
                self.process.kill()
                self.process.wait()
            os.close(self.master)


def ssh_init(binary, env, cfg, name='server', code=0):
    terminal = Terminal(binary, env)
    terminal.expect('选择存储厂商')
    terminal.send('\x1b[B\r')
    for prompt, value in [('新配置名称', name), ('服务器地址', cfg['address']),
                          ('SSH 用户', cfg['user']), ('已存在的远端', cfg['root']),
                          ('私钥绝对路径', cfg.get('identityFile', '')), ('known_hosts 绝对路径', cfg['knownHosts'])]:
        terminal.line(prompt, value)
    terminal.finish(code)


def qiniu_init(binary, env, replace=False):
    terminal = Terminal(binary, env)
    terminal.expect('选择存储厂商')
    terminal.send('\r')
    for prompt, value in [('七牛 Access Key', 'first-use-test-ak'), ('七牛 Secret Key', 'first-use-test-sk'),
                          ('存储空间', 'xfer-first-use'), ('对象前缀', 'xfer'), ('Harbor 地址', '')]:
        terminal.line(prompt, value)
    if replace:
        terminal.line('输入 replace', 'replace')
    terminal.expect('准备官方 qshell')
    return terminal


class QuietHTTP(SimpleHTTPRequestHandler):
    def log_message(self, *args):
        pass


class StallProxy(socketserver.ThreadingTCPServer):
    daemon_threads = True
    allow_reuse_address = True


class StallConnection(socketserver.BaseRequestHandler):
    def handle(self):
        self.request.recv(4096)
        self.server.connected.set()
        self.server.release.wait(15)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--proxy', help='Existing HTTP proxy for opt-in official qshell checks')
    parser.add_argument('--qshell-cache', type=Path, help='Previously downloaded official archive; Xfer rechecks its pinned SHA256')
    parser.add_argument('--installed-binary', type=Path, help='Use an already HTTP-installed candidate instead of packaging another binary')
    options = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix='xfer-first-use-') as directory:
        root = Path(directory).resolve()
        source = root / 'source'
        source.mkdir()
        for name in ['go.mod', 'go.sum']:
            shutil.copyfile(REPO / name, source / name)
        shutil.copytree(REPO / 'apps/relay', source / 'apps/relay')
        env = {**os.environ, 'VERSION': VERSION}
        if not options.installed_binary:
            run(['sh', str(REPO / 'apps/web/scripts/package-release.sh')], env, source)
        release = source / 'dist'
        release.mkdir(exist_ok=True)
        shutil.copyfile(REPO / 'apps/web/public/install.sh', release / 'install.sh')
        http = ThreadingHTTPServer(('127.0.0.1', 0), partial(QuietHTTP, directory=str(release)))
        threading.Thread(target=http.serve_forever, daemon=True).start()
        base = f'http://127.0.0.1:{http.server_port}'
        account = root / 'account'
        account.mkdir()
        env = {**os.environ, 'HOME': str(account), 'XFER_HOME': str(account / 'xfer'),
               'PATH': '/usr/bin:/bin:/usr/sbin:/sbin', 'SSH_AUTH_SOCK': '', 'XFER_QSHELL': ''}
        binary = root / 'bin space/xfer'
        command = f'curl -fsSL {base}/install.sh | XFER_VERSION={VERSION} XFER_RELEASE_BASE_URL={base}/releases XFER_INSTALL_DIR={shlex.quote(str(binary.parent))} sh'
        try:
            if options.installed_binary:
                binary.parent.mkdir()
                shutil.copyfile(options.installed_binary, binary)
                binary.chmod(0o755)
                print(f'Using HTTP-installed candidate {options.installed_binary}', flush=True)
            else:
                run(['sh', '-c', command], env)
            run([str(binary), 'version'], env)
            run([str(binary), 'help'], env)
            missing = run([str(binary), 'test', '--json'], env, code=2)
            assert json.loads(missing.stdout)['errorCode'] == 'INVALID_CONFIG'
            terminal = Terminal(str(binary), env)
            terminal.expect('选择存储厂商')
            terminal.send('\x03')
            terminal.finish(130)
            config_home = Path(env['XFER_HOME'])
            config_home.mkdir(exist_ok=True)
            workflow = config_home / 'workflow.json'
            old_workflow = json.dumps({'provider': 'qiniu', 'accessKey': 'isolated-old-ak', 'secretKey': 'isolated-old-sk',
                                       'bucket': 'old-test', 'prefix': 'old-prefix'}).encode()
            workflow.write_bytes(old_workflow)
            workflow.chmod(0o600)
            config_file = config_home / 'config.yaml'
            old_config = json.dumps({'version': 1, 'currentProfile': 'old',
                                     'profiles': {'old': {'storage': 'local', 'maxWorkingBytes': 1024 * 1024}},
                                     'storages': {'local': {'type': 'local'}, 'old-kodo': {'type': 'qiniu', 'bucket': 'old-test',
                                                   'prefix': 'old-prefix', 'downloadOrigin': 'https://test.example.invalid',
                                                   'accessKeyRef': 'env:TEST_AK', 'secretKeyRef': 'env:TEST_SK'}}}).encode()
            config_file.write_bytes(old_config)
            config_file.chmod(0o600)
            fixture_binary = root / 'sftp-test'
            run(['go', 'test', '-c', '-o', str(fixture_binary), './apps/relay/internal/storage/sftp'], cwd=REPO)
            fixture_root = root / 'ssh-service'
            fixture_root.mkdir()
            fixture_log = (root / 'fixture.log').open('wb')
            fixture = subprocess.Popen([str(fixture_binary), '-test.run=^TestFixtureServer$', '-test.timeout=0'],
                                       env={**os.environ, 'XFER_SFTP_FIXTURE_ROOT': str(fixture_root)}, stdout=fixture_log, stderr=fixture_log)
            info = None
            try:
                deadline = time.monotonic() + 15
                while not (fixture_root / 'fixture.json').exists():
                    assert time.monotonic() < deadline and fixture.poll() is None, 'fixture startup failed'
                    time.sleep(.02)
                info = json.loads((fixture_root / 'fixture.json').read_text())
                cfg = info['config']
                ssh_init(str(binary), env, cfg)
                before_test = list(Path(cfg['root']).iterdir())
                run([str(binary), 'test'], env)
                assert list(Path(cfg['root']).iterdir()) == before_test, 'test wrote remote objects'
                for field, value, expected_code in [('knownHosts', info['wrongHosts'], 'AUTH_FAILED'), ('identityFile', info['wrongKey'], 'AUTH_FAILED'), ('address', '127.0.0.1:1', 'INTERNAL')]:
                    test_home = root / ('test-' + field)
                    test_home.mkdir()
                    (test_home / 'config.yaml').write_text(json.dumps({'version': 1, 'currentProfile': 'server', 'profiles': {'server': {'storage': 'server', 'maxWorkingBytes': 1048576}}, 'storages': {'server': {**cfg, field: value}}}))
                    failed = run([str(binary), 'test', '--json'], {**env, 'XFER_HOME': str(test_home)}, code=1)
                    assert json.loads(failed.stdout)['errorCode'] == expected_code
                for interrupt in [True, False]:
                    Path(info['pause']).touch()
                    process = subprocess.Popen([str(binary), 'test', '--json'], env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
                    start = time.monotonic()
                    if interrupt:
                        time.sleep(.15)
                        process.send_signal(signal.SIGINT)
                    stdout, stderr = process.communicate(timeout=20)
                    elapsed = time.monotonic() - start
                    print(f'$ {binary} test --json [SSH paused, interrupt={interrupt}]\nexit={process.returncode} seconds={elapsed:.3f}\n{stdout.decode()}{stderr.decode()}', flush=True)
                    assert process.returncode == (130 if interrupt else 1)
                    assert json.loads(stdout)['errorCode'] == ('INTERRUPTED' if interrupt else 'INTERNAL')
                    assert elapsed < (3 if interrupt else 18)
                    Path(info['pause']).unlink()
                run([str(binary), 'test', '--json'], env)
                assert workflow.read_bytes() == old_workflow
                assert config_file.with_name('config.yaml.backup').read_bytes() == old_config
                shown = json.loads(run([str(binary), 'config', 'show', '--json'], env).stdout)['config']
                assert shown['currentProfile'] == 'server' and 'old-kodo' in shown['storages'] and 'old' in shown['profiles']
                saved = config_file.read_bytes()
                ssh_init(str(binary), env, cfg)
                assert config_file.read_bytes() == saved and workflow.read_bytes() == old_workflow
                for name, field, value, code in [('bad-host', 'knownHosts', info['wrongHosts'], 1),
                                                ('bad-key', 'identityFile', info['wrongKey'], 1)]:
                    ssh_init(str(binary), env, {**cfg, field: value}, name, code)
                    assert config_file.read_bytes() == saved and workflow.read_bytes() == old_workflow
                ssh_init(str(binary), env, {**cfg, 'root': cfg['root'] + '-different'}, 'server', 1)
                assert config_file.read_bytes() == saved
                payload = root / 'hello.bin'
                payload.write_bytes(('hello xfer / 两端传输\n' * 8192).encode())
                uploaded = json.loads(run([str(binary), 'put', str(payload), '--key', 'tests/hello', '--json'], env).stdout)
                expected = 'sha256:' + hashlib.sha256(payload.read_bytes()).hexdigest()
                assert uploaded['digest'] == expected
                receiver = root / 'receiver'
                receiver.mkdir()
                receiver_env = {**env, 'XFER_HOME': str(receiver)}
                ssh_init(str(binary), receiver_env, cfg)
                run([str(binary), 'test', '--json'], receiver_env)
                sender_dir = root / 'sender-working-directory'
                receiver_dir = root / 'receiver-working-directory'
                sender_dir.mkdir()
                receiver_dir.mkdir()
                (sender_dir / 'hello.txt').write_bytes(payload.read_bytes())
                sent = json.loads(run([str(binary), 'upload', 'hello.txt', '--json'], env, cwd=sender_dir).stdout)
                got = json.loads(run([str(binary), 'download', 'hello.txt', '--json'], receiver_env, cwd=receiver_dir).stdout)
                assert sent['digest'] == got['digest'] == expected
                assert (receiver_dir / 'hello.txt').read_bytes() == payload.read_bytes()
                server_file = Path(cfg['root']) / 'hello.txt'
                assert server_file.is_file() and not server_file.is_symlink()
                assert server_file.read_bytes() == payload.read_bytes()
                assert json.loads(run([str(binary), 'upload', 'hello.txt', '--json'], env, cwd=sender_dir, code=1).stdout)['errorCode'] == 'CONFLICT'
                assert json.loads(run([str(binary), 'download', 'hello.txt', '--json'], receiver_env, cwd=receiver_dir, code=1).stdout)['errorCode'] == 'CONFLICT'
                assert json.loads(run([str(binary), 'download', '../hello.txt', '--json'], receiver_env, cwd=receiver_dir, code=2).stdout)['errorCode'] == 'INVALID_PATH'
                print('PASS filename upload/download in separate client working directories; server raw file usable, digests match, same-name upload/download refused', flush=True)
                recovery_data = b'original verified recovery bytes\n'
                for kind in ['intact', 'same-size-tamper', 'truncated', 'appended', 'symlink', 'directory', 'missing', 'manifest-size']:
                    key = f'recovery-{kind}.txt'
                    (sender_dir / key).write_bytes(recovery_data)
                    upload = [str(binary), 'upload', key, '--json']
                    run(upload, env, cwd=sender_dir)
                    command = [str(binary), 'put', str(sender_dir / key), '--key', key, '--json']
                    raw = Path(cfg['root']) / key
                    object_dir = Path(cfg['root']) / 'objects' / base64.urlsafe_b64encode(key.encode()).decode().rstrip('=')
                    retained = object_dir / 'payload'
                    manifest_file = object_dir / 'manifest.json'
                    original_manifest = manifest_file.read_bytes()
                    raw.unlink()
                    assert json.loads(run(upload, env, cwd=sender_dir, code=1).stdout)['errorCode'] == 'CONFLICT'
                    outside_recovery = fixture_root / 'outside-recovery'
                    outside_recovery.write_bytes(recovery_data)
                    code, error = 1, 'CHECKSUM_MISMATCH'
                    if kind == 'intact':
                        code, error = 0, None
                    elif kind == 'same-size-tamper':
                        retained.write_bytes(b'x' * len(recovery_data))
                    elif kind == 'truncated':
                        retained.write_bytes(recovery_data[:-1])
                    elif kind == 'appended':
                        retained.write_bytes(recovery_data + b'x')
                    elif kind in ['symlink', 'directory', 'missing']:
                        retained.unlink()
                        if kind == 'symlink':
                            retained.symlink_to(outside_recovery)
                            code, error = 2, 'INVALID_PATH'
                        elif kind == 'directory':
                            retained.mkdir()
                            code, error = 2, 'INVALID_PATH'
                        else:
                            error = 'NOT_FOUND'
                    elif kind == 'manifest-size':
                        changed = json.loads(original_manifest)
                        changed['size'] += 1
                        manifest_file.write_text(json.dumps(changed))
                    retained_manifest = manifest_file.read_bytes()
                    retried = json.loads(run(command, env, cwd=sender_dir, code=code).stdout)
                    if error:
                        assert retried['errorCode'] == error and retried['status'] != 'succeeded', retried
                        assert not raw.exists() and not raw.is_symlink(), 'invalid payload published'
                        assert manifest_file.read_bytes() == retained_manifest, 'retained manifest changed'
                        if kind == 'directory':
                            retained.rmdir()
                        elif kind != 'missing':
                            retained.unlink()
                        retained.write_bytes(recovery_data)
                        manifest_file.write_bytes(original_manifest)
                        retried = json.loads(run(command, env, cwd=sender_dir).stdout)
                    assert retried['status'] == 'succeeded'
                    assert retried['digest'] == 'sha256:' + hashlib.sha256(recovery_data).hexdigest()
                    assert raw.is_file() and not raw.is_symlink() and raw.read_bytes() == recovery_data
                    assert outside_recovery.read_bytes() == recovery_data and not raw.samefile(outside_recovery)
                    restored = json.loads(run([str(binary), 'download', key, '--json'], receiver_env, cwd=receiver_dir).stdout)
                    assert restored['digest'] == retried['digest']
                    assert (receiver_dir / key).read_bytes() == recovery_data
                    print(f'PASS installed CLI recovery: {kind}; rejected payload not published, retained object repairable, raw/download SHA256 verified', flush=True)
                received = root / 'received.bin'
                downloaded = json.loads(run([str(binary), 'get', 'tests/hello', '-o', str(received), '--json'], receiver_env).stdout)
                assert downloaded['digest'] == expected and received.read_bytes() == payload.read_bytes()
                print(f'PASS separate sender/receiver homes: source=received={expected}', flush=True)
                other = root / 'other.bin'
                other.write_bytes(b'different content\n')
                conflict = json.loads(run([str(binary), 'put', str(other), '--key', 'tests/hello', '--json'], env, code=1).stdout)
                assert conflict['errorCode'] == 'CONFLICT'
                for key in ['../escape', '/absolute', 'x/../../escape']:
                    denied = json.loads(run([str(binary), 'put', str(payload), '--key', key, '--json'], env, code=2).stdout)
                    assert denied['errorCode'] == 'INVALID_PATH'
                link = fixture_root / 'root-link'
                link.symlink_to(cfg['root'], target_is_directory=True)
                ssh_init(str(binary), env, {**cfg, 'root': str(link)}, 'root-link', 2)
                assert config_file.read_bytes() == saved
                object_dir = Path(cfg['root']) / 'objects' / base64.urlsafe_b64encode(b'tests/hello').decode().rstrip('=')
                remote_payload = object_dir / 'payload'
                original_payload = remote_payload.read_bytes()
                outside = fixture_root / 'outside'
                outside.write_bytes(b'outside must remain untouched')
                remote_payload.unlink()
                remote_payload.symlink_to(outside)
                rejected = root / 'must-not-exist'
                denied = json.loads(run([str(binary), 'get', 'tests/hello', '-o', str(rejected), '--json'], receiver_env, code=2).stdout)
                assert denied['errorCode'] == 'INVALID_PATH' and not rejected.exists()
                remote_payload.unlink()
                remote_payload.write_bytes(original_payload + b'tampered')
                failed = json.loads(run([str(binary), 'get', 'tests/hello', '-o', str(rejected), '--json'], receiver_env, code=1).stdout)
                assert failed['errorCode'] == 'CHECKSUM_MISMATCH' and not rejected.exists()
                remote_payload.write_bytes(original_payload)
                objects = Path(cfg['root']) / 'objects'
                objects.rename(objects.with_name('objects-saved'))
                objects.symlink_to(fixture_root, target_is_directory=True)
                denied = json.loads(run([str(binary), 'put', str(payload), '--key', 'tests/escape', '--json'], env, code=2).stdout)
                assert denied['errorCode'] == 'INVALID_PATH'
                objects.unlink()
                objects.with_name('objects-saved').rename(objects)
                assert outside.read_bytes() == b'outside must remain untouched'
                large = root / 'large.bin'
                with large.open('wb') as stream:
                    stream.truncate(128 << 20)
                for key, interrupt in [('tests/cancel', True), ('tests/timeout', False)]:
                    before = set(objects.glob('.part-*'))
                    process = subprocess.Popen([str(binary), 'put', str(large), '--key', key, '--json'], env=env,
                                               stdout=subprocess.PIPE, stderr=subprocess.PIPE)
                    end = time.monotonic() + 20
                    while not (set(objects.glob('.part-*')) - before):
                        assert time.monotonic() < end and process.poll() is None, 'upload did not reach remote staging'
                        time.sleep(.001)
                    Path(info['pause']).touch()
                    start = time.monotonic()
                    if interrupt:
                        process.send_signal(signal.SIGINT)
                    stdout, stderr = process.communicate(timeout=45)
                    code = 130 if interrupt else 1
                    print(f'$ {binary} put {large} --key {key} --json\nexit={process.returncode} seconds={time.monotonic()-start:.3f}\n{stdout.decode()}{stderr.decode()}', flush=True)
                    assert process.returncode == code
                    result = json.loads(stdout)
                    assert result['errorCode'] == ('INTERRUPTED' if interrupt else 'INTERNAL')
                    if interrupt:
                        task = json.loads(run([str(binary), 'task', 'show', result['taskId'], '--json'], env).stdout)['task']
                        assert task['status'] == 'interrupted' and task['errorCode'] == 'INTERRUPTED'
                    remote = objects / base64.urlsafe_b64encode(key.encode()).decode().rstrip('=')
                    assert not remote.exists(), 'partial object published'
                    Path(info['pause']).unlink()
                    run([str(binary), 'put', str(large), '--key', key, '--json'], env)
                trace = Path(info['trace']).read_text()
                assert trace and set(trace.splitlines()) == {'subsystem sftp'}, trace
                assert workflow.read_bytes() == old_workflow
                agent_home = root / 'agent-home'
                agent_home.mkdir()
                agent_env = {**env, 'XFER_HOME': str(agent_home), 'SSH_AUTH_SOCK': info['agent']}
                ssh_init(str(binary), agent_env, {**cfg, 'identityFile': ''}, 'agent')
                run([str(binary), 'get', 'tests/hello', '-o', str(root / 'agent-received'), '--json'], agent_env)
                assert (root / 'agent-received').read_bytes() == payload.read_bytes()
                print('PASS init failure preservation, conflicts, traversal, root/payload/parent symlinks, tampering, SIGINT, 30s timeout and same-key retries; SSH trace contains SFTP only', flush=True)
            finally:
                fixture.terminate()
                fixture.wait(timeout=10)
                fixture_log.close()
                if info:
                    shutil.rmtree(Path(info['agent']).parent)
            if options.qshell_cache:
                fresh = root / 'qiniu-cached'
                arch = {'x86_64': 'amd64', 'aarch64': 'arm64'}.get(platform.machine(), platform.machine())
                tool_dir = fresh / 'tools' / f'qshell-2.22.1-{platform.system().lower()}-{arch}'
                tool_dir.mkdir(parents=True)
                shutil.copyfile(options.qshell_cache, tool_dir / 'qshell.tar.gz')
                cached_env = {**env, 'XFER_HOME': str(fresh), 'HTTPS_PROXY': 'http://127.0.0.1:1', 'HTTP_PROXY': 'http://127.0.0.1:1'}
                qiniu_init(str(binary), cached_env).finish()
                run([str(tool_dir / 'qshell'), 'version'], cached_env)
                print('PASS official qshell cache, pinned full SHA256, real init without network; real Qiniu account not tested', flush=True)
            if options.proxy:
                network_env = {**env, 'HTTP_PROXY': options.proxy, 'HTTPS_PROXY': options.proxy, 'NO_PROXY': '127.0.0.1,localhost'}
                fresh = root / 'qiniu-fresh'
                fresh.mkdir()
                network_env['XFER_HOME'] = str(fresh)
                assert shutil.which('qshell', path=network_env['PATH']) is None
                qiniu_init(str(binary), network_env).finish(timeout=650)
                managed = next(fresh.glob('tools/qshell-*/qshell'))
                run([str(managed), 'version'], network_env)
                archive = managed.with_name('qshell.tar.gz')
                actual = hashlib.sha256(archive.read_bytes()).hexdigest()
                assert actual == 'b92436f86e394e990abee3a671210602af8586ef3beb457171690a1e1f9e1efa'
                print(f'PASS no external qshell: managed={managed} mode={oct(managed.stat().st_mode & 0o777)} archive_sha256={actual}', flush=True)
                qiniu_saved = (fresh / 'workflow.json').read_bytes()
                offline = {**network_env, 'HTTPS_PROXY': 'http://127.0.0.1:1', 'HTTP_PROXY': 'http://127.0.0.1:1'}
                qiniu_init(str(binary), offline).finish()
                assert (fresh / 'workflow.json').read_bytes() == qiniu_saved
                retry = root / 'qiniu-retry'
                retry.mkdir()
                (retry / 'workflow.json').write_bytes(old_workflow)
                (retry / 'workflow.json').chmod(0o600)
                failed_env = {**offline, 'XFER_HOME': str(retry)}
                stalled = StallProxy(('127.0.0.1', 0), StallConnection)
                stalled.connected = threading.Event()
                stalled.release = threading.Event()
                threading.Thread(target=stalled.serve_forever, daemon=True).start()
                stalled_url = f'http://127.0.0.1:{stalled.server_address[1]}'
                try:
                    terminal = qiniu_init(str(binary), {**failed_env, 'HTTP_PROXY': stalled_url, 'HTTPS_PROXY': stalled_url}, replace=True)
                    assert stalled.connected.wait(10), 'init did not contact the stalled test proxy'
                    terminal.send('\x03')
                    terminal.finish(130)
                    assert (retry / 'workflow.json').read_bytes() == old_workflow
                    assert not list(retry.glob('tools/**/qshell.tar.gz'))
                finally:
                    stalled.release.set()
                    stalled.shutdown()
                    stalled.server_close()
                qiniu_init(str(binary), failed_env, replace=True).finish(1)
                assert (retry / 'workflow.json').read_bytes() == old_workflow
                qiniu_init(str(binary), {**network_env, 'XFER_HOME': str(retry)}, replace=True).finish(timeout=650)
                assert (retry / 'workflow.json.backup').read_bytes() == old_workflow
                print('PASS official cold init, verified-cache offline repeat, failed-download config preservation and real network retry', flush=True)
            else:
                print('SKIP new official qshell download; existing pinned cache checked if --qshell-cache supplied', flush=True)
        finally:
            http.shutdown()
            http.server_close()


if __name__ == '__main__':
    main()
