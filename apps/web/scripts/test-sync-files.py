#!/usr/bin/env python3
"""Copy complete Sync files and optional HTTP fragments via the real OS clipboard."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys

page, output = sys.argv[1:3]
selected = sys.argv[3] if len(sys.argv) > 3 else None  # e.g. en:390 after a browser input guard
assert selected is None or selected in {'zh:1440', 'zh:390', 'en:1440', 'en:390'}, selected
out = Path(output).resolve()
out.mkdir(parents=True, exist_ok=True)
orca = os.environ.get('ORCA_CLI_COMMAND', 'orca')
ids = ['sync-env', 'sync-config', 'sync-compose', 'sync-verify-tcr', 'sync-verify-acr', 'sync-http-env', 'sync-http-config']


def browser(command, *args):
    result = subprocess.run([orca, command, '--page', page, *args, '--json'], capture_output=True, text=True, timeout=45)
    response = json.loads(result.stdout)
    assert result.returncode == 0 and response['ok'], response
    return response['result']


def evaluate(expression):
    return json.loads(browser('eval', '--expression', f'JSON.stringify({expression})')['result'])


def capture(name, selector):
    evaluate(f'(document.querySelector({json.dumps(selector)}).scrollIntoView({{block:"start",behavior:"instant"}}),true)')
    shutil.copyfile(browser('screenshot')['path'], out / (name + '.png'))


baseline = json.loads((out / 'copied-blocks.json').read_text()) if selected else None
for lang in ('zh', 'en'):
    for width in (1440, 390):
        if selected and selected != f'{lang}:{width}':
            continue
        evaluate(f'(localStorage.setItem("xfer-locale", "{lang}"),true)')
        browser('goto', '--url', 'http://127.0.0.1:4174/#sync')
        browser('reload')
        browser('viewport', '--width', str(width), '--height', '900' if width == 1440 else '844', *(['--mobile'] if width == 390 else []))
        blocks = evaluate(f'Object.fromEntries({json.dumps(ids + ["sync-build"])}.map(id=>[id,document.getElementById(id).textContent]))')
        assert not evaluate('document.querySelector("#sync-options").open')
        for id in ('sync-env', 'sync-config'):
            assert not any(token in blocks[id] for token in ('HARBOR_TOKEN', 'ZOT_TOKEN', 'ADMIN_TOKEN', 'METRICS_TOKEN', 'NOVA_STACK_API_TOKEN')), id
        intro = evaluate('document.querySelector("#sync-files > p").textContent')
        assert all(name in intro for name in ('.env', 'config.yaml', 'compose.yaml', 'HUB_TOKEN'))
        assert ('同一个' if lang == 'zh' else 'same xfer-sync-local directory') in intro, intro
        assert evaluate('document.documentElement.lang') == ('zh-CN' if lang == 'zh' else 'en')
        assert evaluate('document.querySelector("#sync-files > h3").textContent') == ('分别保存三个文件' if lang == 'zh' else 'Save the three files separately')
        capture(f'{lang}-{width}-files-heading', '#sync-files')
        for id in ids:
            if id == 'sync-http-env':
                browser('focus', '--selector', '#sync-options > summary')
                browser('keypress', '--key', 'Enter')
                assert evaluate('document.querySelector("#sync-options").open')
                capture(f'{lang}-{width}-options', '#sync-options')
            element = f'#{id}'
            label = evaluate(f'document.querySelector({json.dumps(element)}).closest(".snippet").querySelector(".snippet-heading > span").textContent')
            expected_label = ({'sync-env': '.env', 'sync-config': 'config.yaml', 'sync-compose': 'compose.yaml', 'sync-http-env': '.env', 'sync-http-config': 'config.yaml'}.get(id)
                              or ('TCR' if id.endswith('tcr') else 'ACR'))
            assert expected_label in label, (id, label)
            if id.startswith('sync-verify'):
                assert label == ('验证 ' if lang == 'zh' else 'Verify ') + expected_label
                other = 'acr' if id.endswith('tcr') else 'tcr'
                assert other + '.example.invalid' not in blocks[id]
                assert "source_image='hub.example.invalid/public/smoke:v1'" in blocks[id]
                assert '{{.Manifest.Digest}}' in blocks[id] and 'RepoDigests' not in blocks[id]
            browser('focus', '--selector', f'button[commandfor="{id}"]')
            browser('keypress', '--key', 'Enter')
            copied = subprocess.check_output(['pbpaste']).decode()
            assert copied == blocks[id], (id, copied)
            # The persisted files are actual clipboard bytes, not source-string fixtures.
            filename = {'sync-env': '.env', 'sync-config': 'config.yaml', 'sync-compose': 'compose.yaml'}.get(id, id + '.sh')
            target = out / 'copied' / lang / filename
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(copied)
            capture(f'{lang}-{width}-{id}', '.snippet:has(> pre > ' + element + ')')
            if width == 390 and evaluate(f'document.getElementById({json.dumps(id)}).parentElement.scrollWidth > document.getElementById({json.dumps(id)}).parentElement.clientWidth'):
                evaluate(f'(document.getElementById({json.dumps(id)}).parentElement.scrollLeft=0,true)')
                browser('focus', '--selector', f'pre:has(> #{id})')
                browser('keypress', '--key', 'ArrowRight')
                assert evaluate(f'document.getElementById({json.dumps(id)}).parentElement.scrollLeft > 0'), id
        if baseline is None:
            baseline = blocks
            (out / 'copied-blocks.json').write_text(json.dumps(blocks, indent=2) + '\n')
        else:
            assert baseline == blocks, 'Code differs between locale or viewport'
        options = evaluate('document.querySelector("#sync-options").textContent')
        assert ('不会开启路由' if lang == 'zh' else 'does not enable routes') in options
        if lang == 'en':
            assert not any('\u4e00' <= char <= '\u9fff' for char in options), options
        assert evaluate('document.documentElement.scrollWidth <= document.documentElement.clientWidth')
        print(f'PASS {lang} {width}px: clipboard x7, default files contain only HUB_TOKEN, localized optional HTTP fragments, independent targets, no overflow; screenshots saved', flush=True)
console = browser('console', '--limit', '200')
(out / 'console.json').write_text(json.dumps(console, indent=2) + '\n')
assert not console['truncated'] and not any(item.get('level') == 'error' for item in console['entries']), console
print('PASS console: no errors; archived DOM blocks match actual clipboard files', flush=True)
