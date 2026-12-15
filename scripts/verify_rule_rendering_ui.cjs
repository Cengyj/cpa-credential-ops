// Measure unchanged rule polling and verify state changes against an isolated API.
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { createInterface } = require('node:readline');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');

const prefix = '/v0/management/plugins/credential-ops';
const output = path.resolve(process.env.UI_OUTPUT || 'artifacts/lifecycle-2026-11-28/rule-rendering-ui');
const gate = () => { let release; return { wait: new Promise(resolve => { release = resolve; }), release: () => release() }; };

async function main() {
  const fixture = spawn(process.execPath, [path.join(__dirname, 'login_ui_fixture.cjs')], { stdio: ['ignore', 'pipe', 'inherit'] });
  let browser;
  try {
    const [line] = await once(createInterface({ input: fixture.stdout }), 'line');
    const info = JSON.parse(line), origin = new URL(info.url).origin;
    assert.equal(new URL(origin).hostname, '127.0.0.1'); assert(!['8317', '8318'].includes(new URL(origin).port));
    const headers = { Authorization: 'Bearer ' + info.management_key, 'Content-Type': 'application/json' };
    const connection = await (await fetch(origin + prefix + '/connection', { headers })).json();
    const configured = await fetch(origin + prefix + '/connection', { method: 'PUT', headers, body: JSON.stringify({ revision: connection.revision, mode: 'configure' }) });
    assert.equal(configured.status, 200);
    browser = await chromium.launch({ headless: true, executablePath: process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' });
    const report = { environment: '1000 fake rules and one active run; local headless Chrome, no CPU throttling or upstream calls',
      browser: browser.version(), pollCycles: 2, results: {} };
    const versions = process.env.BASELINE_UI ? [['before', path.resolve(process.env.BASELINE_UI)], ['after', null]] : [['after', null]];
    for (const [version, source] of versions) {
      const context = await browser.newContext({ viewport: { width: 1280, height: 800 }, reducedMotion: 'reduce' });
      const rules = Array.from({ length: 1000 }, (_, index) => ({ id: 'rule-' + index, revision: 3, name: '隔离规则 ' + index, status: 'detecting',
        target_scope: 'all_enabled', enabled: true, timer_active: true, scheduling_enabled: true, action: 'observe_only',
        object_types: ['oauth'], models: ['fixture-reasoner'], samples: 1, question_id: 'logic-candy', next_run: '2026-11-28T12:00:00Z' }));
      const manifest = source ? new Set(JSON.parse(await fs.readFile(path.join(source, 'public_assets.json'), 'utf8'))) : null;
      const control = { ruleReads: 0, writes: [], errors: [], failTargets: false, targetsHold: null };
      await context.addInitScript(({ key, prefix }) => { if (window === window.top) localStorage.setItem('credential-ops:management-key:' + prefix, key); }, { key: info.management_key, prefix });
      await context.route('**/*', async route => {
        const request = route.request(), url = new URL(request.url()); assert.equal(url.origin, origin);
        if (source && !url.pathname.startsWith(prefix + '/')) {
          const name = url.pathname === '/' ? 'index.html' : url.pathname.slice(1);
          assert(manifest.has(name), 'Mixed baseline asset: ' + name);
          const contentType = name.endsWith('.js') ? 'text/javascript' : name.endsWith('.css') ? 'text/css' : 'text/html';
          return route.fulfill({ contentType: contentType + ';charset=utf-8', body: await fs.readFile(path.join(source, name)) });
        }
        if (!url.pathname.startsWith(prefix + '/')) return route.continue();
        const api = url.pathname.slice(prefix.length);
        if (request.method() !== 'GET') { control.writes.push({ api, method: request.method() }); throw Error('Unexpected business write'); }
        if (api === '/rules') {
          control.ruleReads++;
          const offset = Number(url.searchParams.get('offset') || 0), limit = Number(url.searchParams.get('limit') || 100);
          return route.fulfill({ json: { items: rules.slice(offset, offset + limit), total: rules.length, offset, limit } });
        }
        if (api === '/runs' && url.searchParams.get('source') === 'scheduled_probe') return route.fulfill({ json: { items: [{ id: 'active-run', source: 'scheduled_probe',
          status: 'running', created_at: '2026-11-28T00:00:00Z', config: { rule_id: 'rule-0', auth_id: 'fixture-quality-primary', models: ['fixture-reasoner'], samples: 1, question_id: 'logic-candy' }, samples: [] }], total: 1, offset: 0 } });
        if (api === '/targets') {
          if (control.targetsHold) await control.targetsHold.wait;
          if (control.failTargets) return route.fulfill({ status: 503, json: { error: 'Synthetic directory failure' } });
        }
        return route.continue();
      });
      const page = await context.newPage(); page.setDefaultTimeout(10000);
      page.on('pageerror', error => control.errors.push(error.message));
      try {
        await page.goto(origin + '/#operations');
        await page.waitForFunction(() => document.querySelectorAll('.quality-rule').length === 1000 ||
          document.querySelector('#rules-list [aria-setsize="1000"]'));
        const bounded = await page.locator('#rules-list [aria-setsize="1000"]').count() > 0;
        const scrollTo = async ratio => {
          await page.locator('#rules-list').evaluate((list, ratio) => list.scrollTop = list.scrollHeight * ratio, ratio);
          await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
        };
        if (bounded) { await scrollTo(0.5); await page.locator('[data-rule-edit="rule-500"]').waitFor(); }
        await page.waitForLoadState('networkidle');
        await page.evaluate(() => {
          const list = document.querySelector('#rules-list'), reading = list.querySelector('[data-rule-edit="rule-500"]');
          list.scrollTop += reading.closest('article').getBoundingClientRect().top - list.getBoundingClientRect().top;
          reading.focus({ preventScroll: true });
          window.ruleReadingNode = reading;
          window.ruleReadingTop = list.scrollTop;
        });
        await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
        await page.evaluate(() => {
          const list = document.querySelector('#rules-list');
          window.ruleMutations = 0;
          window.ruleLongTasks = [];
          new MutationObserver(records => { window.ruleMutations += records.length; }).observe(list, { subtree: true, childList: true, characterData: true, attributes: true });
          new PerformanceObserver(list => window.ruleLongTasks.push(...list.getEntries().map(entry => entry.duration))).observe({ type: 'longtask' });
        });
        const initialReads = control.ruleReads;
        await page.waitForTimeout(10800);
        await page.waitForLoadState('networkidle');
        const measurement = await page.evaluate(() => ({ cards: Number(document.querySelector('.quality-rule')?.getAttribute('aria-setsize')) || document.querySelectorAll('.quality-rule').length,
          mounted: document.querySelectorAll('.quality-rule').length, total: document.querySelector('#rule-summary').textContent,
          ruleDOMNodes: document.querySelectorAll('.quality-rule *').length, mutations: window.ruleMutations, longTasksMS: window.ruleLongTasks,
          readingNodePreserved: window.ruleReadingNode === document.querySelector('[data-rule-edit="rule-500"]'),
          focusPreserved: document.activeElement === window.ruleReadingNode,
          scrollDelta: document.querySelector('#rules-list').scrollTop - window.ruleReadingTop }));
        Object.assign(measurement, { repeatedRuleGETs: control.ruleReads - initialReads, writes: control.writes.length });
        assert.equal(measurement.total, '显示 1000 / 1000 条规则');
        if (bounded) assert(measurement.mounted > 0 && measurement.mounted < 50);
        assert.equal(measurement.cards, 1000); assert(measurement.repeatedRuleGETs >= 20);
        assert(measurement.readingNodePreserved); assert(measurement.focusPreserved); assert.equal(measurement.scrollDelta, 0);
        if (version === 'after') {
          assert.equal(measurement.mutations, 0, 'Unchanged reads must not rewrite rule DOM');
          Object.assign(rules[997], { revision: 4, enabled: false, timer_active: false, status: 'paused' });
          Object.assign(rules[998], { revision: 4, enabled: true, timer_active: false });
          Object.assign(rules[999], { revision: 4, enabled: false, timer_active: false, status: 'deleting', deletion_command_id: 'fake-deletion' });
          if (bounded) await scrollTo(1);
          const held = gate(); control.targetsHold = held;
          await page.evaluate(() => document.querySelector('#refresh').click());
          await page.locator('[data-rule-timer="rule-997"]').filter({ hasText: '规则已停止' }).waitFor();
          assert.equal(await page.locator('[data-rule-timer="rule-998"]').innerText(), '定时未运行');
          assert.match(await page.locator('[data-rule-timer="rule-998"]').getAttribute('title'), /规则仍启用/);
          assert.equal(await page.locator('[data-rule-timer="rule-999"]').innerText(), '删除中');
          assert.equal(await page.locator('[data-rule-timer="rule-997"]').getAttribute('aria-checked'), 'true');
          assert(await page.locator('[data-rule-run="rule-997"]').isDisabled());
          assert(await page.locator('[data-rule-run="rule-998"]').isEnabled());
          assert(await page.locator('[data-rule-edit="rule-999"]').isDisabled());
          held.release(); control.targetsHold = null;
          await page.waitForLoadState('networkidle');
          if (bounded) {
            await page.evaluate(() => document.querySelector('#rules-list').scrollTop = window.ruleReadingTop);
            await page.waitForFunction(() => document.querySelector('[data-rule-edit="rule-501"]'));
          }
          assert(await page.evaluate(() => document.activeElement === window.ruleReadingNode && document.querySelector('#rules-list').scrollTop === window.ruleReadingTop));
          control.failTargets = true;
          await page.evaluate(() => document.querySelector('#refresh').click());
          await page.locator('[data-rule-run="rule-500"]:disabled').waitFor();
          control.failTargets = false;
          // Wait for the preceding refresh to release its single-flight guard.
          await page.locator('#refresh:enabled').evaluate(button => button.click());
          await page.locator('[data-rule-run="rule-500"]:enabled').waitFor();
          if (bounded) await scrollTo(1);
          assert.equal(await page.locator('[data-rule-timer="rule-997"]').innerText(), '规则已停止');
          const recoveredFocus = await page.evaluate(() => ({ preserved: document.activeElement === window.ruleReadingNode,
            active: document.activeElement?.outerHTML.slice(0, 250), reading: window.ruleReadingNode?.outerHTML,
            sameNode: window.ruleReadingNode === document.querySelector('[data-rule-edit="rule-500"]') }));
          assert(recoveredFocus.preserved, JSON.stringify(recoveredFocus));
          await page.screenshot({ path: path.join(output, 'changed-state.png') });
          measurement.latestStateDuringSlowRead = true;
          measurement.permissionFailureAndRecovery = true;
        }
        assert.deepEqual(control.errors, []); assert.deepEqual(control.writes, []);
        report.results[version] = measurement;
      } finally { control.targetsHold?.release(); await context.close(); }
    }
    await fs.writeFile(path.join(output, 'report.json'), JSON.stringify(report, null, 2) + '\n');
    console.log(JSON.stringify({ passed: true, report: path.join(output, 'report.json'), results: report.results }));
  } finally { await browser?.close(); fixture.kill(); }
}
fs.mkdir(output, { recursive: true }).then(main).catch(error => { console.error(error); process.exitCode = 1; });
