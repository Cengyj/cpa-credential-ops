// Exercise asynchronous cleanup through the real UI against isolated durable-intent fixtures.
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { createInterface } = require('node:readline');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');

async function main() {
  const fixture = spawn(process.execPath, [path.join(__dirname, 'login_ui_fixture.cjs')], { stdio: ['ignore', 'pipe', 'inherit'] });
  let browser;
  const report = { environment: 'isolated fake management; no upstream calls or real credentials', checks: [], layouts: [] };
  const output = path.resolve(process.env.UI_OUTPUT || 'artifacts/lifecycle-2026-11-28/rule-deletion-ui');
  try {
    const [line] = await once(createInterface({ input: fixture.stdout }), 'line');
    const { url, management_key: key } = JSON.parse(line), origin = new URL(url).origin;
    assert(!['8317', '8318'].includes(new URL(url).port));
    browser = await chromium.launch({ headless: true, executablePath: process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' });
    await fs.mkdir(output, { recursive: true });
    async function scenario(name, interact) {
      const context = await browser.newContext({ viewport: { width: 1280, height: 800 }, reducedMotion: 'reduce' });
      const rules = ['a', 'b'].map(id => ({ id, revision: 3, name: '隔离规则 ' + id, target_scope: 'all_enabled',
        enabled: true, timer_active: true, scheduling_enabled: true, action: 'observe_only', object_types: ['oauth'], models: ['fixture-reasoner'], samples: 1, question_id: 'logic-candy' }));
      const run = (id, rule) => ({ id, source: rule ? 'scheduled_probe' : 'manual_test', status: 'completed', created_at: '2026-11-28T00:00:00Z',
        config: { rule_id: rule, auth_id: 'fixture-quality-primary', models: ['fixture-reasoner'], samples: 1, question_id: 'logic-candy' }, samples: [] });
      const runs = new Map([run('owned', 'a'), run('unrelated', 'b'), run('manual', '')].map(row => [row.id, row]));
      const commands = new Map(), writes = [], errors = [], control = { stage: 'draining', waiting: 'waiting_for_runs', failCommand: false, failTask: false, loseReceipt: false };
      const scope = { verified: true, candidates: { oauth: 3, provider: 0 }, count: 1, recovery_count: 0, skipped: 2, waiting: 1, out_of_scope: 1,
        checked_at: '2026-11-28T00:00:00Z', retry_at: '2026-11-28T00:00:30Z',
        skip_details: [{ auth_id: 'waiting', state: 'waiting', reason: '目录暂时不可读，等待下次检查' }, { auth_id: 'disabled', state: 'skipped', reason: '凭证当前停用，本规则没有恢复权限' }],
        out_of_scope_details: [{ auth_id: 'outside', state: 'out_of_scope', reason: '当前对象未启用，不属于本轮普通检测范围' }] };
      let connectionWrites = 0;
      const command = id => control.stage === 'completed'
        ? { idempotency_key: id, kind: 'delete', state: 'completed', deletion: { stage: 'completed' } }
        : { idempotency_key: id, kind: 'delete', rule_id: 'a', revision: 3, state: 'running',
          deletion: { stage: control.stage, waiting_reason: control.waiting, pending_runs: control.waiting === 'waiting_for_runs' ? 1 : 0, pending_writes: control.waiting === 'waiting_for_external_write' ? 1 : 0 } };
      const task = row => ({ ref: 'quality_run:' + row.id, id: row.id, domain: 'quality', kind: row.source, status: row.status, stage: row.status,
        object: { id: row.id, label: row.id === 'owned' ? '原规则检测结果' : '独立结果 ' + row.id }, summary: '已结束，质量结论未判定',
        active: false, allowed_actions: ['view'], href: row.config.rule_id ? '#operations?run=' + row.id : '#manual?run=' + row.id });
      const finish = () => { control.stage = 'completed'; const index = rules.findIndex(row => row.id === 'a'); if (index >= 0) rules.splice(index, 1); runs.delete('owned'); };
      const routeRequest = async route => {
        const request = route.request(), u = new URL(request.url()); assert.equal(u.origin, origin);
        const prefix = '/v0/management/plugins/credential-ops';
        if (!u.pathname.startsWith(prefix + '/')) return route.continue();
        const p = u.pathname.slice(prefix.length);
        const list = rows => { const offset = Number(u.searchParams.get('offset') || 0), limit = Number(u.searchParams.get('limit') || 100); return route.fulfill({ json: { items: rows.slice(offset, offset + limit), total: rows.length, offset, limit } }); };
        if (request.method() === 'GET') {
          if (p === '/rules') return list(rules);
          if (p === '/rules/commands') {
            if (control.failCommand) return route.fulfill({ status: 503, json: { error: 'synthetic storage unavailable' } });
            const id = u.searchParams.get('idempotency_key');
            if (id === control.cleared) return route.fulfill({ json: { idempotency_key: id, kind: 'run', rule_id: 'a', revision: 3,
              state: 'completed', results_cleared: true, result: { count: 2, skipped: 0 } } });
            if (id === control.consumed) return route.fulfill({ json: { idempotency_key: id, kind: 'run', state: 'consumed' } });
            return commands.has(id) ? route.fulfill({ json: command(id) }) : route.fulfill({ status: 404, json: { code: 'command_not_accepted', error: 'not accepted' } });
          }
          if (p === '/metrics') return route.fulfill({ json: { correct: 0, incorrect: 0, unknown: runs.size, planned: runs.size, known_tokens: 0 } });
          if (p === '/runs') return list([...runs.values()].filter(row => row.source === u.searchParams.get('source') && (!u.searchParams.get('rule_id') || row.config.rule_id === u.searchParams.get('rule_id'))));
          if (p === '/runs/detail') {
            const row = runs.get(u.searchParams.get('id'));
            return row ? route.fulfill({ json: row }) : route.fulfill({ status: 404, json: { code: 'not_found', error: 'missing run' } });
          }
          if (p === '/tasks/detail') {
            if (control.failTask) return route.fulfill({ status: 503, json: { error: 'synthetic task read failure' } });
            const ref = u.searchParams.get('ref'), row = runs.get(ref?.replace('quality_run:', ''));
            if (row) return route.fulfill({ json: task(row) });
            const id = ref?.replace('rule_command:', '');
            if (commands.has(id) && control.stage !== 'completed') return route.fulfill({ json: { ref, id, domain: 'quality', kind: 'rule_delete', status: 'running', stage: control.stage,
              object: { id: 'a', label: '规则删除' }, summary: '后台正在清理规则', active: true, blocked_reason: '等待已发出的操作收尾', allowed_actions: ['view'], href: '#operations?command=' + id } });
            return route.fulfill({ status: 404, json: { code: 'not_found', error: 'task removed' } });
          }
          if (p === '/tasks') { const rows = [...runs.values()].map(task); return route.fulfill({ json: { items: rows, has_more: false, counts: { active: 0, attention: 0, total: rows.length } } }); }
          return route.continue();
        }
        if (p === '/rules/scope-preview' && request.method() === 'POST') return route.fulfill({ json: scope });
        if (p === '/connection') { connectionWrites++; return route.continue(); }
        const body = request.postDataJSON(); writes.push({ method: request.method(), path: p, body });
        assert.equal(request.method(), 'DELETE'); assert.equal(p, '/rules'); assert.equal(body.id, 'a'); assert.equal(body.revision, 3); assert.equal(typeof body.idempotency_key, 'string');
        const originalID = rules[0].deletion_command_id || body.idempotency_key;
        commands.set(originalID, originalID);
        if (control.aliasReceipts) commands.set(body.idempotency_key, originalID);
        Object.assign(rules[0], { status: 'deleting', deletion_command_id: originalID });
        if (control.loseReceipt) return route.abort('connectionfailed');
        return route.fulfill({ status: 202, json: control.replyOverride || command(control.aliasReceipts ? body.idempotency_key : originalID) });
      };
      await context.route('**/*', routeRequest);
      const peers = [];
      const openPeer = async () => {
        const peer = await browser.newContext({ storageState: await context.storageState(), viewport: { width: 1280, height: 800 }, reducedMotion: 'reduce' });
        peers.push(peer); await peer.route('**/*', routeRequest);
        const tab = await peer.newPage(); tab.setDefaultTimeout(8000); tab.on('pageerror', error => errors.push(error.message));
        await tab.goto(origin + '/#operations'); await tab.locator('[data-rule-delete=a]:enabled').waitFor();
        return tab;
      };
      let page = await context.newPage(); page.setDefaultTimeout(8000); page.on('pageerror', error => errors.push(error.message));
      try {
        await page.goto(origin + '/#operations'); await page.click('#connection-open'); await page.fill('#management-key', key); await page.click('#connection-form button[type=submit]');
        await page.locator('[data-rule-delete=a]:enabled').waitFor();
        const initialConnectionWrites = connectionWrites;
        assert.equal(await page.locator('#tasks-open,#tasks-badge,.tasks-entry').count(), 0);
        const submit = async () => { await page.click('[data-rule-delete=a]'); assert.doesNotMatch(await page.locator('#action-description').innerText(), /来源.*保留|无主|继续保留/); await page.click('#action-confirm'); await page.locator('#action-dialog').waitFor({ state: 'hidden' }); };
        await interact({ page, context, control, writes, rules, runs, scope, finish, submit, command, commands, openPeer, origin, report, output });
        assert.deepEqual(errors, []); assert.equal(connectionWrites, initialConnectionWrites);
        assert(writes.every(write => write.path === '/rules' && write.method === 'DELETE'));
        report.checks.push(name);
      } finally { await Promise.all(peers.map(peer => peer.close())); await context.close(); }
    }
    await scenario('accepted cleanup, external write wait, reload and page-free completion use one original command', async ({ page, context, control, writes, finish, submit, origin, report, output }) => {
      await page.click('[data-rule-select=a]'); await submit();
      await page.locator('.rule-command-progress').filter({ hasText: '等待运行任务停止' }).waitFor();
      assert.doesNotMatch(await page.locator('#notice').innerText(), /已删除/);
      assert(await page.locator('[data-rule-edit=a]').isDisabled()); assert(await page.locator('[data-rule-run=a]').isDisabled());
      control.waiting = 'waiting_for_external_write'; await page.click('#refresh');
      await page.locator('.rule-command-progress').filter({ hasText: '不能当作已取消' }).waitFor();
      control.failCommand = true; await page.click('#refresh'); await page.locator('.rule-command-progress').filter({ hasText: '回执待读取' }).waitFor();
      assert.match(await page.locator('.rule-command-progress').innerText(), /已发出的凭证修改/); control.failCommand = false;
      await page.reload(); await page.locator('.rule-command-progress').filter({ hasText: '待确认外部请求 1' }).waitFor();
      for (const [width, height, theme] of [[1280, 800, 'light'], [390, 650, 'dark'], [320, 580, 'white']]) {
        await page.setViewportSize({ width, height }); await page.selectOption('#theme-toggle', theme);
        await page.locator('.rule-command-progress').scrollIntoViewIfNeeded();
        assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1));
        await page.screenshot({ path: path.join(output, `deletion-${theme}-${width}.png`) }); report.layouts.push({ width, height, theme });
      }
      await page.close(); finish();
      const reopened = await context.newPage(); await reopened.goto(origin + '/#operations');
      await reopened.locator('.rule-command-progress').filter({ hasText: '已删除，关联记录已清理' }).waitFor();
      assert.equal(await reopened.locator('[data-rule-select=a]').count(), 0); assert.equal(await reopened.locator('[data-rule-select=b]').count(), 1);
      assert.equal(await reopened.locator('#ops-scope-label').innerText(), '全部规则');
      await reopened.click('[data-page=manual]'); await reopened.locator('#history-list [data-run=manual]').waitFor({ state: 'attached' });
      assert.equal(writes.length, 1);
      const refs = await reopened.evaluate(() => Object.keys(localStorage).filter(key => key.includes(':rule-commands:') && key.includes(':pending:')));
      assert.deepEqual(refs, []);
    });
    await scenario('lost acceptance receipt is recovered by GET after reload without another delete', async ({ page, control, writes, finish, submit }) => {
      control.loseReceipt = true; await submit(); await page.locator('#notice').filter({ hasText: '受理结果尚未确认' }).waitFor();
      const key = writes[0].body.idempotency_key;
      await page.reload(); await page.locator('.rule-command-progress').filter({ hasText: '等待运行任务停止' }).waitFor();
      finish(); await page.click('#refresh'); await page.locator('.rule-command-progress').filter({ hasText: '已删除，关联记录已清理' }).waitFor();
      assert.equal(writes.length, 1); assert.equal(writes[0].body.idempotency_key, key);
    });
    await scenario('independent browser contexts join the same draining deletion and persist only the original command', async ({ page, openPeer, writes, commands, finish, submit }) => {
      const peer = await openPeer();
      await peer.click('[data-rule-delete=a]'); await peer.locator('#action-dialog[open]').waitFor();
      await submit(); await page.locator('.rule-command-progress').filter({ hasText: '等待运行任务停止' }).waitFor();
      const originalID = writes[0].body.idempotency_key;
      await peer.click('#action-confirm'); await peer.locator('#action-dialog').waitFor({ state: 'hidden' });
      await peer.locator('.rule-command-progress').filter({ hasText: originalID }).waitFor();
      assert.equal(writes.length, 2); assert.notEqual(writes[1].body.idempotency_key, originalID); assert.equal(commands.size, 1);
      const pendingIDs = () => peer.evaluate(() => Object.keys(localStorage).filter(key => key.includes(':rule-commands:') && key.includes(':pending:')).map(key => key.split(':pending:')[1]));
      assert.deepEqual(await pendingIDs(), [originalID]);
      const queried = [];
      peer.on('request', request => { const u = new URL(request.url()); if (u.pathname.endsWith('/rules/commands')) queried.push(u.searchParams.get('idempotency_key')); });
      await peer.reload(); await peer.locator('.rule-command-progress').filter({ hasText: '等待运行任务停止' }).waitFor();
      assert(queried.includes(originalID)); assert(!queried.includes(writes[1].body.idempotency_key));
      finish(); await peer.click('#refresh'); await peer.locator('.rule-command-progress').filter({ hasText: '已删除，关联记录已清理' }).waitFor();
      assert.deepEqual(await pendingIDs(), []); assert.equal(writes.length, 2);
    });
    await scenario('lost concurrent delete receipt is durable under its own key and completes after browser reload without replay', async ({ page, openPeer, control, writes, commands, finish, submit }) => {
      const peer = await openPeer();
      await peer.click('[data-rule-delete=a]'); await peer.locator('#action-dialog[open]').waitFor();
      control.aliasReceipts = true;
      await submit(); await page.locator('.rule-command-progress').filter({ hasText: '等待运行任务停止' }).waitFor();
      const originalID = writes[0].body.idempotency_key;
      control.loseReceipt = true;
      await peer.click('#action-confirm'); await peer.locator('#action-dialog').waitFor({ state: 'hidden' });
      await peer.locator('#notice').filter({ hasText: '受理结果尚未确认' }).waitFor();
      const aliasID = writes[1].body.idempotency_key;
      assert.notEqual(aliasID, originalID); assert.equal(commands.get(aliasID), originalID); assert.equal(new Set(commands.values()).size, 1);
      control.loseReceipt = false;
      await peer.reload(); await peer.locator('.rule-command-progress').filter({ hasText: aliasID }).waitFor();
      assert.match(await peer.locator('.rule-command-progress').innerText(), /等待运行任务停止/);
      await peer.getByRole('link', { name: '查看清理任务', exact: true }).click();
      await peer.locator('.task-detail-heading').filter({ hasText: '规则删除' }).waitFor();
      await peer.getByRole('link', { name: '查看原任务与结果', exact: true }).click();
      await peer.locator('.rule-command-progress').filter({ hasText: aliasID }).waitFor();
      finish(); await peer.reload();
      await peer.locator('.rule-command-progress').filter({ hasText: '已删除，关联记录已清理' }).waitFor();
      assert.equal(await peer.locator('[data-rule-select=a]').count(), 0);
      const refs = await peer.evaluate(() => Object.keys(localStorage).filter(key => key.includes(':rule-commands:') && key.includes(':pending:')).map(key => key.split(':pending:')[1]));
      assert.deepEqual(refs, []); assert.equal(writes.length, 2);
    });
    await scenario('an unrelated completed tombstone cannot replace the submitted deletion reference', async ({ page, control, writes, submit }) => {
      control.replyOverride = { idempotency_key: 'unrelated-completed', kind: 'delete', state: 'completed', deletion: { stage: 'completed' } };
      await submit(); await page.locator('#notice').filter({ hasText: '受理结果尚未确认' }).waitFor();
      assert.doesNotMatch(await page.locator('#notice').innerText(), /已删除/);
      const originalID = writes[0].body.idempotency_key;
      const refs = await page.evaluate(() => Object.keys(localStorage).filter(key => key.includes(':rule-commands:') && key.includes(':pending:')).map(key => key.split(':pending:')[1]));
      assert.deepEqual(refs, [originalID]);
      await page.reload(); await page.locator('.rule-command-progress').filter({ hasText: originalID }).waitFor();
      assert.equal(writes.length, 1);
    });
    await scenario('temporary task read failure retains data but confirmed removal clears cached detail and navigation', async ({ page, control, finish, origin, writes }) => {
      await page.goto(origin + '/#tasks/quality_run%3Aowned'); await page.locator('.task-detail-heading').filter({ hasText: '原规则检测结果' }).waitFor();
      control.failTask = true; await page.click('#tasks-refresh'); await page.locator('#tasks-read-note').filter({ hasText: '保留上次' }).waitFor();
      assert.equal(await page.locator('.task-detail-heading').count(), 1);
      control.failTask = false; finish(); await page.click('#tasks-refresh'); await page.locator('#tasks-detail-content').filter({ hasText: '已不存在' }).waitFor();
      assert.equal(await page.locator('.task-detail-heading,.task-detail-actions a').count(), 0);
      await page.getByRole('link', { name: '返回后台任务', exact: false }).click(); await page.locator('.task-row').first().waitFor();
      assert.doesNotMatch(await page.locator('#tasks-list').innerText(), /原规则检测结果/); assert.equal(writes.length, 0);
    });
    await scenario('authoritative rule removal clears open owned detail while keeping other history', async ({ page, finish, writes }) => {
      await page.click('[data-rule-select=a]'); await page.locator('#operations-history [data-run=owned]').click(); await page.locator('#quality-detail[open] #quality-detail-content').filter({ hasText: 'owned' }).waitFor();
      finish(); await page.evaluate(() => new Promise(resolve => {
        document.querySelector('#quality-detail').addEventListener('close', resolve, { once:true });
        document.querySelector('#refresh').click();
      }));
      await page.locator('#quality-detail').waitFor({ state: 'hidden' });
      assert.equal(await page.locator('#quality-detail-content').innerText(), '');
      await page.locator('#operations-history [data-run=unrelated]').waitFor();
      assert.equal(await page.locator('#ops-scope-label').innerText(), '全部规则'); assert.equal(writes.length, 0);
    });
    await scenario('scope preview and recent dispatch distinguish waiting, skipped and excluded with real check times', async ({ page, rules, scope, writes }) => {
      Object.assign(rules[0], { retry_at: scope.retry_at, last_scope_dispatch: { ...scope, at: scope.checked_at, matched: scope.count, details: scope.skip_details } });
      await page.click('#refresh'); await page.click('[data-rule-select=a]');
      await page.locator('#ops-rule-context [data-skip-rule=a] summary').click();
      await page.locator('#ops-rule-context').filter({ hasText: '等待 1 个' }).waitFor();
      const context = await page.locator('#ops-rule-context').innerText();
      assert.match(context, /等待 1 个.*跳过 1 个.*范围外 1 个/s);
      assert.match(context, /本轮等待.*目录暂时不可读/s); assert.match(context, /本轮跳过.*凭证当前停用/s); assert.match(context, /范围外.*当前对象未启用/s);
      assert.match(context, /最近核对/); assert.match(context, /下次检查/);
      await page.click('[data-rule-run=a]');
      await page.locator('#action-dialog[open]').waitFor();
      const description = await page.locator('#action-description').innerText();
      assert.match(description, /等待 1 个.*跳过 1 个.*范围外 1 个/s); assert.match(description, /最近核对.*下次检查/);
      await page.click('#action-cancel'); assert.equal(writes.length, 0);
      await page.click('[data-rule-edit=a]');
      assert.match(await page.locator('#rule-scope-detail').innerText(), /仅本规则.*已授权自动恢复.*不探测任意停用对象/);
      await page.keyboard.press('Escape');
    });
    await scenario('a cleaned dispatch deep link shows the receipt without reopening a missing run or batch', async ({ page, control, origin, writes }) => {
      control.cleared = 'cleared-dispatch';
      const reads = [];
      page.on('request', req => { const u = new URL(req.url()); if (u.pathname.endsWith('/runs/detail') || u.searchParams.has('scope_batch_id')) reads.push(u.pathname); });
      await page.goto(origin + '/#operations?command=' + control.cleared);
      await page.locator('#rule-command-note').filter({hasText:'检测记录已清理'}).waitFor();
      assert(await page.locator('#ops-dispatch-receipt').isHidden());
      assert(await page.locator('#quality-detail').isHidden());
      assert.deepEqual(reads, []);
      assert.equal(writes.length, 0);
    });
    await scenario('consumed former rule command clears the local reference without recreating a business task', async ({ page, control, writes }) => {
      control.consumed = 'removed-rule-command';
      const storageKey = 'credential-ops:rule-commands:/v0/management/plugins/credential-ops:pending:' + control.consumed;
      await page.evaluate(key => localStorage.setItem(key, 'run:removed-rule:3'), storageKey);
      await page.reload();
      await page.waitForFunction(key => localStorage.getItem(key) === null, storageKey);
      assert.equal(await page.locator('#rule-command-note > div').count(), 0); assert.equal(writes.length, 0);
    });
    await fs.writeFile(path.join(output, 'report.json'), JSON.stringify(report, null, 2) + '\n');
    console.log(JSON.stringify({ passed: true, checks: report.checks.length, layouts: report.layouts.length, report: path.join(output, 'report.json') }));
  } finally { await browser?.close(); fixture.kill(); }
}
main().catch(error => { console.error(error); process.exitCode = 1; });
