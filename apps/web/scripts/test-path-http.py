#!/usr/bin/env python3
"""Execute the exact one-line HTTP install in isolated, fresh user homes."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

origin = sys.argv[1]
assert origin.startswith(('http://127.0.0.1:', 'http://localhost:'))
command = f'curl -fsSL {origin}/install.sh | sh'


def run(args, env):
    result = subprocess.run(args, env=env, capture_output=True, text=True, timeout=60)
    print(f'$ {args}\nexit={result.returncode}\n{result.stdout}{result.stderr}', flush=True)
    assert result.returncode == 0
    return result.stdout


with tempfile.TemporaryDirectory(prefix='xfer-http-path-') as directory:
    for kind in ['existing-path', 'bash-login', 'bash-existing-profile', 'zsh', 'unknown-shell']:
        home = Path(directory).resolve() / kind
        home.mkdir()
        bindir = home / '.local/bin'
        env = {**os.environ, 'HOME': str(home), 'XFER_HOME': str(home / 'config'),
               'PATH': '/usr/bin:/bin:/usr/sbin:/sbin', 'SHELL': '/bin/bash'}
        for key in ['XFER_VERSION', 'XFER_INSTALL_DIR', 'XFER_RELEASE_BASE_URL', 'ZDOTDIR']:
            env.pop(key, None)
        if kind == 'existing-path':
            env['PATH'] = str(bindir) + ':' + env['PATH']
        elif kind == 'bash-existing-profile':
            (home / '.profile').write_text('# preserve existing login file\n')
        elif kind == 'zsh':
            if not shutil.which('zsh'):
                print('SKIP zsh runtime: executable unavailable', flush=True)
                continue
            env['SHELL'] = shutil.which('zsh')
        elif kind == 'unknown-shell':
            env['SHELL'] = '/usr/bin/fish'
        tail = '\ncommand -v xfer && xfer version' if kind == 'existing-path' else '\nif command -v xfer; then exit 33; fi\nprintf "parent PATH unchanged\\n"'
        run(['sh', '-ec', command + tail], env)
        version = json.loads(run([str(bindir / 'xfer'), 'version', '--json'], env))
        assert version['version'] == '0.1.0-local.20261210.3'
        if kind in ['bash-login', 'bash-existing-profile']:
            run(['/bin/bash', '-lic', 'command -v xfer && xfer version'], env)
            run(['/bin/bash', '--noprofile', '--rcfile', str(home / '.bashrc'), '-ic', 'xfer version'], env)
            if kind == 'bash-existing-profile':
                assert (home / '.profile').read_text().startswith('# preserve existing login file\n')
                assert not (home / '.bash_profile').exists()
        elif kind == 'zsh':
            run([env['SHELL'], '-lic', 'command -v xfer && xfer version'], env)
        else:
            assert not any((home / name).exists() for name in ['.bashrc', '.bash_profile', '.profile', '.zshrc'])
        print(f'PASS exact single-line HTTP install: {kind}; parent PATH behavior and persistent shell files verified', flush=True)
