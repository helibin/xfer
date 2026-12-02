import './style.css'

const app = document.querySelector('#app')
const repository = 'https://github.com/ivlb/xfer'

app.innerHTML = `
  <header class="site-header" data-header>
    <a class="brand" href="#top" aria-label="Xfer home">
      <span class="brand-mark">↗</span>
      <span>Xfer</span>
    </a>
    <nav class="desktop-nav" aria-label="Primary navigation">
      <a href="#workflows">Workflows</a>
      <a href="#how-it-works">How it works</a>
      <a href="#docs">Docs</a>
    </nav>
    <div class="header-actions">
      <button class="icon-button" type="button" data-theme-toggle aria-label="Switch color theme" title="Switch color theme">◐</button>
      <a class="text-link" href="${repository}" target="_blank" rel="noreferrer">GitHub <span aria-hidden="true">↗</span></a>
      <button class="menu-button" type="button" data-menu-toggle aria-expanded="false" aria-controls="mobile-menu" aria-label="Open menu">Menu</button>
    </div>
    <div id="mobile-menu" class="mobile-menu" data-mobile-menu>
      <a href="#workflows">Workflows</a>
      <a href="#how-it-works">How it works</a>
      <a href="#docs">Docs</a>
      <a href="${repository}" target="_blank" rel="noreferrer">GitHub ↗</a>
    </div>
  </header>

  <main id="top">
    <section class="hero" aria-labelledby="hero-title">
      <div class="hero-grid"></div>
      <div class="hero-glow"></div>
      <div class="hero-copy reveal">
        <p class="eyebrow"><span class="status-dot"></span> CLI-first transfer utility</p>
        <h1 id="hero-title">Move what<br /><em>matters.</em></h1>
        <p class="hero-lede">Xfer moves files, directories, and Docker images across networks using storage you control.</p>
        <div class="hero-actions">
          <a class="button button-primary" href="#install">Start with Xfer <span aria-hidden="true">↗</span></a>
          <a class="button button-quiet" href="#workflows">See the workflows <span aria-hidden="true">↓</span></a>
        </div>
      </div>
      <div class="hero-terminal reveal reveal-delay" aria-label="Xfer terminal example">
        <div class="terminal-topline"><span class="terminal-dot red"></span><span class="terminal-dot yellow"></span><span class="terminal-dot green"></span><span class="terminal-path">xfer / transfer</span><span class="terminal-live">LIVE</span></div>
        <div class="terminal-body">
          <p><span class="prompt">$</span> xfer upload ./release --key build/latest</p>
          <p class="terminal-muted">preparing artifact <span class="terminal-bar"><i></i></span> 100%</p>
          <p class="terminal-success">✓ uploaded · sha256: 9f8c...a42d</p>
          <p><span class="prompt">$</span> xfer download build/latest -o ./release</p>
          <p class="terminal-muted">verified · 248 MB · 00:14</p>
        </div>
      </div>
      <div class="hero-foot"><span>Files · directories · images</span><span>Built for the awkward network</span></div>
    </section>

    <section class="manifesto section-pad reveal" id="how-it-works">
      <div class="section-label">01 / The idea</div>
      <div class="manifesto-content">
        <h2>A small tool for the space <span>between machines.</span></h2>
        <p>When two networks cannot meet, Xfer gives the transfer a deliberate middle step. No account. No central service. Just a CLI and your storage.</p>
      </div>
    </section>

    <section class="workflows section-pad" id="workflows">
      <div class="section-heading reveal">
        <div class="section-label">02 / Workflows</div>
        <h2>Three commands.<br /><span>One clear path.</span></h2>
      </div>
      <div class="workflow-list">
        <article class="workflow-row reveal">
          <div class="workflow-number">01</div>
          <div class="workflow-info"><h3>Upload</h3><p>Put a file, directory, or image into your relay storage.</p></div>
          <div class="workflow-command"><code>xfer upload ./release</code><button class="copy-button" type="button" data-copy="xfer upload ./release" aria-label="Copy upload command">Copy</button></div>
        </article>
        <article class="workflow-row reveal reveal-delay">
          <div class="workflow-number">02</div>
          <div class="workflow-info"><h3>Download</h3><p>Fetch it on the other side, verify it, and keep moving.</p></div>
          <div class="workflow-command"><code>xfer download build/latest -o ./release</code><button class="copy-button" type="button" data-copy="xfer download build/latest -o ./release" aria-label="Copy download command">Copy</button></div>
        </article>
        <article class="workflow-row reveal reveal-delay-2">
          <div class="workflow-number">03</div>
          <div class="workflow-info"><h3>Harbor</h3><p>Move a trusted image package into the registry your team uses.</p></div>
          <div class="workflow-command"><code>xfer harbor nginx:alpine</code><button class="copy-button" type="button" data-copy="xfer harbor nginx:alpine" aria-label="Copy Harbor command">Copy</button></div>
        </article>
      </div>
    </section>

    <section class="relay-section section-pad reveal">
      <div class="section-label">03 / A useful middle</div>
      <div class="relay-layout">
        <div class="relay-copy"><h2>Your network.<br /><span>Your storage.</span></h2><p>Xfer does not become another service to operate. Configure a Kodo relay, run the command where the source is reachable, then collect the verified result where it belongs.</p><a class="arrow-link" href="#docs">Read the model <span aria-hidden="true">↗</span></a></div>
        <div class="relay-diagram" aria-label="Source to relay to destination diagram">
          <div class="diagram-line"></div>
          <div class="diagram-node node-source"><span>01</span><strong>Source</strong><small>reachable here</small></div>
          <div class="diagram-node node-relay"><span>02</span><strong>Relay</strong><small>your Kodo space</small></div>
          <div class="diagram-node node-destination"><span>03</span><strong>Destination</strong><small>verified here</small></div>
        </div>
      </div>
    </section>

    <section class="install-section section-pad" id="install">
      <div class="install-panel reveal">
        <div class="section-label">04 / Get started</div>
        <div class="install-layout">
          <div><h2>Start local.<br /><span>Stay in control.</span></h2><p>Build the CLI, choose your relay, and keep your credentials where they already live.</p></div>
          <div class="install-code"><div class="code-line"><span>$</span> curl -fsSL https://xfer.vlb.cn/install.sh | sh</div><div class="code-line"><span>$</span> xfer init</div><div class="code-line code-comment"># then choose your Kodo config</div><button class="copy-button light" type="button" data-copy="curl -fsSL https://xfer.vlb.cn/install.sh | sh && xfer init" aria-label="Copy install commands">Copy commands</button></div>
        </div>
      </div>
    </section>

    <section class="docs-section section-pad reveal" id="docs">
      <div class="docs-copy"><div class="section-label">05 / Read next</div><h2>Useful docs,<br /><span>no ceremony.</span></h2></div>
      <div class="docs-links"><a href="${repository}/blob/main/README.md" target="_blank" rel="noreferrer"><span>Quick start</span><small>Install, configure, and run your first transfer</small><b>↗</b></a><a href="${repository}/blob/main/docs/development.md" target="_blank" rel="noreferrer"><span>Development</span><small>Monorepo layout, Make targets, and checks</small><b>↗</b></a><a href="${repository}/blob/main/docs/xfer-kodo-test.md" target="_blank" rel="noreferrer"><span>Kodo acceptance</span><small>Run the two-machine relay test safely</small><b>↗</b></a></div>
    </section>
  </main>

  <footer class="site-footer"><a class="brand" href="#top"><span class="brand-mark">↗</span><span>Xfer</span></a><span>Move what matters.</span><span>CLI-first · self-hosted · open</span></footer>
  <div class="toast" data-toast role="status" aria-live="polite"></div>
`

