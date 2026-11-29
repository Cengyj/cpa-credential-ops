// Read-only acceptance against the installed CPA page. Supply its authorized key on stdin.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { createHash } = require('node:crypto');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const origin = 'http://127.0.0.1:8318';
const prefix = '/v0/management/plugins/credential-ops';
const panel = origin + '/management.html#/plugin-pages/credential-ops/0';
const resource = '/v0/resource/plugins/credential-ops/';
const output = process.argv[2];
const before = process.argv.includes('--baseline');
const zoom = process.argv.includes('--zoom');
const markersOnly = process.argv.includes('--markers-only');
let stage = 'preflight';

async function hostHit(page, button) {
  const box = await button.boundingBox();
  assert(box);
  const hits = await page.evaluate(({ x, y, width, height }) => {
    return [0.1, 0.5, 0.9].map(fraction => {
      const hit = document.elementFromPoint(x + width * fraction, y + height / 2);
      return hit?.closest('.floating-actions') ? 'host-toolbar' : hit?.matches('iframe') ? 'iframe' : 'outside-iframe';
    });
  }, box);
  const inFrame = await button.evaluate(node => {
    const rect = node.getBoundingClientRect();
    return [0.1, 0.5, 0.9].map(fraction =>
      node.contains(document.elementFromPoint(rect.x + rect.width * fraction, rect.y + rect.height / 2)));
  });
  return { hits, inFrame, box };
}

function measurePolicyContrast() {
  function channels(css) {
    const values = css.match(/[\d.]+/g).map(Number);
    return values.slice(0, 3).map(v => v / (css.startsWith('color(') ? 1 : 255)).concat(values[3] ?? 1);
  }
  function background(element) {
    if (!element) return [1, 1, 1];
    const [r,g,b,alpha] = channels(getComputedStyle(element).backgroundColor);
    return alpha === 1 ? [r,g,b] : background(element.parentElement).map((v,i) => v * (1-alpha) + [r,g,b][i] * alpha);
  }
  function luminance(rgb) {
    return rgb.slice(0, 3).reduce((sum, value, i) =>
      sum + [0.2126,0.7152,0.0722][i] * (value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4), 0);
  }
  return ['summary','dt','dd'].map(selector => {
    const element = document.querySelector('#rule-policy-summary '+selector), style = getComputedStyle(element);
    const a = luminance(channels(style.color)), b = luminance(background(element));
    return { selector, pixels: parseFloat(style.fontSize), ratio: Number(((Math.max(a,b)+0.05) / (Math.min(a,b)+0.05)).toFixed(2)) };
  });
}

const actionStates = {
  disabled: '已记录 CPA 停用', deleted: '已记录 CPA 删除', restored: '已记录 CPA 恢复启用',
  acknowledged: '已人工核对处置', externally_enabled: '已核实 CPA 当前启用', entry_missing: '原条目已不在 CPA 目录中',
  precondition_failed: '处置条件已变化，写入已中止', disable_pending: '正在由 CPA 停用凭证',
  delete_pending: '正在移除凭证', restore_pending: '正在恢复凭证', attention: '处置结果待核对'
};
const pauseLabel = '历史独立质量暂停归属已保留';
function countState(counts, state) {
  const key = Object.hasOwn(actionStates, state) ? state : 'unrecognized';
  counts[key] = (counts[key] || 0) + 1;
}

