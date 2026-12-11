#!/usr/bin/env python3
"""Exercise both locales through Orca and compare real macOS clipboard bytes."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import time

ORCA = os.environ.get('ORCA_CLI_COMMAND', 'orca')
page = sys.argv[1]


def browser(command, *args):
    for attempt in range(15):
        result = subprocess.run([ORCA, command, '--page', page, *args, '--json'],
                                capture_output=True, text=True)
        response = json.loads(result.stdout)
        if response.get('ok'):
            return response['result']
        message = response.get('error', {}).get('message', '')
        # Orca explicitly confirms these pointer actions never reached the page.
        if command in ('focus', 'click', 'hover') and 'input was not sent' in message and attempt < 14:
            print(f'RETRY protected {command}: Orca is preserving user input; action was not sent', flush=True)
            time.sleep(2)
            continue
        raise AssertionError((command, args, response, result.stderr))


def evaluate(expression):
    return json.loads(browser('eval', '--expression', f'JSON.stringify({expression})')['result'])


def activate(selector):
    browser('focus', '--selector', selector)
    if selector == '.locale-toggle':
        browser('keypress', '--key', 'Enter')
    else:
        browser('click', '--selector', selector)


def observed_status(identifier, message):
    # Orca round trips can exceed the toast's 3s lifetime; observe actual mutations.
    history = evaluate(f'window.copyMessages.filter(n=>n.id==={json.dumps(identifier)})')
    assert any(item['text'].strip() == message for item in history), (identifier, message, history)


origin = evaluate('location.origin')
assert origin.startswith(('http://localhost:', 'http://127.0.0.1:')), origin
browser('goto', '--url', origin)
baseline = evaluate('[...document.querySelectorAll("code[id]")].map(n=>[n.id,n.textContent])')
assert {name for name, _ in baseline} >= {'source-install', 'relay-init', 'relay-test', 'relay-upload', 'relay-download', 'ssh-upload', 'ssh-download'}, baseline
assert len(baseline) == 19, len(baseline)
assert dict(baseline)['source-install'] == f'curl -fsSL {origin}/install.sh | sh'
for width, height in [(1440, 900), (390, 844)]:
    for language in ['zh-CN', 'en']:
        if os.environ.get('XFER_BROWSER_VARIANT') not in (None, f'{language}:{width}'):
            continue
        if evaluate('document.documentElement.lang') != language:
            activate('.locale-toggle')
        browser('reload')
        browser('viewport', '--width', str(width), '--height', str(height),
                *(['--mobile'] if width == 390 else []))
        evaluate('(document.documentElement.style.scrollBehavior="auto")')
        evaluate('(()=>{window.copyMessages=[];new MutationObserver(records=>{for(const record of records){const status=record.target.nodeType===3?record.target.parentElement:record.target;if(status.matches(".copy-status"))window.copyMessages.push({id:status.closest(".snippet").querySelector("code").id,text:status.textContent,time:performance.now()})}}).observe(document.body,{childList:true,characterData:true,subtree:true});return true})()')
        state = evaluate('({lang:document.documentElement.lang,title:document.title,description:document.querySelector("meta[name=description]").content,stored:localStorage.getItem("xfer-locale"),width:document.documentElement.scrollWidth,client:document.documentElement.clientWidth})')
        assert state['lang'] == language and state['stored'] == ('en' if language == 'en' else 'zh'), state
        assert state['width'] <= state['client'] <= width, state
        assert ('跨网络' in state['title']) == (language == 'zh-CN'), state
        assert ('用 Relay' in state['description']) == (language == 'zh-CN'), state
        assert baseline == evaluate('[...document.querySelectorAll("code[id]")].map(n=>[n.id,n.textContent])')
        if language == 'en':
            untranslated = evaluate('(()=>{const w=document.createTreeWalker(document.body,NodeFilter.SHOW_TEXT),missing=[];for(let n=w.nextNode();n;n=w.nextNode())if(!n.parentElement.closest(".locale-toggle,script,style")&&/[\\u3400-\\u9fff]/.test(n.textContent))missing.push(n.textContent);return missing})()')
            assert untranslated == [], untranslated
            assert evaluate('[...document.querySelectorAll("[aria-label]:not(.locale-toggle)")].filter(n=>/[\\u3400-\\u9fff]/.test(n.ariaLabel)).map(n=>n.ariaLabel)') == []
        for anchor in ['relay', 'sync', 'install']:
            activate(f'nav a[href="#{anchor}"]')
            assert evaluate('location.hash') == f'#{anchor}'
        for anchor in ['install', 'configure', 'transfer']:
            activate(f'#relay .flow a[href="#{anchor}"]')
            assert evaluate('location.hash') == f'#{anchor}'
        browser('focus', '--selector', 'nav a[href="#relay"]')
        browser('keypress', '--key', 'Tab')
        assert evaluate('document.activeElement.getAttribute("href")') == '#sync'
        browser('keypress', '--key', 'Enter')
        assert evaluate('location.hash') == '#sync'
        for index in range(4):
            receipt = browser('click', '--selector', f'.downloads a:nth-child({index + 1})')
            assert receipt.get('effects', {}).get('downloads'), receipt
            print(f'PASS {language} {width}px download click {index + 1}: {receipt["effects"]["downloads"]}', flush=True)
        for selector in ['.path[href="#relay"]', '.path[href="#sync"]']:
            activate(selector)
            assert evaluate('location.hash') == ('#relay' if 'relay' in selector else '#sync')
        evaluate('([...document.querySelectorAll("details")].forEach(n=>n.open=true),true)')
        for identifier, text in baseline:
            activate(f'button[commandfor="{identifier}"]')
            assert subprocess.check_output(['pbpaste']).decode() == text, (language, width, identifier)
            observed_status(identifier, 'Copied' if language == 'en' else '已复制')
        if width == 390:
            browser('focus', '--selector', 'button[commandfor="source-install"]')
            browser('keypress', '--key', 'Tab')
            assert evaluate('document.activeElement.matches("pre[role=region]") && parseFloat(getComputedStyle(document.activeElement).outlineWidth)>=3')
            evaluate('(()=>{getSelection().removeAllRanges();document.activeElement.scrollLeft=0;return true})()')
            browser('keypress', '--key', 'ArrowLeft')
            browser('keypress', '--key', 'ArrowRight')
            assert evaluate('document.getElementById("source-install").parentElement.scrollLeft') > 0
            browser('keypress', '--key', 'ArrowLeft')
        evaluate('(Object.defineProperty(navigator.clipboard,"writeText",{configurable:true,value:()=>Promise.reject(new Error("test clipboard refusal"))}),true)')
        activate('button[commandfor="source-install"]')
        observed_status('source-install', 'Copy failed; select the content below manually' if language == 'en' else '复制失败，请手动选择下方内容')
        print(f'PASS observed copy feedback {language} {width}px: {evaluate("window.copyMessages")}', flush=True)
        activate('.theme-toggle')
        label = evaluate('document.querySelector(".theme-toggle").ariaLabel')
        assert label == ('Switch to dark theme' if language == 'en' else '切换深色主题'), label
        activate('.locale-toggle')
        label = evaluate('document.querySelector(".theme-toggle").ariaLabel')
        assert label == ('切换深色主题' if language == 'en' else 'Switch to dark theme'), label
        activate('.locale-toggle')
        activate('.theme-toggle')
        browser('goto', '--url', origin)
        browser('viewport', '--width', str(width), '--height', str(height),
                *(['--mobile'] if width == 390 else []))
        capture = browser('screenshot')
        destination = Path(__file__).resolve().parents[1] / 'evidence' / f'first-use-20261210-local2-{language}-{width}px.png'
        shutil.copyfile(capture['path'], destination)
        evaluate('(document.documentElement.style.scrollBehavior="auto")')
        for anchor in ['install', 'configure', 'transfer']:
            browser('focus', '--selector', f'#relay .flow a[href="#{anchor}"]')
            browser('keypress', '--key', 'Enter')
            assert abs(evaluate(f'document.getElementById("{anchor}").getBoundingClientRect().top') - 24) < 2
            capture = browser('screenshot')
            path = destination.with_name(destination.stem + f'-{anchor}.png')
            shutil.copyfile(capture['path'], path)
        evaluate('([...document.querySelectorAll("details")].forEach(n=>n.open=true),true)')
        for diagram in ['harbor', 'zot']:
            selector = f'img[src="/guides/{diagram}-webhook.svg"]'
            assert evaluate(f'document.querySelector({json.dumps(selector)}).complete && document.querySelector({json.dumps(selector)}).naturalWidth === 760')
            evaluate(f'document.querySelector({json.dumps(selector)}).scrollIntoView()')
            capture = browser('screenshot')
            shutil.copyfile(capture['path'], destination.with_name(destination.stem + f'-{diagram}.png'))
        print(f'PASS {language} {width}px: metadata, refresh, three steps, downloads, both guides, {len(baseline)} real clipboard copies, simulated clipboard refusal, theme labels, identical command bytes; screenshot={destination}', flush=True)
console = browser('console', '--limit', '100')
assert not console['truncated'] and not console['entries'], console
print('PASS browser console: no errors', flush=True)
