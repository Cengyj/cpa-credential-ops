// Exercise the current layout helpers without visiting an installed host.
const assert = require('node:assert/strict');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { createInterface } = require('node:readline');
const fs = require('node:fs/promises');
const path = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const checkRuleLayout = require('./rule_editor_layout.cjs');
const checkWorkspace = require('./quality_workspace_layout.cjs');
const checkManual = require('./manual_workspace_layout.cjs');
const checkAccount = require('./account_surface_layout.cjs');

const frameSettled = frame => frame.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve(true)))));
const sizes = [[1064, 719], [390, 844], [320, 700]];

async function verify() {
  const fixture = spawn(process.execPath, [path.resolve('scripts/login_ui_fixture.cjs')], { stdio: ['ignore','pipe','inherit'] });
  const exit = once(fixture, 'exit');
  const output = process.env.UI_OUTPUT;
  let browser;
  try {
    const [line] = await once(createInterface({input:fixture.stdout}), 'line');
    const info = JSON.parse(line), {origin, hostname, port} = new URL(info.url);
    assert.equal(fixture.pid, info.pid);
    assert.equal(info.fixture, 'synthetic-plugin-ui');
    assert.equal(info.model_execution, 'disabled');
    assert.equal(hostname, '127.0.0.1');
    assert(!['8317', '8318'].includes(port));
    if (output) await fs.mkdir(output, {recursive:true});
    browser = await chromium.launch({executablePath:process.env.CHROME_PATH, args:['--disable-background-networking','--hide-scrollbars']});
    const observations = {browser:browser.version(), states:[], errors:[], unexpectedRequests:[]};
    for (const [width, height] of sizes) for (const theme of ['light', 'white', 'dark']) {
      const context = await browser.newContext({locale:'zh-CN', timezoneId:'Asia/Shanghai', reducedMotion:'reduce', viewport:{width, height:height+120}});
      try {
        const page = await context.newPage();
        page.setDefaultTimeout(8000);
        page.on('pageerror', error => observations.errors.push(error.message));
        await context.route('**/*', route => {
          const request = route.request(), url = new URL(request.url());
          if (url.origin !== origin || request.method() !== 'GET') {
            observations.unexpectedRequests.push(request.method() + ' ' + url.pathname);
            return route.abort();
          }
          return route.continue();
        });
        await page.goto(origin + '/embedded.html?demo=1&page=operations&theme=' + theme);
        const iframe = page.locator('#fixture-plugin');
        const frame = await (await iframe.elementHandle()).contentFrame();
        const headerHeight = await iframe.evaluate(node => node.getBoundingClientRect().top);
        await page.setViewportSize({width, height:height+Math.round(headerHeight)});
        await frame.waitForFunction(([w,h]) => innerWidth === w && innerHeight === h, [width,height]);
        await frame.locator('#rule-new:enabled').waitFor();
        await frame.locator('html[data-theme-source="host"][data-theme="'+theme+'"]').waitFor({state:'attached'});
        const row = {theme, width, height, quality:await checkWorkspace(frame.locator('.quality-workspace'))};
        const saveShot = async name => {
          if (output) await iframe.screenshot({path:path.join(output, name+'-'+theme+'-'+width+'.png'), animations:'disabled'});
        };
        const editor = frame.locator('#rule-dialog');
        await frame.locator('#rule-new').click();
        await editor.waitFor();
        await frameSettled(frame);
        row.editor = await checkRuleLayout(editor);
        const shape = () => editor.evaluate(node => {
          const box = selector => {
            const r = node.querySelector(selector).getBoundingClientRect();
            return [r.left,r.top,r.width,r.height];
          };
          return [box('.rule-masthead'), box('.editor-footer')];
        });
        const outer = await shape();
        await saveShot('editor');
        await editor.locator('.rule-form-scroll').evaluate(node => { node.scrollTop = node.scrollHeight; });
        assert.deepEqual(await shape(), outer);
        await editor.locator('button[type=submit]').click();
        await frame.locator('#rule-name[aria-invalid=true]:focus').waitFor();
        await frameSettled(frame);
        const field = await frame.locator('#rule-name').evaluate(node => {
          const input = node.getBoundingClientRect(), area = node.closest('.rule-form-scroll').getBoundingClientRect();
          return {focused:node===document.activeElement, visible:input.top>=area.top-1 && input.bottom<=area.bottom+1,
            reachable:document.elementFromPoint(input.left+input.width/2,input.top+input.height/2)===node,
            described:node.getAttribute('aria-describedby')?.split(' ').includes('rule-name-error')};
        });
        assert.deepEqual(field, {focused:true,visible:true,reachable:true,described:true});
        row.validation = field;
        assert.deepEqual(await shape(), outer);
        await saveShot('first-error');
        await page.keyboard.press('Escape');
        await frame.locator('#rule-new:focus').waitFor();
        await frame.locator('[data-page=manual]').click();
        await frame.locator('#run-form').waitFor();
        row.manual = await checkManual(frame.locator('.manual-workbench'));
        await frame.locator(width >= 960 ? '[data-manual-view=history]' : '[data-manual-pane=history]').click();
        await frame.locator('#history-list [data-run="fixture-run-complete"]').click();
        await frame.locator('#sample-list .answer-text').first().waitFor();
        row.answers = await checkManual(frame.locator('.manual-workbench'));
        if (width >= 960) {
          await frame.locator('#reading-toggle').click();
          row.expanded = await checkManual(frame.locator('.manual-workbench'));
          await saveShot('expanded');
        }
        await frame.locator('[data-page=login]').click();
        for (const type of ['history','settings']) {
          await frame.locator('#account-'+type+'-open:enabled').click();
          const dialog = frame.locator('#login-'+type+'-dialog');
          await dialog.waitFor();
          row[type] = await checkAccount(dialog);
          await page.keyboard.press('Escape');
          await frame.locator('#account-'+type+'-open:focus').waitFor();
        }
        const resources = await frame.evaluate(() => performance.getEntriesByType('resource')
          .map(e => new URL(e.name).pathname).filter(name => /\.(css|js)$/.test(name)));
        assert.equal(resources.filter(name => name.endsWith('/style.css')).length, 1);
        assert.equal(resources.filter(name => name.endsWith('/accounts.css')).length, 1);
        assert.equal(new Set(resources).size, resources.length, 'Only one request per static dependency');
        observations.states.push(row);
      } finally { await context.close(); }
    }
    assert.deepEqual(observations.errors, []);
    assert.deepEqual(observations.unexpectedRequests, []);
    if (output) await fs.writeFile(path.join(output, 'surfaces.json'), JSON.stringify(observations, null, 2)+'\n');
    console.log('9 exact iframe sizes and themes, four layout helpers, error focus and Esc verified. GET only.');
  } finally {
    await browser?.close();
    fixture.kill('SIGTERM');
    await exit;
  }
}
verify().catch(error => { console.error(error); process.exitCode = 1; });
