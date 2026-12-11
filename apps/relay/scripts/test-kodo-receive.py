#!/usr/bin/env python3
"""Audit exact first-use commands with a filesystem-backed qshell substitute, never cloud data."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shlex
import subprocess
import tempfile

parser = argparse.ArgumentParser()
parser.add_argument('--binary', required=True, type=Path)
args = parser.parse_args()
binary = args.binary.resolve()

with tempfile.TemporaryDirectory(prefix='xfer-kodo-receive-') as directory:
    root = Path(directory)
    tools, cloud, sender, receiver, home = [root / n for n in ['tools', 'objects', 'sender', 'receiver', 'home']]
    for p in [tools, cloud, sender, receiver, home]:
        p.mkdir()
    (home / 'workflow.json').write_text(json.dumps(dict(provider='qiniu', accessKey='isolated-ak', secretKey='isolated-sk', bucket='isolated-bucket', prefix='team/transfer')))
    (home / 'workflow.json').chmod(0o600)
    # This substitute implements only account, qupload2, listbucket2 and qdownload2.
    # It preserves key paths like qshell 2.22.1 and records every provider operation.
    stub = tools / 'qshell'
    stub.write_text('''#!/usr/bin/env python3
import json, os, shutil, sys
from pathlib import Path
args = sys.argv[1:]
command = args.pop(0)
if command == 'account':
    sys.exit(0)
with open(os.environ['AUDIT'], 'a') as f:
    f.write(json.dumps([command, *args]) + '\\n')
def opt(name):
    for i, value in enumerate(args):
        if value.startswith(name + '='): return value.split('=', 1)[1]
        if value == name: return args[i + 1]
    return ''
store = Path(os.environ['OBJECTS'])
assert (args[0] if command == 'listbucket2' else opt('--bucket')) == 'isolated-bucket'
if command == 'qupload2':
    for source in Path(opt('--src-dir')).rglob('*'):
        if source.is_file():
            key = opt('--key-prefix') + str(source.relative_to(opt('--src-dir')))
            target = store / key
            target.parent.mkdir(parents=True, exist_ok=True)
            if not target.exists(): shutil.copyfile(source, target)
elif command == 'listbucket2':
    keys = [str(p.relative_to(store)) for p in store.rglob('*') if p.is_file() and str(p.relative_to(store)).startswith(opt('--prefix'))]
    if os.environ.get('BAD_KEY'): keys.append(os.environ['BAD_KEY'])
    Path(opt('-o')).write_text('\\n'.join(sorted(keys)) + '\\n')
elif command == 'qdownload2':
    keys = Path(opt('--key-file')).read_text().splitlines() if opt('--key-file') else [str(p.relative_to(store)) for p in store.rglob('*') if p.is_file() and str(p.relative_to(store)).startswith(opt('--prefix'))]
    if os.environ.get('PARTIAL'):
        Path(opt('--failure-list')).write_text('failed object')
        sys.exit(0)
    for key in keys:
        assert key.startswith(opt('--prefix'))
        target = Path(opt('--dest-dir')) / key
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(store / key, target)
else:
    raise AssertionError(command)
''')
    stub.chmod(0o700)
    # Fail immediately if a plain-file workflow tries either image dependency.
    for name in ['docker', 'zstd']:
        p = tools / name
        p.write_text('#!/bin/sh\nexit 99\n')
        p.chmod(0o700)
    env = {**os.environ, 'XFER_HOME': str(home), 'XFER_QSHELL': str(stub), 'PATH': str(tools) + os.pathsep + os.environ['PATH'], 'OBJECTS': str(cloud), 'AUDIT': str(root / 'audit.jsonl')}
    def run(command, cwd=receiver, success=True, extra=None):
        p = subprocess.run([str(binary), *shlex.split(command)], cwd=cwd, env={**env, **(extra or {})}, capture_output=True, text=True, timeout=30)
        print(f'$ xfer {command} [cwd={cwd.name}]\nexit={p.returncode}\n{p.stdout}{p.stderr}', flush=True)
        assert (p.returncode == 0) == success
        return p
    contents = b'hello xfer\n'
    (sender / 'hello.txt').write_bytes(contents)
    run('upload ./hello.txt', sender)
    key = cloud / 'team/transfer/files/hello.txt'
    assert key.read_bytes() == contents
    # Neighboring namespace, image objects and other buckets must not be received.
    for name in ['other/files/private.txt', 'team/transfer/files-neighbor/secret.txt', 'team/transfer/images/image.tar.zst']:
        p = cloud / name
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text('outside transfer')
    run('download ./received')
    received = receiver / 'received/hello.txt'
    assert received.read_bytes() == contents
    assert sorted(str(p.relative_to(receiver / 'received')) for p in (receiver / 'received').rglob('*') if p.is_file()) == ['hello.txt']
    digest = hashlib.sha256(contents).hexdigest()
    assert hashlib.sha256(received.read_bytes()).hexdigest() == digest
    print('PASS exact commands in different working directories; object/local SHA256=' + digest)
    received.write_text('keep existing destination')
    run('download ./received', success=False)
    assert received.read_text() == 'keep existing destination'
    # A second upload must not overwrite the stored object.
    (sender / 'hello.txt').write_text('changed source')
    run('upload ./hello.txt', sender)
    assert key.read_bytes() == contents
    run('download ./unsafe', success=False, extra={'BAD_KEY': 'other/files/escape.txt'})
    run('download ./unsafe', success=False, extra={'BAD_KEY': 'team/transfer/files/../escape.txt'})
    assert not (receiver / 'escape.txt').exists()
    run('download ./partial', success=False, extra={'PARTIAL': '1'})
    assert not (receiver / 'partial/hello.txt').exists()
    nested = cloud / 'team/transfer/files/nested/item.txt'
    nested.parent.mkdir()
    nested.write_text('nested payload')
    outside = root / 'outside'
    outside.mkdir()
    guarded = receiver / 'guarded'
    guarded.mkdir()
    (guarded / 'nested').symlink_to(outside, target_is_directory=True)
    run('download ./guarded', success=False)
    assert not (outside / 'item.txt').exists()
    assert not (guarded / 'hello.txt').exists()
    run('download ./nested')
    assert (receiver / 'nested/nested/item.txt').read_text() == 'nested payload'
    run('upload ./hello.txt legacy/manual', sender)
    run('download prefix legacy/manual/ ./legacy')
    assert (receiver / 'legacy/legacy/manual/hello.txt').read_text() == 'changed source'
    records = [json.loads(line) for line in (root / 'audit.jsonl').read_text().splitlines()]
    first_download = next(r for r in records if r[0] == 'qdownload2')
    assert '--prefix=team/transfer/files/' in first_download
    assert '--check-hash' in first_download and '--check-size' in first_download
    assert any(r[:2] == ['listbucket2', 'isolated-bucket'] and r[r.index('--prefix') + 1] == 'team/transfer/files/' for r in records)
    print('PASS bucket/prefix boundaries, existing local/remote files, traversal, symlink, partial failures, nested files, explicit-prefix compatibility; no Docker or zstd used')
    print('AUDIT provider calls (credentials omitted): ' + json.dumps(records))
    print('BOUNDARY filesystem-backed qshell substitute, not a real Kodo API or network/authentication test')
