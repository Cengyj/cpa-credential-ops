// Record trusted clicks and their exact static DOM paths on the final frontend with synthetic data.
const assert = require('node:assert/strict');
const { spawn } = require('node:child_process');
const { createHash } = require('node:crypto');
const { once } = require('node:events');
const fs = require('node:fs/promises');
const path = require('node:path');
const { createInterface } = require('node:readline');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');

const prefix = '/v0/management/plugins/credential-ops';
const output = path.resolve(process.env.UI_OUTPUT || 'artifacts/disclosure-controls');
const task = { ref: 'account_job:fixture-job-failed', id: 'fixture-job-failed', domain: 'accounts', kind: 'login', source: 'manual',
  status: 'failed', active: false, needs_attention: true, object: { id: 'fixture-failed', label: '合成失败任务' },
  summary: '登录失败', allowed_actions: ['view'], href: '#login?job=fixture-job-failed' };
const plans = ['free','go','plus','pro','prolite','business_premium','team','enterprise','edu','unknown'];

function recordNextClick(node) {
  function staticSelector(element) {
    if (element.id) return '#' + CSS.escape(element.id);
    const tag = element.localName;
    const siblings = [...element.parentElement.children].filter(sibling => sibling.localName === tag);
    return staticSelector(element.parentElement) + ' > ' + tag + ':nth-of-type(' + (siblings.indexOf(element) + 1) + ')';
  }
  const selector = staticSelector(node);
  node.addEventListener('click', event => {
    window.lastDisclosureControl = { selector, trusted: event.isTrusted,
      matchedTarget: node.contains(event.target), event: event.type,
      disclosureSelector: node.localName === 'summary' ? staticSelector(node.parentElement) : undefined };
  }, { once: true, capture: true });
  window.lastDisclosureControl = null;
}

