#!/usr/bin/env python3
"""Run against a local preview in Orca; compare real macOS clipboard contents."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

ORCA = os.environ.get('ORCA_CLI_COMMAND', 'orca')
page = sys.argv[1]


def browser(command, *args):
    result = subprocess.run(
        [ORCA, command, '--page', page, *args, '--json'],
        check=True, capture_output=True, text=True,
    )
    response = json.loads(result.stdout)
    assert response['ok'], response
    return response['result']


def evaluate(expression):
    return json.loads(browser('eval', '--expression', f'JSON.stringify({expression})')['result'])


def refs():
    return browser('snapshot', '--interactive')['refs']


def ref_named(name):
    return next(key for key, item in refs().items() if item['name'] == name)


def activate(ref):
    # Focusing first scrolls offscreen controls into view in Orca's desktop engine.
    browser('focus', '--element', ref)
    browser('click', '--element', ref)


assert evaluate('location.origin') in ('http://localhost:4173', 'http://127.0.0.1:4173')
evaluate('(localStorage.setItem("xfer-locale","zh"),true)')
with tempfile.TemporaryDirectory(prefix='xfer-browser-') as directory:
    root = Path(directory)
    for width, height in [(1440, 900), (390, 844)]:
        browser('goto', '--url', 'http://localhost:4173/')
        # Deterministic automation: do not race an in-progress smooth anchor scroll.
        evaluate('(document.documentElement.style.scrollBehavior = "auto")')
        browser('viewport', '--width', str(width), '--height', str(height), *(['--mobile'] if width == 390 else []))
        geometry = evaluate('({width:innerWidth, scroll:document.documentElement.scrollWidth, paths:[...document.querySelectorAll(".path")].map(a=>a.getBoundingClientRect().bottom), lang:document.documentElement.lang})')
        assert geometry['scroll'] == width and all(bottom < height for bottom in geometry['paths']), geometry
        assert geometry['lang'] == 'zh-CN'
        for name, target in [('Relay 指南', '#relay'), ('Sync 指南', '#sync'), ('安装', '#install')]:
            activate(ref_named(name))
            assert evaluate('location.hash') == target
        # Keyboard sequence uses the same visible nav tree on both sizes.
        browser('focus', '--element', ref_named('Relay 指南'))
        browser('keypress', '--key', 'Tab')
        assert evaluate('document.activeElement.textContent') == 'Sync 指南'
        browser('keypress', '--key', 'Enter')
        assert evaluate('location.hash') == '#sync'
        browser('exec', '--command', 'focus #install>details>summary')
        browser('keypress', '--key', 'Enter')
        assert evaluate('document.querySelector("details").open')
        blocks = evaluate('[...document.querySelectorAll("code[id]")].map(c=>({id:c.id,text:c.textContent,kind:c.closest(".snippet").dataset.kind,label:c.closest(".snippet").querySelector("button").textContent}))')
        for block in blocks:
            activate(ref_named(block['label']))
            clipboard = subprocess.check_output(['pbpaste']).decode()
            assert clipboard == block['text'], f"{width}px clipboard mismatch: {block['id']}"
            if block['kind'] in ('sh', 'dotenv'):
                subprocess.run(['sh', '-n'], input=clipboard, text=True, check=True)
            if width == 390:
                assert evaluate('document.documentElement.scrollWidth') == 390
            if block['id'] in ('sync-env', 'sync-config', 'sync-compose'):
                filename = {'sync-env': '.env', 'sync-config': 'config.yaml', 'sync-compose': 'compose.yaml'}[block['id']]
                (root / filename).write_text(clipboard)
            print(f"PASS {width}px real clipboard: {block['id']}", flush=True)
        expected = 'make install && export PATH="$HOME/.local/bin:$PATH" && xfer init'
        assert next(b['text'] for b in blocks if b['id'] == 'source-install') == expected
        activate(ref_named('切换浅色主题'))
        assert evaluate('document.documentElement.classList.contains("light-mode")')
        activate(ref_named('切换深色主题'))
        errors = browser('console', '--limit', '100')
        assert not errors['truncated'] and not errors['entries'], errors
        print(f'PASS {width}px paths, anchors, keyboard, themes, overflow and console', flush=True)
    subprocess.run(['docker', 'compose', '--env-file', '.env', '-f', 'compose.yaml', 'config', '--quiet'], cwd=root, check=True)
    print('PASS copied Compose parses with copied .env and config.yaml', flush=True)
    image = next(line.split('=', 1)[1] for line in (root / '.env').read_text().splitlines() if line.startswith('REGISTRY_SYNC_IMAGE='))
    subprocess.run(['docker', 'run', '--rm', '--network', 'none', '--platform', 'linux/amd64', '--env-file', str(root / '.env'), '-e', 'REGISTRY_SYNC_CONFIG=/etc/registry-sync/config.yaml', '--mount', f'type=bind,source={root / "config.yaml"},target=/etc/registry-sync/config.yaml,readonly', image, 'check'], check=True)
    print('PASS copied Sync configuration accepted by pinned public container check without network', flush=True)