const toast = document.querySelector('[data-toast]')
let toastTimer

document.querySelectorAll('[data-copy]').forEach((button) => {
  button.addEventListener('click', async () => {
    const value = button.dataset.copy
    try {
      await navigator.clipboard.writeText(value)
      button.textContent = 'Copied'
      toast.textContent = 'Command copied to clipboard'
      toast.classList.add('is-visible')
      clearTimeout(toastTimer)
      toastTimer = setTimeout(() => toast.classList.remove('is-visible'), 2200)
      setTimeout(() => { button.textContent = 'Copy' }, 1800)
    } catch {
      toast.textContent = value
      toast.classList.add('is-visible')
      clearTimeout(toastTimer)
      toastTimer = setTimeout(() => toast.classList.remove('is-visible'), 3200)
    }
  })
})

const menuButton = document.querySelector('[data-menu-toggle]')
const mobileMenu = document.querySelector('[data-mobile-menu]')
menuButton.addEventListener('click', () => {
  const open = mobileMenu.classList.toggle('is-open')
  menuButton.setAttribute('aria-expanded', String(open))
  menuButton.textContent = open ? 'Close' : 'Menu'
})
mobileMenu.querySelectorAll('a').forEach((link) => link.addEventListener('click', () => {
  mobileMenu.classList.remove('is-open')
  menuButton.setAttribute('aria-expanded', 'false')
  menuButton.textContent = 'Menu'
}))

document.querySelector('[data-theme-toggle]').addEventListener('click', () => {
  document.documentElement.classList.toggle('light-mode')
})

const observer = new IntersectionObserver((entries) => {
  entries.forEach((entry) => {
    if (entry.isIntersecting) {
      entry.target.classList.add('is-visible')
      observer.unobserve(entry.target)
    }
  })
}, { threshold: 0.12 })
document.querySelectorAll('.reveal').forEach((element) => observer.observe(element))