async function main() {
  await fs.mkdir(output, { recursive: true });
  const child = spawn(process.execPath, [path.join(__dirname, 'login_ui_fixture.cjs')], { stdio: ['ignore','pipe','inherit'] });
  const exited = once(child, 'exit');
  let browser, context;
  const report = { level: 'B', result: 'failed', controls: [], writes: [], browserErrors: [], sourceHashes: {}, cleanup: null };
  try {
    const [line] = await Promise.race([once(createInterface({ input: child.stdout }), 'line'), exited.then(() => { throw Error('Fixture stopped before startup'); })]);
    const info = JSON.parse(line), local = new URL(info.url), origin = local.origin;
    assert.equal(info.fixture, 'synthetic-plugin-ui'); assert.equal(info.pid, child.pid);
    assert.equal(local.hostname, '127.0.0.1'); assert(!['8317','8318'].includes(local.port));
    browser = await chromium.launch({ headless: true, executablePath: process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' });
    context = await browser.newContext({ viewport: { width: 1280, height: 720 }, reducedMotion: 'reduce' });
    const page = await context.newPage();
    page.setDefaultTimeout(6000);
    page.on('pageerror', error => report.browserErrors.push(error.message));
    const assets = require('../plugin/ui/public_assets.json'), hashes = [];
    page.on('response', response => {
      const u = new URL(response.url()), asset = u.pathname.slice(1) || 'index.html';
      if (u.origin === origin && assets.includes(asset) && response.status() === 200) {
        hashes.push(response.body().then(body => { report.sourceHashes[asset] = createHash('sha256').update(body).digest('hex'); }));
      }
    });
    let empty = true;
    await context.route('**/*', async route => {
      const req = route.request(), u = new URL(req.url());
      assert.equal(u.origin, origin);
      if (!u.pathname.startsWith(prefix + '/')) return route.continue();
      const api = u.pathname.slice(prefix.length);
      if (req.method() !== 'GET') {
        if (api === '/login/accounts/inspect' && req.method() === 'POST') {
          const body = req.postDataJSON(); assert.deepEqual(body, { id: 'fixture-enabled' });
          const id = req.headers()['idempotency-key']; assert(id);
          report.writes.push({ method: 'POST', path: api, selected: body.id, hasCommandID: true, forwarded: false });
          return route.fulfill({ status: 202, json: { id, kind: 'inspection', status: 'completed', total: 1, completed: 1 } });
        }
        report.writes.push({ method: req.method(), path: api, forwarded: false });
        return route.fulfill({ status: 405, json: { code: 'unexpected_write' } });
      }
      if (empty && api === '/login/accounts') return route.fulfill({ json: { items: [] } });
      if (api === '/tasks') return route.fulfill({ json: { items: [task], counts: { total: 1, attention: 1, active: 0 }, has_more: false, next_cursor: '' } });
      if (api === '/tasks/detail' && u.searchParams.get('ref') === task.ref) return route.fulfill({ json: task });
      return route.continue();
    });
    const el = selector => page.locator(selector);
    const hidden = selector => el(selector).waitFor({ state: 'hidden' });
    const shown = selector => el(selector).waitFor({ state: 'visible' });
    const content = (selector, text) => el(selector).filter({ hasText: text }).waitFor();
    async function click(selector, label, expected, check) {
      const control = el(selector); assert.equal(await control.count(), 1, selector);
      await control.evaluate(recordNextClick);
      await control.click();
      const actualEvent = await page.evaluate(() => window.lastDisclosureControl);
      assert(actualEvent?.trusted && actualEvent?.matchedTarget, selector);
      const result = await check();
      report.controls.push({ label, locator: selector, ...actualEvent, expected, observed: result });
    }
    async function disclosure(selector, label, expected) {
      const body = el(selector).locator('..');
      assert(!(await body.evaluate(node => node.open)));
      await click(selector, label, '展开，显示规定说明', async () => {
        assert(await body.evaluate(node => node.open));
        const text = await body.innerText(); assert.match(text, expected);
        return { open: true, textMatched: expected.source };
      });
      await click(selector, label, '再次点击折叠', async () => {
        assert(!(await body.evaluate(node => node.open)));
        return { open: false };
      });
    }
    await page.goto(origin); await el('#login-connect').click();
    await el('#management-key').fill(info.management_key); await el('#connection-form button[type="submit"]').click();
    await shown('#login-workbench[data-accounts-loaded] #account-empty');
    await click('#account-empty a[href="#manual"]','空账号页测试已有 CPA 凭证','进入智商测试工作区',async () => {
      await shown('#page-manual'); assert.equal(new URL(page.url()).hash, '#manual'); return { workspace: 'manual' };
    });
    empty = false;
    await el('[data-page="login"]').click(); await shown('[data-account-row="fixture-enabled"]');
    await el('#account-settings-open').click(); await shown('#account-upload-plans:not(:disabled)');
    await disclosure('[aria-labelledby="global-network-title"] details > summary', '代理格式与使用顺序', /账号指定 → 默认登录代理 → CPA 凭证代理 → 直接连接/);
    await disclosure('[aria-labelledby="account-upload-title"] details > summary','排除后的处理',/命中套餐时跳过上传/);
    for (const value of plans) {
      const selector = '#account-upload-plans input[value="' + value + '"]';
      assert(!(await el(selector).isChecked()));
      for (const selected of [true, false]) {
        await click(selector, '不上传套餐 ' + value, selected ? '仅所选套餐勾选' : '撤销勾选，恢复初始集合', async () => {
          const values = await el('#account-upload-plans input:checked').evaluateAll(nodes => nodes.map(node => node.value));
          assert.deepEqual(values, selected ? [value] : []);
          return { current: value, checked: selected, checkedCount: values.length };
        });
      }
    }
    await click('#login-settings-dialog header [data-account-surface-close="settings"]','全局设置标题栏关闭','对话框关闭，未保存勾选',async () => {
      await hidden('#login-settings-dialog'); assert.deepEqual(report.writes, []); return { open: false, settingsWrites: 0 };
    });
    await el('#account-settings-open').click(); assert.equal(await el('#account-upload-plans input:checked').count(), 0);
    await el('#login-settings-dialog footer [data-account-surface-close="settings"]').click();
    for (const area of ['header','footer']) {
      await el('#account-history-open').click(); await shown('#login-history-dialog[open]');
      await click('#login-history-dialog '+area+' [data-account-surface-close="tasks"]', '历史记录'+(area === 'header' ? '标题栏关闭' : '页脚关闭'), '历史框关闭，焦点回历史入口', async () => {
        await hidden('#login-history-dialog');
        await page.waitForFunction(() => document.activeElement.id === 'account-history-open');
        return { open: false, focus: 'account-history-open' };
      });
    }
    await el('[data-account-id="fixture-enabled"][data-account-action="reset_totp"]').click();
    await disclosure('#account-security-notes > summary','操作须知',/新密钥先保存[\s\S]*异常时停止/);
    await el('#account-security-close').click(); await hidden('#account-security-dialog');
    await el('[data-account-id="fixture-enabled"][data-account-action="more"]').click();
    await click('#account-actions-menu [data-account-menu-action="inspect"]','巡检此账号','仅对选中账号受理一次巡检，登录与安全写均为零',async () => {
      await content('#account-batch-note','1/1');
      assert.equal(report.writes.length,1); assert.equal(report.writes[0].selected,'fixture-enabled');
      return { selected: 'fixture-enabled', completed: 1, total: 1, simulatedInspectionSubmissions: 1 };
    });
    await el('[data-page="operations"]').click(); await el('#rule-new:enabled').click();
    await disclosure('#rule-policy-summary > summary','保存后的规则策略',/401.*402.*429.*指定模型不支持.*停用/);
    await click('#rule-form header [data-close="rule-dialog"]','关闭规则编辑器图标','干净表单关闭，焦点返回新增规则',async () => {
      await hidden('#rule-dialog'); await page.waitForFunction(() => document.activeElement.id === 'rule-new'); return { open: false, focus: 'rule-new' };
    });
    await el('#rule-new').click(); await el('#rule-name').fill('fixture-draft-only');
    await click('#rule-form footer [data-close="rule-dialog"]','规则页脚取消','有草稿时出现放弃确认',async () => {
      await shown('#action-dialog[open]'); assert(await el('#rule-dialog').isVisible()); return { discardConfirmation: true, editorStillOpen: true };
    });
    // The generic confirmation header uses a text button on the current frontend.
    await click('#action-form .dialog-heading [data-close="action-dialog"]','确认窗口标题栏关闭','保留未保存草稿并关闭确认',async () => {
      await hidden('#action-dialog'); assert.equal(await el('#rule-name').inputValue(),'fixture-draft-only'); return { confirmationOpen: false, draftPreserved: true };
    });
    await el('#rule-form footer [data-close="rule-dialog"]').click(); await el('#action-confirm').click(); await hidden('#rule-dialog');
    await page.goto(origin + '/#tasks/' + encodeURIComponent(task.ref)); await content('.task-detail-heading','合成失败任务');
    await click('#tasks-detail-panel a.task-back[href="#tasks"]','返回后台任务','返回列表并恢复原任务项，不重复提交',async () => {
      await shown('#tasks-list-panel'); await hidden('#tasks-detail-panel'); await content('#tasks-list .task-title','合成失败任务'); return { workspace: 'tasks', detailOpen: false, taskPresent: true };
    });
    assert.deepEqual(report.browserErrors, []); assert.equal(report.writes.length,1);
    await Promise.all(hashes);
    const manifest = process.env.UI_PACKAGE_MANIFEST && JSON.parse(await fs.readFile(process.env.UI_PACKAGE_MANIFEST, 'utf8'));
    assert.deepEqual(Object.keys(report.sourceHashes).sort(), [...assets].sort());
    if (manifest) { assert.deepEqual(report.sourceHashes, manifest.ui_source_sha256); report.packageUI = manifest.ui_version; }
    report.result='passed';
  } finally {
    await context?.close(); await browser?.close(); child.kill('SIGTERM'); await exited;
    report.cleanup='Browser and fixture closed, transient selections discarded; one synthetic inspection was intercepted in memory and forwarded zero times.';
    await fs.writeFile(path.join(output,'exact-controls.json'), JSON.stringify(report,null,2)+'\n');
  }
  console.log(JSON.stringify({result:report.result,trustedClicks:report.controls.length,exactControlPaths:new Set(report.controls.map(item=>item.selector)).size,syntheticWrites:report.writes.length}));
}
main().catch(error=>{console.error(error);process.exitCode=1;});
