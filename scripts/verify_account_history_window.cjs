// Synthetic summaries and receipts exercise navigation independently of native persistence.
const assert = require('node:assert/strict');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const fs = require('node:fs');
const path = require('node:path');
const { createInterface } = require('node:readline');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE ||
  '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');

async function main() {
  const fixture = spawn(process.execPath, [path.join(__dirname, 'login_ui_fixture.cjs')], {stdio: ['ignore','pipe','inherit']});
  const exited = once(fixture, 'exit');
  let browser;
  try {
    const [line] = await Promise.race([once(createInterface({input:fixture.stdout}), 'line'), exited.then(() => {throw Error('Fixture exited');})]);
    const info = JSON.parse(line), origin = new URL(info.url).origin;
    assert.equal(info.fixture, 'synthetic-plugin-ui'); assert.equal(info.pid, fixture.pid);
    const recent = Array.from({length:200}, (_, n) => ({
      id:'recent-' + n, method:'browser', intent:'import', status:'cancelled', revision:2,
      created_at:'2026-11-28T01:00:00Z', email:'new-' + n + '@example.invalid', can_delete:true,
    }));
    const old = {...recent[0], id:'archive-window-test', email:'old@example.invalid', created_at:'2026-11-27T01:00:00Z'};
    const summary = {ref:'account_job:' + old.id, id:old.id, domain:'accounts', kind:'login', source:'manual',
      object:{label:'archive-window-test'}, summary:'历史账号任务', status:'cancelled', allowed_actions:['view'],
      href:'#login?job=' + old.id, active:false, needs_attention:false, created_at:old.created_at};
    browser = await chromium.launch({executablePath:process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'});
    const ctx = await browser.newContext({viewport:{width:1280,height:720}, reducedMotion:'reduce'});
    const reads = [], writes = [], errors = [];
    let deleted = false;
    await ctx.route('**/*', async route => {
      const request = route.request(), url = new URL(request.url());
      assert.equal(url.origin, origin);
      if (request.method() === 'DELETE' && url.pathname.endsWith('/login/jobs')) {
        assert.deepEqual(request.postDataJSON(), {job_id:old.id, revision:old.revision});
        writes.push(request.headers()['idempotency-key']); deleted = true;
        return route.abort('connectionfailed');
      }
      assert.equal(request.method(), 'GET');
      if (url.pathname.endsWith('/login/jobs')) return route.fulfill({json:{items:recent,has_more:!deleted}});
      if (url.pathname.endsWith('/login/detail')) {
        const id = url.searchParams.get('id');
        if (id === old.id) reads.push(deleted ? 'missing' : 'present');
        const job = id === old.id && !deleted ? old : recent.find(row => row.id === id);
        return route.fulfill({status:job ? 200 : 404,json:job || {code:'not_found'}});
      }
      if (url.pathname.endsWith('/login/logs')) return route.fulfill({json:{
        job_id:url.searchParams.get('id'),revision:2,entries:[],legacy:false,retained_count:0}});
      if (url.pathname.endsWith('/tasks')) return route.fulfill({json:{
        items:deleted ? [] : [summary],has_more:false,partial:false,counts:{total:deleted ? 0 : 1,active:0,attention:0}}});
      if (url.pathname.endsWith('/tasks/detail')) return route.fulfill({status:deleted?404:200,json:deleted?{code:'not_found'}:summary});
      return route.continue();
    });
    const page = await ctx.newPage();
    page.on('pageerror', error => errors.push(error.message));
    const prefix = '/v0/management/plugins/credential-ops';
    await page.goto(origin + '/management.html#/auth-files');
    await page.evaluate(([prefix,key])=>localStorage.setItem('credential-ops:management-key:'+prefix,key), [prefix,info.management_key]);
    await page.goto(origin + '/#login');
    await page.locator('#account-history-open:enabled').click();
    await page.locator('#login-task-search').fill('absent-from-archive');
    await page.locator('#login-task-filter').selectOption('active');
    await page.locator('#login-history-dialog').press('Escape');
    await page.locator('#account-search').fill('absent-account');
    await page.locator('#account-clear-filter').click();
    await page.locator('#account-history-open').click();
    assert.equal(await page.locator('#login-task-search').inputValue(), 'absent-from-archive');
    assert.equal(await page.locator('#login-task-filter').inputValue(), 'active');
    await page.locator('#login-task-total a[href="#tasks"]').click();
    await page.locator('.task-title').click();
    await page.locator('a[href="#login?job=' + old.id + '"]').click();
    const selected = page.locator('[data-login-job="' + old.id + '"][aria-pressed=true]');
    await page.locator('.login-detail-identity').filter({hasText:old.email}).waitFor();
    await selected.waitFor();
    assert.equal(await page.locator('#login-task-search').inputValue(), '');
    assert.equal(await page.locator('#login-task-filter').inputValue(), 'all');
    await page.locator('#login-history-delete-open:enabled').click();
    await page.locator('#login-history-delete-yes').click();
    await page.locator('#login-job-detail').filter({hasText:'已删除或不存在'}).waitFor();
    await page.locator('#login-history-delete').waitFor({state:'hidden'});
    assert.equal(writes.length,1); assert(reads.includes('missing'));
    await page.locator('#login-history-dialog').press('Escape');
    await page.locator('#account-history-open').click();
    await page.locator('#login-job-detail').filter({hasText:'已删除或不存在'}).waitFor();
    await page.reload();
    await page.locator('#login-job-detail').filter({hasText:'已删除或不存在'}).waitFor();
    assert(!(await page.locator('.login-detail-identity').count()));
    assert(await page.locator('#login-history-delete-open').isDisabled());
    await page.locator('[data-login-job="recent-0"]').click();
    await page.locator('.login-detail-identity').filter({hasText:recent[0].email}).waitFor();
    assert.deepEqual(errors,[]); assert.equal(writes.length,1);
    fs.writeFileSync(process.argv[2], JSON.stringify({layer:'controlled browser API', prior_window:200,
      account_filter_isolated:true, archive_link_clears_incompatible_filters:true, missing_notice_survives_close:true,
      archive_link:true, selected_old_job:true, missing_confirmed_after_lost_reply:true, stale_link_refresh:true,
      other_job_opened:true, intercepted_deletes:writes.length, external_writes:0},null,2)+'\n');
  } finally {
    await browser?.close();
    fixture.kill(); await exited;
  }
}
main().catch(error => {console.error(error); process.exitCode=1;});
