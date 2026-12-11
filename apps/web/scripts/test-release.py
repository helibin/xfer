#!/usr/bin/env python3
"""Download every candidate archive, verify metadata and install the host package."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import shlex
import subprocess
import tarfile
import urllib.request

parser = argparse.ArgumentParser()
parser.add_argument('--base', required=True, help='Local HTTP origin')
parser.add_argument('--version', required=True)
parser.add_argument('--commit', required=True)
parser.add_argument('--directory', type=Path, required=True)
args = parser.parse_args()
assert args.base.startswith(('http://127.0.0.1:', 'http://localhost:')), args.base
args.directory.mkdir(parents=True, exist_ok=True)

def run(command, env=None):
    p = subprocess.run(command, capture_output=True, text=True, env=env, timeout=60)
    print(f'$ {shlex.join(map(str, command))}\nexit={p.returncode}\n{p.stdout}{p.stderr}', flush=True)
    assert p.returncode == 0
    return p.stdout

machines = {'darwin-amd64': 'Mach-O 64-bit executable x86_64', 'darwin-arm64': 'Mach-O 64-bit executable arm64',
            'linux-amd64': 'ELF 64-bit LSB executable, x86-64', 'linux-arm64': 'ELF 64-bit LSB executable, ARM aarch64'}
for name, machine in machines.items():
    archive = f'xfer-{name}.tar.gz'
    url = f'{args.base}/releases/{args.version}/{archive}'
    data = urllib.request.urlopen(url, timeout=30).read()
    digest = hashlib.sha256(data).hexdigest()
    checksum = urllib.request.urlopen(url + '.sha256', timeout=10).read().decode().split()
    assert checksum == [digest, archive], checksum
    destination = args.directory / archive
    destination.write_bytes(data)
    directory = args.directory / name
    directory.mkdir(exist_ok=True)
    with tarfile.open(destination) as bundle:
        assert set(bundle.getnames()) == {'xfer', 'release.json'}
        metadata = json.load(bundle.extractfile('release.json'))
        assert metadata['version'] == args.version and metadata['commit'] == args.commit, metadata
        assert f'{metadata["os"]}-{metadata["arch"]}' == name and metadata['buildTime'], metadata
        binary = directory / 'xfer'
        binary.write_bytes(bundle.extractfile('xfer').read())
        binary.chmod(0o755)
        (directory / 'release.json').write_text(json.dumps(metadata))
    assert machine in run(['file', str(binary)])
    info = run(['go', 'version', '-m', str(binary)])
    assert f'GOOS={metadata["os"]}' in info and f'GOARCH={metadata["arch"]}' in info
    print(f'PASS HTTP 200, SHA256={digest}, machine={machine}, metadata={metadata}', flush=True)

installer = args.directory / 'install.sh'
installer.write_bytes(urllib.request.urlopen(args.base + '/install.sh', timeout=10).read())
assert f'DEFAULT_RELEASE_BASE_URL="{args.base}/releases"' in installer.read_text()
bin_dir = args.directory / 'bin space'
env = {**os.environ, 'XFER_INSTALL_DIR': str(bin_dir),
       'XFER_HOME': str(args.directory / 'home')}
env.pop('XFER_RELEASE_BASE_URL', None)
env.pop('XFER_VERSION', None)
run(['sh', '-c', f'curl -fsSL {shlex.quote(args.base + "/install.sh")} | sh'], env)
version = json.loads(run([str(bin_dir / 'xfer'), 'version', '--json'], env))
assert version['version'] == args.version and version['commit'] == args.commit
host_arch = {'x86_64': 'amd64', 'aarch64': 'arm64'}.get(platform.machine(), platform.machine())
assert version['os'] == platform.system().lower() and version['arch'] == host_arch
run([str(bin_dir / 'xfer'), 'doctor', '--json'], env)
print(f'PASS native automatic selection and installation: {version["os"]}/{version["arch"]}; executable={bin_dir / "xfer"}', flush=True)
