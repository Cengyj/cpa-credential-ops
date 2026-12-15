// User interactions and bounded reads with synthetic catalogs. No CPA instance is contacted.
const assert = require('node:assert/strict');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const fs = require('node:fs/promises');
const path = require('node:path');
const { createInterface } = require('node:readline');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');

const prefix = '/v0/management/plugins/credential-ops';
const output = path.resolve(process.env.UI_OUTPUT || 'artifacts/console-controls');
const created = i => new Date(Date.UTC(2026, 10, 28, 8) - i * 60000).toISOString();
const numbered = i => String(i).padStart(4, '0');
const models = ['fixture-alpha', 'fixture-beta', 'fixture-gamma'];
const taskKinds = ['scheduled_probe', 'manual_test'];
const rules = Array.from({ length: 1000 }, (_, i) => ({
  id: 'rule-' + numbered(i), name: '合成检测 ' + numbered(i), revision: 3,
  enabled: i % 2 === 0, timer_active: i % 2 === 0, status: i % 2 === 0 ? 'detecting' : 'paused',
  target_scope: 'all_enabled', object_types: ['oauth'], models: ['fixture-reasoner'], samples: 1,
  question_id: 'logic-candy', action: 'observe_only', cron: '15 9 * * *',
}));
Object.assign(rules.at(-1), {
  name: '合成旧规则 0999', status: 'awaiting_release', target_scope: 'single', auth_id: 'fixture-quality-primary',
  retention_days: 7,
  question_id: 'random-linear', judge: { mode: 'llm', auth_id: 'fixture-alt-1', model: 'fixture-reasoner' }, control_auth_id: 'fixture-alt-2',
});
const tasks = Array.from({ length: 1200 }, (_, i) => ({
  id: 'task-' + numbered(i), ref: 'quality_run:task-' + numbered(i), object: { id: 'target', label: '合成任务 ' + numbered(i) },
  kind: taskKinds[i % 2], source: i % 6 === 0 ? 'scheduled' : 'manual', status: 'completed', domain: 'quality',
  created_at: created(i), active: false, needs_attention: false, allowed_actions: ['view'], href: (i % 2 ? '#manual?run=' : '#operations?run=') + 'run-' + numbered(i),
  progress: { total: 1, completed: 1, succeeded: 1 }, summary: '已结束', quality: { correct: 1, incorrect: 0, unknown: 0 },
}));
const runSummaries = Array.from({ length: 1200 }, (_, i) => ({
  id: 'run-' + numbered(i), config: { auth_id: 'fixture-quality-primary', models, samples: 2, question_id: 'logic-candy', question: { id: 'logic-candy', title: '合成历史题' } },
  created_at: created(i), source: 'manual_test', status: 'completed', samples: models.flatMap(model => [0, 1].map(index => ({
    model, index, execution_status: 'completed', quality_verdict: 'correct',
  }))),
}));
const events = Array.from({ length: 200 }, (_, i) => ({
  id: 301 + i, time: new Date(Date.UTC(2026, 10, 28, 8, 0, i)).toISOString(), event: 'request', phase: 'session', request_kind: 'auth_session', method: 'GET',
  level: i % 10 === 0 ? 'error' : 'info', status: i % 10 === 0 ? 'failed' : 'running', http_status: i % 10 === 0 ? 502 : 200, duration_ms: 245, failed: i % 10 === 0,
}));

function pageOf(rows, params) {
  const offset = Number(params.get('offset') || 0), limit = Number(params.get('limit') || 100);
  return { items: rows.slice(offset, offset + limit), total: rows.length, offset, limit };
}