async function verifyInstalledMarkers(page, frame, key) {
  const result = { rules: 0, rulesWithHandling: 0, cleanRulesChecked: 0, handlingStates: {}, orphaned: 0,
    acknowledgeControls: 0, enabledControls: 0, listStates: {}, detailStates: {}, taskPages: 0, taskDetails: 0, comparisonGets: 0 };
  async function read(suffix) {
    const res = await fetch(origin + prefix + suffix, {headers:{Authorization:'Bearer '+key},redirect:'error'});
    assert.equal(res.status, 200);
    result.comparisonGets++;
    return res.json();
  }
  async function readAfter(endpoint, matches, interact) {
    const [response] = await Promise.all([page.waitForResponse(response => {
      const url = new URL(response.url());
      return url.origin === origin && url.pathname === prefix + endpoint && response.frame() === frame &&
        response.request().method() === 'GET' && matches(url.searchParams);
    }), interact()]);
    assert.equal(response.status(), 200);
    return response.json();
  }
  async function byAttribute(selector, attribute, value) {
    const escaped = await frame.evaluate(text => CSS.escape(text), value);
    return frame.locator(selector + '[' + attribute + '=' + escaped + ']');
  }
  stage = 'marker rule directory';
  await frame.locator('[data-page=operations]').click();
  await frame.locator('#rule-new:enabled').waitFor();
  await frame.waitForFunction(() => /^显示\s*\d+\s*\/\s*\d+\s*条规则/.test(document.querySelector('#rule-summary').textContent));
  const rules = [], seenRules = new Set();
  let orphaned = [];
  for (;;) {
    const data = await read('/rules?limit=100&offset=' + rules.length);
    assert(Array.isArray(data.items) && Number.isSafeInteger(data.total) && data.total >= 0);
    if (!rules.length) { orphaned = data.orphaned_handling || []; result.rules = data.total; }
    assert.equal(data.total, result.rules);
    for (const {id, handling = [], status, deletion_command_id} of data.items) {
      assert(id && !seenRules.has(id) && Array.isArray(handling));
      seenRules.add(id); rules.push({id,handling,deleting:status === 'deleting' || !!deletion_command_id});
    }
    if (rules.length === data.total) break;
    assert(data.items.length && rules.length < data.total);
  }
  const cardIDs = await frame.locator('#rules-list [data-rule-select]').evaluateAll(nodes => nodes.map(node => node.dataset.ruleSelect));
  assert.deepEqual(new Set(cardIDs),seenRules); assert.equal(cardIDs.length,rules.length);
  assert(Array.isArray(orphaned));
  let providerVerified;
  async function checkHandling(panel, records, ruleID = '', deleting = false) {
    if (!records.length) { assert.equal(await panel.count(),0); return; }
    await panel.locator('summary').click();
    const rowNodes = panel.locator('.quality-handling-records > div[data-key]');
    await rowNodes.first().waitFor({state:'attached'});
    const rows = await rowNodes.evaluateAll(nodes => nodes.map(node => {
      const buttons = [...node.querySelectorAll('[data-handling-ack]')].map(button => ({
        rule:button.dataset.handlingRule,auth:button.dataset.handlingAuth,action:button.dataset.handlingAck,enabled:!button.disabled
      }));
      return {key:node.dataset.key,text:node.querySelector('span').textContent,buttons};
    }));
    assert.equal(rows.length, records.length);
    for (const record of records) {
      const row = rows.find(item => item.key === 'handling:' + JSON.stringify([record.action_id, record.auth_id]));
      assert(row && record.auth_id && row.text.includes(record.auth_id));
      countState(result.handlingStates, record.state);
      const paused = record.operation === 'pause_credential';
      const review = record.state === 'attention' && !paused && !!record.action_id;
      const errorSource = record.upstream_condition || record.catalog_missing_model || record.error_source?.condition || record.error_source?.catalog_missing;
      const label = paused ? pauseLabel : record.state === 'disabled' ? (errorSource ? '已按错误规则停用' : '已记录答错停用')
        : record.state === 'deleted' ? '已记录 CPA 删除' : ['disable_pending','delete_pending','restore_pending','attention'].includes(record.state)
        ? actionStates[record.state] : Object.hasOwn(actionStates, record.state) ? '本次处置关联已结束' : '处置状态未识别';
      assert(row.text.includes(label));
      if (paused) assert(!row.text.includes('手动启用后'));
      assert.equal(typeof record.can_acknowledge, 'boolean');
      assert.equal(row.buttons.length, Number(review));
      if (!review) { assert.equal(record.can_acknowledge,false); continue; }
      const button = row.buttons[0];
      assert.equal(button.rule,ruleID); assert.equal(button.auth,record.auth_id); assert.equal(button.action,record.action_id);
      let eligible = record.can_acknowledge && !deleting;
      if (eligible && /^codex:apikey:[0-9a-f]{12}(?:-[1-9][0-9]*)?$/.test(record.auth_id)) {
        if (providerVerified === undefined) providerVerified = (await read('/targets?limit=1&offset=0')).provider_directory_verified !== false;
        eligible &&= providerVerified;
      }
      assert.equal(button.enabled,eligible);
      result.acknowledgeControls++; if (button.enabled) result.enabledControls++;
      if (record.acknowledge_group_size > 0) assert(row.text.includes(record.acknowledge_group_size + ' 条成员关联'));
    }
    await panel.locator('summary').click();
  }
  stage = 'marker rule controls';
  for (const rule of rules) {
    if (!rule.handling.length && result.cleanRulesChecked) continue;
    const button = await byAttribute('#rules-list button','data-rule-select',rule.id);
    if (await button.getAttribute('aria-pressed') !== 'true') await button.click();
    await frame.waitForFunction(id => document.querySelector('[data-rule-select][aria-pressed="true"]')?.dataset.ruleSelect === id, rule.id);
    await checkHandling(await byAttribute('details','data-rule-handling',rule.id),rule.handling,rule.id,rule.deleting);
    if (rule.handling.length) result.rulesWithHandling++; else result.cleanRulesChecked++;
  }
  await checkHandling(frame.locator('details[data-orphaned-handling]'),orphaned);
  result.orphaned = orphaned.length;
  stage = 'marker task list and details';
  await frame.evaluate(() => { location.hash = '#tasks'; });
  await frame.locator('#page-tasks').waitFor();
  await frame.locator('#tasks-refresh:enabled').waitFor();
  const taskQuery = cursor => params => params.get('kind') === 'credential_action' && (params.get('cursor') || '') === cursor;
  let cursor = '';
  let list = await readAfter('/tasks',taskQuery(cursor),() => frame.locator('#tasks-kind').selectOption('credential_action'));
  const seen = new Set();
  function checkTask(task, actual) {
    assert.equal(task.kind,'credential_action');
    const expected = task.outcome_unknown ? '处置结果待核对' : task.disposition === 'pause_credential' && task.status === 'disabled' ? pauseLabel
      : Object.hasOwn(actionStates,task.status) ? actionStates[task.status] : '状态待核对';
    assert.equal(actual,expected);
    if (['disable_pending','delete_pending','restore_pending'].includes(task.status)) assert(task.active && !task.outcome_unknown);
  }
  for (;;) {
    assert(Array.isArray(list.items) && list.counts && !list.partial);
    result.taskPages++;
    await frame.waitForFunction(() => document.querySelector('#tasks-list').getAttribute('aria-busy') === 'false');
    const rows = frame.locator('#tasks-list .task-row');
    assert.equal(await rows.count(), list.items.length);
    for (const task of list.items) {
      assert(task.ref && !seen.has(task.ref)); seen.add(task.ref);
      const row = await byAttribute('#tasks-list .task-row','data-key',task.ref);
      checkTask(task,await row.locator('.task-state').innerText());
      assert.equal(await row.locator('.task-title').innerText(), task.object.id || task.object.label);
      countState(result.listStates,task.status);
      const data = await readAfter('/tasks/detail',params => params.get('ref') === task.ref,() => row.locator('.task-title').click());
      const detail = data.task || data, content = frame.locator('#tasks-detail-content');
      assert.equal(detail.ref,task.ref); assert.equal(detail.object.id,task.object.id);
      await content.locator('.task-detail-heading').waitFor();
      checkTask(detail,await content.locator('.task-state').innerText());
      assert.equal(await content.locator('h3').innerText(), detail.object.id || detail.object.label);
      assert.equal(await content.locator('[data-key=unknown]').count(),Number(!!detail.outcome_unknown));
      countState(result.detailStates,detail.status); result.taskDetails++;
      await readAfter('/tasks',taskQuery(cursor),() => frame.locator('.task-back').click());
      await frame.waitForFunction(() => document.querySelector('#tasks-list').getAttribute('aria-busy') === 'false');
    }
    if (!list.has_more) { assert.equal(seen.size,list.counts.total); break; }
    assert(list.next_cursor && cursor !== list.next_cursor);
    cursor = list.next_cursor;
    list = await readAfter('/tasks',taskQuery(cursor),() => frame.locator('#tasks-next:enabled').click());
  }
  if (!seen.size) assert.match(await frame.locator('#tasks-list').innerText(),/没有符合条件的后台任务/);
  await frame.locator('[data-page=operations]').click();
  return result;
}

