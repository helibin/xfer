// Use an installed Playwright; override its module/executable paths for local caches.
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'

const require = createRequire(import.meta.url)
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')
const browser = await chromium.launch({ headless: true, executablePath: process.env.PLAYWRIGHT_EXECUTABLE })
try {
  for (const [width, height, mobile] of [[1440, 900, false], [390, 844, false], [390, 844, true]]) {
    const page = await browser.newPage({ viewport: { width, height }, isMobile: mobile, hasTouch: mobile, reducedMotion: 'reduce' })
    const errors = []
    page.on('pageerror', error => errors.push(error.message))
    await page.goto('http://localhost:4173/')
    await page.locator('#install summary').focus()
    await page.keyboard.press('Enter')
    const ids = await page.locator('pre').evaluateAll(elements => elements.filter(e => e.scrollWidth > e.clientWidth).map(e => e.querySelector('code').id))
    assert(ids.length > 0, 'Expected overflowing code to test')
    for (const id of ids) {
      const region = page.locator('pre').filter({ has: page.locator(`#${id}`) })
      await page.locator(`button[commandfor="${id}"]`).focus()
      await page.keyboard.press('Tab')
      const before = await region.evaluate(e => {
        window.lastScrollKey = null
        e.addEventListener('keydown', event => { window.lastScrollKey = { key: event.key, trusted: event.isTrusted, prevented: event.defaultPrevented } }, { once: true })
        return { active: document.activeElement === e, visible: e.matches(':focus-visible'), outline: getComputedStyle(e).outlineWidth, name: e.getAttribute('aria-label'), role: e.getAttribute('role'), left: e.scrollLeft, overflow: e.scrollWidth - e.clientWidth, textX: e.firstElementChild.getBoundingClientRect().x }
      })
      assert(before.active && before.visible && parseFloat(before.outline) >= 3 && before.name && before.role === 'region', JSON.stringify(before))
      if (id === 'source-install' && width === 390 && !mobile) await page.screenshot({ path: fileURLToPath(new URL('../evidence/keyboard-390-before.png', import.meta.url)) })
      await page.keyboard.press('ArrowRight')
      await page.waitForFunction(([id, distance]) => document.getElementById(id).parentElement.scrollLeft >= distance, [id, Math.min(32, before.overflow)])
      // Native keyboard scrolling animates even with reduced motion; finish before reversing.
      await region.evaluate(e => new Promise(resolve => {
        let previous = e.scrollLeft, stable = 0
        function frame() {
          stable = e.scrollLeft === previous ? stable + 1 : 0
          previous = e.scrollLeft
          if (stable >= 4) resolve()
          else requestAnimationFrame(frame)
        }
        requestAnimationFrame(frame)
      }))
      const after = await region.evaluate(e => ({ left: e.scrollLeft, textX: e.firstElementChild.getBoundingClientRect().x, pageWidth: document.documentElement.scrollWidth, key: window.lastScrollKey }))
      assert(after.left > before.left && after.textX < before.textX && after.pageWidth === width, JSON.stringify(after))
      assert.deepEqual(after.key, { key: 'ArrowRight', trusted: true, prevented: false })
      if (id === 'source-install' && width === 390 && !mobile) await page.screenshot({ path: fileURLToPath(new URL('../evidence/keyboard-390-after.png', import.meta.url)) })
      await page.keyboard.press('ArrowLeft')
      await page.waitForFunction(id => document.getElementById(id).parentElement.scrollLeft === 0, id)
      console.log(`PASS ${width}px mobile=${mobile} ${id}: Tab focus/name/3px outline; ArrowRight ${after.left}px visible text shift; ArrowLeft 0; page ${after.pageWidth}px`)
    }
    assert.deepEqual(errors, [])
    await page.close()
  }
} finally {
  await browser.close()
}
