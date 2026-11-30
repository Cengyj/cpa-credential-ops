// Check the real run-detail dialog inside a synthetic CPA shell.
const assert = require('node:assert/strict');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const path = require('node:path');
const { createInterface } = require('node:readline');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');

async function main() {
  const fixture = spawn(process.execPath, [path.join(__dirname, 'login_ui_fixture.cjs')], { stdio: ['ignore', 'pipe', 'inherit'] });
  const exit = once(fixture, 'exit');
  let browser;
  try {
    const [line] = await once(createInterface({ input: fixture.stdout }), 'line');
    const { url, management_key } = JSON.parse(line);
    const { origin, hostname, port } = new URL(url);
    assert.equal(hostname, '127.0.0.1');
    assert(!['8317', '8318'].includes(port));
    browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' });
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, reducedMotion: 'reduce' });
    page.setDefaultTimeout(5000);
    await page.route('**/*', route => {
      assert.equal(new URL(route.request().url()).origin, origin);
      assert.equal(route.request().method(), 'GET');
      return route.continue();
    });
    await page.goto(origin + '/management.html#/auth-files');
    await page.addStyleTag({ content: `
      body { grid-template-columns: var(--sidebar, 216px) minmax(0, 1fr); }
      .floating-actions, .mobile-sidebar-actions { position: fixed; z-index: 2; top: 24px; height: 52px; background: #eee; }
      .floating-actions { right: 24px; width: 178px; }
      .mobile-sidebar-actions { display: none; }
      @media (max-width: 768px) {
        body { grid-template-columns: minmax(0, 1fr); }
        nav { display: none; }
        .floating-actions { top: 12px; right: 12px; width: 162px; height: 48px; }
        .mobile-sidebar-actions { display: block; top: 12px; left: 12px; width: 48px; height: 48px; }
      }` });
    await page.evaluate(key => {
      localStorage.setItem('credential-ops:management-key:/v0/management/plugins/credential-ops', key);
      document.body.insertAdjacentHTML('beforeend', '<div class="floating-actions"></div><div class="mobile-sidebar-actions"></div>');
    }, management_key);
    await page.getByRole('link', { name: 'Credential Ops' }).click();
    const frame = page.frameLocator('#fixture-plugin');
    await frame.locator('html.host-floating-tools body.connected').waitFor();
    await frame.locator('[data-page=operations]').click();
    const opener = frame.locator('#operations-history [data-run="fixture-run-observation"]');
    const dialog = frame.getByRole('dialog', { name: '运行详情' });
    const close = dialog.getByRole('button', { name: '关闭运行详情' });
    const heading = dialog.getByRole('heading', { name: '运行详情', exact: true });
    for (const [width, height, sidebar] of [[1440, 900, 216], [1440, 900, 60], [1024, 700, 216], [768, 512, 0], [390, 740, 0], [320, 400, 0]]) {
      await page.setViewportSize({ width, height });
      await page.evaluate(px => document.body.style.setProperty('--sidebar', px + 'px'), sidebar);
      await opener.click();
      await dialog.locator('.quality-detail-facts').waitFor();
      assert(await close.evaluate(button => button === document.activeElement));
      const original = await close.boundingBox();
      const scrolled = await dialog.locator('.quality-detail-scroll').evaluate(node => {
        node.scrollTop = node.scrollHeight;
        return node.scrollTop;
      });
      if (height <= 512) assert(scrolled > 0);
      assert.deepEqual(await close.boundingBox(), original);
      for (const control of [heading, close]) {
        const box = await control.boundingBox();
        const reachable = await page.evaluate(({ x, y, width, height }) => {
          const fractions = [0.1, 0.5, 0.9];
          return fractions.every(dx => fractions.every(dy =>
            document.elementFromPoint(x + dx * width, y + dy * height)?.id === 'fixture-plugin'));
        }, box);
        assert(reachable, `Host covers ${await control.getAttribute('aria-label') || 'heading'} at ${width}×${height} with ${sidebar}px sidebar`);
      }
      await close.click();
      await dialog.waitFor({ state: 'hidden' });
      assert(await opener.evaluate(button => button === document.activeElement));
      await opener.press('Enter');
      await dialog.locator('.quality-detail-facts').waitFor();
      await page.keyboard.press('Escape');
      await dialog.waitFor({ state: 'hidden' });
      assert(await opener.evaluate(button => button === document.activeElement));
    }
    console.log('Verified the embedded run-detail header, pointer close, Escape and focus restoration across six CPA layouts.');
  } finally { await browser?.close(); fixture.kill(); await exit; }
}

main().catch(error => { console.error(error); process.exitCode = 1; });