async function main() {
  const key = fs.readFileSync(0, 'utf8').trim();
  assert(key && output);
  assert(!(markersOnly && (before || zoom)));
  const statusResponse = await fetch(origin + prefix + '/connection', { headers: { Authorization: 'Bearer ' + key }, redirect: 'error' });
  assert.equal(statusResponse.status, 200);
  const status = await statusResponse.json();
  assert.equal(status.state, 'ready');
  assert(!status.can_migrate);
  fs.mkdirSync(path.dirname(output),{recursive:true});
  const options = { headless: true, executablePath: process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    args: ['--disable-background-networking', '--no-proxy-server', '--window-size=1440,900'] };
  const zoomDir = zoom ? fs.mkdtempSync(path.join(os.tmpdir(),'cpa-page-zoom-')) : null;
  let zoomSettings, browser;
  const report = { stage: before ? 'baseline' : 'installed', origin,
    realIframe: true, responseOverrides: 0, layouts: [], checks: [], pluginRequests: {}, hostWrites:0, assets: {}, browserClosed: false };
  try {
    if (zoom) {
      zoomSettings = await chromium.launchPersistentContext(zoomDir,{...options,viewport:null});
      const settings = zoomSettings.pages()[0];
      await settings.goto('chrome://settings/appearance');
      await settings.locator('#zoomLevel').selectOption('2');
      browser = zoomSettings.browser();
    } else browser = await chromium.launch(options);
    report.browser = browser.version();
    const context = await browser.newContext({ locale: 'zh-CN', reducedMotion: 'reduce', timezoneId: 'Asia/Shanghai', viewport: zoom ? null : { width: 1280, height: 720 } });
    context.setDefaultTimeout(10000);
    const hashes = new Set();
    context.on('response', response => {
      const url = new URL(response.url());
      if (url.origin !== origin || !url.pathname.startsWith(resource) || response.status() !== 200) return;
      const name = url.pathname.slice(resource.length);
      const task = response.body().then(body => { report.assets[name] = createHash('sha256').update(body).digest('hex'); }).catch(() => {});
      hashes.add(task); task.finally(() => hashes.delete(task));
    });
    context.on('request', request => {
      const url = new URL(request.url());
      if (url.origin === origin && /^\/v[08]\/management\//.test(url.pathname) && !url.pathname.startsWith(prefix + '/') &&
          !['GET','HEAD','OPTIONS'].includes(request.method())) report.hostWrites++;
      if (url.origin !== origin || !url.pathname.startsWith(prefix + '/')) return;
      const countKey = request.method() + ' ' + url.pathname.slice(prefix.length);
      report.pluginRequests[countKey] = (report.pluginRequests[countKey] || 0) + 1;
    });
    const page = await context.newPage();
    const errors = [];
    page.on('pageerror', error => errors.push(error.name));
    async function finish() {
      await Promise.allSettled([...hashes]);
      assert.deepEqual(Object.keys(report.assets).sort(),JSON.parse(fs.readFileSync(path.join(__dirname,'../plugin/ui/public_assets.json'))).sort());
      if (process.env.UI_PACKAGE_MANIFEST) {
        const manifest = JSON.parse(fs.readFileSync(process.env.UI_PACKAGE_MANIFEST));
        assert.deepEqual(report.assets, manifest.ui_source_sha256);
        assert.equal(report.ui,manifest.ui_version);
        report.packageAssetsMatched = true;
      }
      assert.deepEqual(errors, []); assert.equal(report.hostWrites,0);
      assert.deepEqual(Object.keys(report.pluginRequests).filter(name => !name.startsWith('GET ')), []);
      report.checks.push('Observed no plugin writes. No responses intercepted or replaced.');
      await context.close();
    }
    stage = 'host login';
    await page.goto(panel);
    async function enterHost() {
      await page.locator('input[name=cpa-management-key],.main-header,iframe[src*="credential-ops"]').first().waitFor({ state: 'attached' });
      const input = page.locator('input[name=cpa-management-key]');
      if (await input.isVisible()) {
        await input.fill(key);
        const remember = page.getByRole('checkbox').first();
        if (await remember.isVisible()) await remember.uncheck();
        const submit = page.locator('button[type=submit]').first();
        if (await submit.isVisible()) await submit.click(); else await page.getByRole('button', { name: /^(登\s*录|Sign In|Login|Connect)$/i }).click();
      }
      await page.locator('.main-header,iframe[src*="credential-ops"],a[href="#/plugin-pages/credential-ops/0"]').first().waitFor({ state: 'attached' });
      if (page.url() !== panel) await page.locator('a[href="#/plugin-pages/credential-ops/0"]').first().click();
    }
    await enterHost();
    stage = 'iframe login';
    async function pluginFrame() {
      const iframe = page.locator('iframe[src*="credential-ops"]').first();
      // CPA may replace the iframe element during its page transition. Wait for
      // the installed document and take its owning frame after navigation.
      const buildInfo = iframe.contentFrame().locator('#build-info');
      const frame = await (await buildInfo.elementHandle()).ownerFrame();
      assert(frame);
      assert.equal(new URL(frame.url()).pathname, resource + 'index.html');
      return frame;
    }
    let frame = await pluginFrame();
    report.ui = JSON.parse(await frame.locator('#build-info').textContent()).ui_version;
    await frame.locator('#connection-top:visible,#connection-open:visible,#login-connect:visible').first().click();
    await frame.locator('#management-key').fill(key);
    await frame.locator('#connection-form button[type=submit]').click();
    await frame.locator('body.connected').waitFor();
    if (!before && !zoom) {
      report.markers = await verifyInstalledMarkers(page,frame,key);
      report.checks.push('Matched current authenticated rule handling to the installed iframe labels and acknowledgement controls. Matched filtered credential-action rows and opened each original detail.');
      if (markersOnly) { await finish(); return; }
    }
    stage = 'real rule cards';
    await frame.locator('[data-page=operations]').click();
    await frame.locator('#rule-new:enabled').waitFor();
    await frame.locator('.quality-rule').first().waitFor();
    report.cardTimeLabels = await frame.locator('.quality-rule-config').evaluateAll(cards => [...new Set(cards.flatMap(card => {
      return [...card.querySelectorAll('dt')].filter(node => ['下次执行','最近核对','下次检查','调度时区'].includes(node.textContent))
        .map(node => [node.textContent, node.nextElementSibling?.textContent?.match(/(?:UTC|GMT)[+−-]?[\d:]*|本地时间|浏览器时间/)?.[0] || 'unlabelled'].join(' '));
    }))]);
    report.scheduledRules = await frame.locator('.quality-rule').evaluateAll(cards => cards.filter(card =>
      card.querySelector('[data-rule-timer][aria-checked="true"]')
    ).length);
    report.rules = await frame.locator('.quality-rule').count();
    if (!before) {
      if (report.scheduledRules) assert(report.cardTimeLabels.includes('下次执行 UTC+08:00'));
      assert(report.cardTimeLabels.includes('最近核对 UTC+08:00'));
      if (report.scheduledRules) assert(report.cardTimeLabels.some(label => label.startsWith('调度时区 ')));
    }
    const viewport = await page.evaluate(() => ({ width: innerWidth, height: innerHeight, outer:outerWidth, dpr:devicePixelRatio, cssZoom:getComputedStyle(document.documentElement).zoom }));
    if (zoom) {
      assert.equal(viewport.dpr,2); assert.equal(viewport.width * 2,viewport.outer); assert.equal(viewport.cssZoom,'1');
      report.browserZoom = viewport;
    }
    for (const [width, height] of zoom ? [[viewport.width,viewport.height]] : [[1280,720],[1640,900],[1440,900],[1024,600],[390,844],[320,560]]) {
      stage = 'geometry ' + width + 'x' + height;
      if (!zoom) await page.setViewportSize({ width, height });
      if (await page.locator('.sidebar.open').count() && await page.locator('.mobile-menu-btn').isVisible()) await page.locator('.mobile-menu-btn').click();
      await page.locator('.page-transition--animating').waitFor({ state: 'detached' });
      await frame.locator('#rule-new:enabled').click();
      await frame.locator('#rule-dialog[open]').waitFor();
      const close = frame.locator('.rule-masthead [data-close]'), save = frame.locator('.rule-actions [type=submit]');
      const closeHit = await hostHit(page, close), saveHit = await hostHit(page, save);
      const toolbar = await page.locator('.floating-actions').boundingBox();
      const overflow = await frame.locator('#rule-dialog').evaluate(dialog => {
        const body = dialog.querySelector('.rule-form-scroll');
        return dialog.scrollWidth > dialog.clientWidth + 1 || body.scrollWidth > body.clientWidth + 1;
      });
      const policy = await frame.locator('#rule-form').evaluate(form => ({
        answer: form.elements.namedItem('rule-action').value,
        upstream: [...form.querySelectorAll('#rule-upstream-options select')].map(select => select.value),
        summaryVisible: !!form.querySelector('#rule-policy-summary')?.getClientRects().length
      }));
      report.layouts.push({ width,height,toolbar,close:closeHit,save:saveHit,overflow,policy });
      if (width === 1280 || zoom) await frame.locator('.rule-masthead').screenshot({path:output.replace(/\.json$/, '-rule-heading.png')});
      if (!before) {
        assert(closeHit.hits.every(hit => hit === 'iframe'));
        assert(saveHit.hits.every(hit => hit === 'iframe'));
        assert(closeHit.inFrame.every(Boolean) && saveHit.inFrame.every(Boolean));
        assert(!overflow);
        assert(policy.summaryVisible);
        await frame.locator('#rule-policy-summary summary').press('Enter');
        assert.match(await frame.locator('#rule-effective-upstream').innerText(), /401.*402.*429.*指定模型不支持.*停用/);
        assert.match(await frame.locator('#rule-effective-answer').innerText(), /仅记录/);
        assert.match(await frame.locator('#rule-effective-restore').innerText(), /关闭/);
        if (width === 1280) await frame.locator('#rule-dialog').screenshot({path:output.replace(/\.json$/, '-rule-policy.png')});
        await frame.locator('#rule-policy-summary summary').press('Enter');
      }
      if (closeHit.hits.every(hit => hit === 'iframe')) await close.click();
      else await frame.locator('#rule-name').press('Escape');
      await frame.locator('#rule-dialog').waitFor({state:'hidden'});
      await frame.waitForFunction(() => document.activeElement.id === 'rule-new');
    }
    report.checks.push('Opened and dismissed new rule at each viewport. Hit-tested both ends and center of close/save through the real parent document.');
    stage = 'workspace navigation';
    if (!zoom) await page.setViewportSize({width:1280,height:720});
    for (const name of ['manual','login','operations']) {
      await frame.locator('[data-page=' + name + ']').click();
      await frame.locator('#page-' + name).waitFor();
    }
    await page.reload();
    await enterHost();
    frame = await pluginFrame();
    await frame.locator('body.connected').waitFor();
    await frame.locator('[data-page=operations]').click();
    await frame.locator('#rule-new:enabled').waitFor();
    report.checks.push('Authenticated browser navigated all three workspaces, reloaded CPA and restored the plugin session.');
    stage = 'theme inheritance';
    for (const [theme, name] of [['light','羊毛纸'],['white','纯白'],['dark','暗色']]) {
      await page.locator('.theme-menu > button').click();
      await page.getByRole('menuitemradio',{name,exact:true}).click();
      await frame.locator('html[data-theme-source=host][data-theme='+theme+']').waitFor({state:'attached'});
      await frame.locator('#rule-new').click();
      if (!before) {
        await frame.locator('#rule-policy-summary summary').press('Enter');
        const contrast = await frame.evaluate(measurePolicyContrast);
        assert(contrast.every(row => row.ratio >= 4.5 && row.pixels >= 13));
        (report.themeContrast ||= {})[theme] = contrast;
        await frame.locator('#rule-policy-summary summary').press('Enter');
      }
      if (theme === 'light' && process.argv.includes('--rule-name-boundary')) {
        const field = frame.locator('#rule-name');
        await field.fill('测'.repeat(43));
        const invalid = await field.evaluate(node => ({valid:node.validity.valid, message:node.validationMessage}));
        assert(!invalid.valid && invalid.message.includes('128'));
        await field.fill('测'.repeat(42) + 'ab');
        assert(await field.evaluate(node => node.validity.valid));
        report.ruleNameBoundary = {invalidUtf8Bytes:129, validUtf8Bytes:128, submitted:false};
      }
      await frame.locator('#rule-name').fill('未保存的本地草稿');
      await frame.locator('#rule-name').press('Escape');
      await frame.locator('#action-dialog[open] #action-cancel').click();
      assert(await frame.locator('#rule-dialog').isVisible());
      assert.equal(await frame.locator('#rule-name').inputValue(), '未保存的本地草稿');
      await frame.locator('#rule-name').press('Escape');
      await frame.locator('#action-dialog[open] #action-confirm').click();
      await frame.locator('#rule-dialog').waitFor({state:'hidden'});
      await frame.waitForFunction(() => document.activeElement.id === 'rule-new');
    }
    report.checks.push('Three real CPA themes inherited. Escape on a dirty rule opened confirmation; cancelling kept the draft; confirming discarded it and returned focus.');
    if (!zoom) {
      stage = 'CPA plugins and iframe recreation';
      await page.locator('a[href="#/plugins"]').first().click();
      await page.locator('iframe[src*="credential-ops"]').waitFor({state:'detached'});
      await page.locator('a[href="#/plugin-pages/credential-ops/0"]').first().click();
      frame = await pluginFrame(); await frame.locator('body.connected').waitFor();
      report.checks.push('Visited CPA plugin management and returned through its sidebar; a newly attached iframe restored the existing browser identity.');
      stage = 'account and manual views';
      await frame.locator('[data-page=login]').click();
      for (const [action, dialog] of [['import','account-import-dialog'],['convert','account-convert-dialog'],['history','login-history-dialog'],['settings','login-settings-dialog']]) {
        await frame.locator('#account-'+action+'-open:enabled').click();
        const surface = frame.locator('#'+dialog+'[open]');
        await surface.waitFor();
        await surface.press('Escape'); await surface.waitFor({state:'hidden'});
      }
      await frame.locator('[data-page=manual]').click();
      await frame.locator('[data-manual-view=history]').click();
      await frame.locator('#manual-history').waitFor();
      await frame.locator('[data-manual-view=results]').click();
      report.checks.push('Opened and closed account import, conversion, history and settings, and visited both manual-test result views.');
      stage = 'standalone page and peer session';
      const peer = await context.newPage();
      await peer.goto(origin+resource+'index.html#operations');
      await peer.locator('body.connected').waitFor();
      await peer.locator('#theme-toggle').selectOption('white');
      await peer.locator('html[data-theme-source=local][data-theme=white]').waitFor({state:'attached'});
      await peer.locator('#rule-new:enabled').click();
      await peer.locator('.rule-masthead [data-close]').click();
      await peer.close();
      const reopened = await context.newPage();
      await reopened.goto(origin+resource+'index.html#operations');
      await reopened.locator('body.connected').waitFor();
      await reopened.locator('#connection-top').click();
      await reopened.locator('#disconnect').click();
      await frame.locator('body.connected').waitFor({state:'detached'});
      const finalStatus = await fetch(origin+prefix+'/connection',{headers:{Authorization:'Bearer '+key},redirect:'error'});
      assert.equal((await finalStatus.json()).state,'ready');
      await reopened.close();
      report.checks.push('Standalone installed page restored the browser identity and local theme controls; closing and reopening preserved it. Browser sign-out cleared the peer iframe while a separate authenticated GET still reported background ready.');
    }
    await finish();
  } finally {
    if (zoomSettings) await zoomSettings.close(); else await browser?.close();
    if (zoomDir) fs.rmSync(zoomDir,{recursive:true,force:true});
    report.browserClosed = true;
    report.lastStage = stage;
    fs.mkdirSync(path.dirname(output),{recursive:true});
    fs.writeFileSync(output, JSON.stringify(report,null,2) + '\n');
  }
}

main().catch(error => {
  // Playwright call logs may contain form input or live page text.
  console.error(JSON.stringify({ failedAt:stage, type:error.name, location:error.stack?.split('\n').find(line => line.includes('verify_8318_page.cjs:'))?.trim() }));
  process.exitCode = 1;
});