async function main() {
  await fs.mkdir(output, { recursive: true });
  const fixture = spawn(process.execPath, [path.join(__dirname, 'login_ui_fixture.cjs')], { stdio: ['ignore', 'pipe', 'inherit'] });
  const exited = once(fixture, 'exit');
  let browser, context;
  const report = { level: 'B', status: 'failed', environment: 'Isolated fixture and local unthrottled headless Chrome at 1440 × 900. Each duration is one end-to-end observation including browser automation.', measurements: {}, scope: [], reads: [], errors: [], writes: [] };
  try {
    const [line] = await Promise.race([once(createInterface({ input: fixture.stdout }), 'line'), exited.then(() => { throw Error('Fixture stopped before startup'); })]);
    const info = JSON.parse(line), url = new URL(info.url), origin = url.origin;
    assert.equal(info.fixture, 'synthetic-plugin-ui'); assert.equal(info.pid, fixture.pid);
    assert.equal(url.hostname, '127.0.0.1'); assert(!['8317', '8318'].includes(url.port));
    const headers = { Authorization: 'Bearer ' + info.management_key };
    const seed = async endpoint => {
      const res = await fetch(origin + prefix + endpoint, { headers });
      assert.equal(res.status, 200); return res.json();
    };
    const [initialAccounts, initialTargets, frozen] = await Promise.all([seed('/login/accounts'), seed('/targets'), seed('/runs/detail?id=fixture-run-complete')]);
    const accounts = [...initialAccounts.items, ...Array.from({ length: 1000 - initialAccounts.items.length }, (_, i) => ({
      ...initialAccounts.items[0], id: 'scale-account-' + numbered(i), email: 'scale-' + numbered(i) + '@example.test', label: '合成账号 ' + numbered(i),
    }))];
    const targets = [...initialTargets.items, ...[1, 2, 3].map(i => ({
      ...initialTargets.items[0], auth_id: 'fixture-alt-' + i, auth_index: 'additional-index-' + i, display_name: '合成凭证 ' + i,
    }))];
    report.scope = ['1,000 account views, 1,000 rules, 1,200 task projections and 1,200 summary-only manual runs. Synthetic catalogs and detail responses. Other management GETs come from login_ui_fixture.cjs.',
      'One job at the native 200-event retention cap with a 301–500 retained ID window. Two synthetic responses of 100 events exercise cursor continuation. Native default page size is 200. No real account, credential, model, storage or host operation.'];
    browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', headless: true });
    report.browser = browser.version();
    context = await browser.newContext({ viewport: { width: 1440, height: 900 }, timezoneId: 'Asia/Shanghai', reducedMotion: 'reduce' });
    await context.addInitScript(({ key, prefix }) => { if (window === window.top) localStorage.setItem('credential-ops:management-key:' + prefix, key); }, { key: info.management_key, prefix });
    await context.route('**/*', async route => {
      const request = route.request(), u = new URL(request.url());
      if (u.origin !== origin) { report.errors.push('unexpected origin'); return route.abort(); }
      if (!u.pathname.startsWith(prefix + '/')) return route.continue();
      const api = u.pathname.slice(prefix.length), p = u.searchParams;
      if (request.method() !== 'GET') { report.writes.push([request.method(), api]); return route.fulfill({ status: 405, json: { code: 'fixture_read_only' } }); }
      const read = { path: api, query: u.search };
      report.reads.push(read);
      const result = json => { read.items = (json.items || json.entries)?.length; return route.fulfill({ json }); };
      if (api === '/login/accounts') return result({ items: accounts });
      if (api === '/rules') return result(pageOf(rules, p));
      if (api === '/targets') return result(pageOf(targets, p));
      if (api === '/tasks') {
        const rows = tasks.filter(row => ['source', 'kind', 'domain'].every(k => !p.get(k) || row[k] === p.get(k)) && (!p.get('q') || row.object.label.includes(p.get('q'))));
        const offset = Number(p.get('cursor') || 0), limit = Number(p.get('limit'));
        assert.equal(limit, 30);
        const more = offset + limit < rows.length;
        return result({ items: rows.slice(offset, offset + limit), next_cursor: more ? String(offset + limit) : '', has_more: more, counts: { active: 0, attention: 0, total: rows.length }, partial: false });
      }
      if (api === '/tasks/detail') return result(tasks.find(item => item.ref === p.get('ref')));
      if (api === '/runs' && p.get('source') === 'manual_test') {
        assert.equal(p.get('view'), 'summary');
        return result(pageOf(runSummaries, p));
      }
      if (api === '/runs/detail' && p.get('id')?.startsWith('run-')) {
        const summary = runSummaries.find(row => row.id === p.get('id'));
        return result({ ...frozen, ...summary, config: { ...frozen.config, ...summary.config, judge: { mode: 'deterministic' } },
          samples: summary.samples.map(s => ({ ...s, output: '合成历史结果 ' + s.model + ' ' + s.index })) });
      }
      if (api === '/login/logs' && p.get('id') === 'fixture-job-failed') {
        const cursor = Number(p.get('cursor') || 0), eligible = events.filter(entry => entry.id > cursor), entries = eligible.slice(0, 100);
        return result({ job_id: 'fixture-job-failed', first_id: 301, last_id: 500, retained_count: 200, truncated: true, has_more: eligible.length > entries.length, next_cursor: entries.at(-1)?.id || cursor, entries });
      }
      return route.continue();
    });
    const page = await context.newPage();
    page.setDefaultTimeout(7500);
    page.on('pageerror', err => report.errors.push(err.message));
    const el = selector => page.locator(selector);
    const label = (selector, text) => el(selector).filter({ hasText: text }).waitFor();
    const count = (selector, value) => page.waitForFunction(([selector, value]) => document.querySelectorAll(selector).length === value, [selector, value]);
    const measure = async (name, operation) => {
      const start = performance.now(), readStart = report.reads.length;
      await operation();
      report.measurements[name] = { milliseconds: Math.round(performance.now() - start), reads: report.reads.slice(readStart).map(({ path, items }) => ({ path, items })) };
    };
    await measure('accountEntry', async () => {
      await page.goto(origin); await label('#account-page-label', '1–20 / 1000'); await count('.account-row', 20);
    });
    await measure('accountPageTwo', async () => { await el('#account-page-next').click(); await label('#account-page-label', '21–40 / 1000'); });
    await el('#account-page-prev').click(); await label('#account-page-label', '1–20 / 1000');
    await measure('accountSearch', async () => { await el('#account-search').fill('scale-0990@example.test'); await label('#account-filter-count', '1 个匹配'); await count('.account-row', 1); });
    await el('#account-search').fill('');
    await measure('accountFilter', async () => { await el('#account-status-filter').selectOption('linked'); await label('#account-filter-count', '3 个匹配'); await count('.account-row', 3); });
    await el('#account-status-filter').selectOption('all');
    await measure('accountDetail', async () => {
      await el('[data-account-row="fixture-enabled"] [data-account-action="more"]').click();
      await el('[data-account-menu-action="edit"]').click(); await el('#account-editor-save:enabled').waitFor();
      await label('#account-editor-identity', 'fixture-enabled');
    });
    await el('#account-editor-cancel').click(); await el('#account-editor-dialog').waitFor({ state: 'hidden' });
    await measure('accountLogEntry', async () => {
      await el('.account-logs-action[data-account-id="fixture-failed"]').click();
      await count('#account-log-viewport .account-log-entry', 200);
    });
    await measure('logErrors', async () => { await el('[data-account-log-action="errors"]').click(); await count('#account-log-viewport .account-log-entry', 20); });
    await measure('logSearch', async () => { await el('[data-log-search]').fill('502 491'); await count('#account-log-viewport .account-log-entry', 1); });
    await measure('logDetail', async () => {
      await el('#account-log-viewport summary').click();
      await label('#account-log-viewport details[open] pre', '"id": 491');
    });

    await measure('tasksEntry', async () => { await page.goto(origin + '/#tasks'); await label('#tasks-counts', '共 1200 条'); await count('.task-row', 30); });
    await measure('taskKind', async () => { await el('#tasks-kind').selectOption('scheduled_probe'); await label('#tasks-counts', '共 600 条'); });
    await measure('taskSource', async () => { await el('#tasks-source').selectOption('scheduled'); await label('#tasks-counts', '共 200 条'); });
    await measure('taskSearch', async () => { await el('#tasks-search').fill('任务 0990'); await label('#tasks-counts', '共 1 条'); await count('.task-row', 1); });
    await el('#tasks-search').fill(''); await label('#tasks-counts', '共 200 条');
    const first = await el('.task-row').first().getAttribute('data-key');
    await measure('taskNext', async () => { await el('#tasks-next').click(); await label('#tasks-page', '第 2 页'); await el('.task-row[data-key="quality_run:task-0180"]').waitFor(); });
    await measure('taskPrevious', async () => { await el('#tasks-prev').click(); await label('#tasks-page', '第 1 页'); await el('.task-row[data-key="' + first + '"]').waitFor(); });
    await measure('taskDetail', async () => { await el('.task-title').first().click(); await label('.task-detail-heading', '0000'); });

    await measure('manualHistory', async () => {
      await el('[data-page="manual"]').click(); await el('[data-manual-view="history"]').click();
      await el('tr[data-history-id="run-0000"]').waitFor(); await count('#history-list tr[data-history-id]', 10);
    });
    await measure('manualNextPage', async () => { await el('#history-next').click(); await label('#history-page', '第 2 页'); await el('tr[data-history-id="run-0010"]').waitFor(); });
    await measure('manualHistoricalDetail', async () => { await el('[data-run="run-0010"]').click(); await el('#compare-model-a').waitFor(); });
    await el('#compare-model-a').selectOption(models[2]);
    await el('#compare-model-b').selectOption(models[0]);
    await el('#sample-filter').selectOption('1');
    const selected = await el('#sample-list .model-result:visible').evaluateAll(rows => rows.map(row => ({
      model: row.dataset.model, samples: [...row.querySelectorAll('.sample:not(.hidden)')].map(s => s.dataset.sample),
    })));
    assert.deepEqual(selected, [{ model: models[2], samples: ['1'] }, { model: models[0], samples: ['1'] }]);
    await el('#sample-filter').selectOption('all');
    assert.equal(await el('#sample-list .model-result:visible .sample:not(.hidden)').count(),4);
    await el('#compare-model-b').selectOption(models[2]);
    assert.equal(await el('#compare-model-b').inputValue(), '');
    assert.equal(await el('#sample-list .model-result:visible').count(), 1);
    for (const closer of ['run-config-close', 'run-config-done']) {
      await el('#run-frozen').click(); await label('#run-config-dialog[open]', 'run-0010'); await el('#' + closer).click();
      await el('#run-config-dialog').waitFor({ state: 'hidden' }); assert(await el('#run-frozen').evaluate(node => node === document.activeElement));
    }
    await el('#history-return').click(); await label('#history-page', '第 2 页'); await el('tr[data-history-id="run-0010"]').waitFor();

    const ruleCount = async expected => {
      await page.waitForFunction(expected => {
        const cards = document.querySelectorAll('#rules-list .quality-rule');
        return (Number(cards[0]?.getAttribute('aria-setsize')) || cards.length) === expected &&
          document.querySelector('#rule-summary').textContent === '显示 ' + expected + ' / 1000 条规则';
      }, expected);
      const mounted = await el('#rules-list .quality-rule').count();
      assert(mounted === expected || (mounted > 0 && mounted < 50));
      return mounted;
    };
    let renderedRuleCards;
    await measure('ruleEntry', async () => { await el('[data-page="operations"]').click(); renderedRuleCards = await ruleCount(1000); });
    await measure('ruleFilter', async () => { await el('#rule-filter').selectOption('stopped'); await ruleCount(500); });
    const firstRule = el('[data-rule-select="rule-0001"]');
    await firstRule.focus();
    await page.keyboard.press('End');
    const lastRule = el('[data-rule-select="rule-0999"]');
    await lastRule.waitFor();
    if (renderedRuleCards < 1000) assert(await lastRule.evaluate(button => button === document.activeElement));
    await measure('ruleSearch', async () => { await el('#rule-search').fill('旧规则 0999'); await ruleCount(1); });
    assert.equal(await lastRule.count(), 1);
    await measure('ruleScope', async () => {
      await el('[data-rule-select="rule-0999"]').click(); await label('#ops-scope-label', '合成旧规则');
      await el('#ops-scope-clear').click(); await label('#ops-scope-label', '全部规则'); await el('#ops-scope-clear').waitFor({ state: 'hidden' });
    });
    await measure('ruleEditor', async () => { await el('[data-rule-edit="rule-0999"]').click(); await label('#rule-judge-note', '不能执行'); });
    assert.equal(await el('#rule-control-target').inputValue(), 'fixture-alt-2');
    assert.equal(await el('#rule-judge-target').inputValue(), 'fixture-alt-1');
    await el('#rule-judge-mode').selectOption('manual');
    await el('#rule-judge-mode').selectOption('llm');
    await label('#rule-judge-note','不能执行');
    assert.equal(await el('#rule-retention-mode').inputValue(),'legacy');
    await el('#rule-retention-mode').selectOption('count');
    await el('#rule-retention-mode').selectOption('legacy');
    assert(await el('#rule-max-results').isHidden());
    await el('#rule-control-target').selectOption('');
    await el('#rule-judge-target').selectOption('fixture-alt-3');
    await el('#rule-judge-model').fill('legacy-draft-only');
    await label('#rule-judge-note', '不能执行');
    await page.keyboard.press('Escape'); await el('#action-confirm').click(); await el('#rule-dialog').waitFor({ state: 'hidden' });
    await el('[data-rule-edit="rule-0999"]').click();
    assert.equal(await el('#rule-judge-model').inputValue(), 'fixture-reasoner');
    assert.equal(await el('#rule-judge-target').inputValue(), 'fixture-alt-1');
    assert.equal(await el('#rule-control-target').inputValue(), 'fixture-alt-2');
    await page.keyboard.press('Escape'); await el('#rule-dialog').waitFor({ state: 'hidden' });
    assert.deepEqual(report.writes, []); assert.deepEqual(report.errors, []);
    assert(report.reads.filter(r => r.path === '/rules').every(r => r.items <= 100));
    assert(report.reads.filter(r => r.path === '/runs' && r.query.includes('manual_test')).every(r => r.query.includes('view=summary') && r.items <= 10));
    assert(report.reads.some(r => r.path === '/login/accounts' && r.items === 1000));
    report.results = { accounts: 1000, accountRowsPerPage: 20, rules: 1000, rulesPerRequest: 100, renderedRuleCards,
      manualHistory: 1200, manualSummariesPerPage: 10, taskProjections: 1200, tasksPerPage: 30, kindAndSourceMatches: 200,
      logEntries: 200, logWindow: [301, 500], logErrorCount: 20, logSearchDetailId: 491, selected, bothConfigurationClosersRestoredFocus: true,
      legacyJudgeAndControlDraftDiscarded: true, unsupportedIdentityNoticePresent: true, selectedScopeCleared: true, historicalPagePreserved: true };
    report.status = 'passed';
  } finally {
    await context?.close(); await browser?.close(); fixture.kill('SIGTERM'); await exited;
    report.cleanup = 'Browser context, Chrome process and random-port synthetic server closed. Fixture data existed in process memory.';
    await fs.writeFile(path.join(output, 'report.json'), JSON.stringify(report, null, 2) + '\n');
  }
  console.log(JSON.stringify({ status: report.status, measurements: Object.fromEntries(Object.entries(report.measurements).map(([k, v]) => [k, v.milliseconds])), totalReads: report.reads.length }));
}
main().catch(error => { console.error(error); process.exitCode = 1; });
