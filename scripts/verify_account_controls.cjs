// Account workspace at the real UI entry, backed by a disposable in-memory HTTP fixture.
const assert = require('node:assert/strict');
const {spawn} = require('node:child_process');
const {once} = require('node:events');
const fs = require('node:fs');
const path = require('node:path');
const {createInterface} = require('node:readline');
const {chromium} = require(process.env.PLAYWRIGHT_MODULE ||
  '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');

async function run() {
  const child = spawn(process.execPath,[path.join(__dirname,'login_ui_fixture.cjs')],{stdio:['ignore','pipe','inherit']});
  const exit = once(child,'exit');
  let browser;
  try {
    const [line] = await Promise.race([once(createInterface({input:child.stdout}),'line'),exit.then(()=>{throw Error('Fixture exited');})]);
    const info = JSON.parse(line), origin = new URL(info.url).origin;
    assert.equal(info.fixture,'synthetic-plugin-ui'); assert.equal(info.pid,child.pid);
    const prefix = '/v0/management/plugins/credential-ops';
    browser = await chromium.launch({executablePath:process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'});
    const ctx = await browser.newContext({viewport:{width:1280,height:720}});
    // Avoid putting even synthetic credentials on the user's system clipboard.
    await ctx.addInitScript(()=>Object.defineProperty(navigator,'clipboard',{value:{writeText:async text=>{window.copyLength=text.length;}}}));
    let empty = true;
    const reports = [], writes = [], errors = [], imported = [];
    const call = (url, init={}) => fetch(origin+prefix+'/login'+url,{
      ...init,headers:{Authorization:'Bearer '+info.management_key,...init.headers}});
    const read = async url => (await call(url)).json();
    const savedSettings = await read('/accounts/settings');
    const initialAccounts = (await read('/accounts')).items.length;
    const initialJobs = (await read('/jobs?limit=200')).items.map(row=>row.id);
    await ctx.route('**/*',async route=>{
      const req=route.request(), u=new URL(req.url()); assert.equal(u.origin,origin);
      if(req.method()!=='GET') writes.push([req.method(),u.pathname]);
      if(empty && req.method()==='GET' && u.pathname.endsWith('/login/accounts')) return route.fulfill({json:{items:[]}});
      if(u.pathname.endsWith('/accounts/import')){
        const data=req.postDataJSON(); assert.equal(data.proxy_url,'direct'); assert.equal(data.entries.length,23);
        const res=await route.fetch(); const result=await res.json(); assert.equal(res.status(),200);
        imported.push(...result.items.map(row=>row.id)); empty=false;
        return route.fulfill({response:res,json:result});
      }
      if(u.pathname.endsWith('/conversion/preview')){
        return route.fulfill({json:{items:[{index:0,status:'ready',name:'fixture',filename:'fixture.json',credential:{type:'codex'}}],ready:1,source_ref:'fixture-preview'}});
      }
      if(req.method()==='GET' && u.pathname.endsWith('/accounts/detail') && u.searchParams.get('id')==='fixture-uncertain'){
        const res=await route.fetch(); const result=await res.json();
        result.security_recovery.activation_confirmed=true; result.security_recovery.can_complete=true;
        return route.fulfill({response:res,json:result});
      }
      if(u.pathname.endsWith('/accounts/security/complete')){
        assert.deepEqual(req.postDataJSON(),{id:'fixture-uncertain',job_id:'fixture-job-uncertain',revision:1});
        return route.fulfill({json:{id:'fixture-job-uncertain',status:'interrupted',phase:'totp_saved',totp_reset:true}});
      }
      if(req.method()==='GET' || u.pathname.endsWith('/accounts/settings') && req.method()==='PUT') return route.continue();
      throw Error('Unexpected synthetic write: '+req.method()+' '+u.pathname);
    });
    const page=await ctx.newPage(); page.on('pageerror',e=>errors.push(e.message)); page.setDefaultTimeout(6000);
    const get=id=>page.locator('#'+id), click=id=>get(id).click();
    const hidden=id=>get(id).waitFor({state:'hidden'});
    await page.goto(origin+'/management.html#/auth-files');
    await page.evaluate(([p,k])=>localStorage.setItem('credential-ops:management-key:'+p,k),[prefix,info.management_key]);
    await page.goto(origin+'/#login');
    await get('account-empty').waitFor();
    assert.doesNotMatch(await get('account-empty').innerText(), /导入|邮箱----密码/);
    await click('account-import-open');
    assert(await get('account-import-submit').isDisabled());
    await click('account-import-close'); await hidden('account-import-dialog');
    await click('account-import-open');
    const form=get('account-import-text'), row=n=>'coverage'+n+'@example.test----fixture-password----JBSWY3DPEHPK3PXP';
    await form.fill(row(0)+'\ninvalid'); await click('account-import-submit'); await get('account-import-error').filter({hasText:'第 2 行'}).waitFor();
    await form.fill(row(0)+'\n'+row(0)); await click('account-import-submit'); await get('account-import-error').filter({hasText:'重复'}).waitFor();
    await form.fill(row(0).replace('JBSWY3DPEHPK3PXP','123456')); await click('account-import-submit'); await get('account-import-error').filter({hasText:'2FA'}).waitFor();
    await form.fill(Array.from({length:101},(_,n)=>row(n)).join('\n')); assert(await get('account-import-submit').isDisabled());
    assert.equal(writes.length,0);
    await form.fill(Array.from({length:23},(_,n)=>row(n)).join('\n')); await page.locator('#account-import-dialog .login-proxy-options summary').click(); await get('account-import-proxy').fill('direct'); await click('account-import-submit');
    await hidden('account-import-dialog'); await get('account-page-label').filter({hasText:'1–20'}).waitFor();
    assert.equal(imported.length,23); await click('account-page-next'); assert.match(await get('account-page-label').innerText(),/21–/);
    await click('account-page-prev'); await get('account-search').fill('coverage22@example.test');
    await page.locator('[data-account-row]').filter({hasText:'coverage22@example.test'}).waitFor();
    assert.equal(await page.locator('[data-account-row]').count(),1);
    assert.deepEqual((await read('/jobs?limit=200')).items.map(r=>r.id),initialJobs);
    reports.push('Empty-state import, close, invalid line, duplicate, invalid TOTP, 101 limit, 23 valid, proxy, pagination and search. No login submission.');
    await get('account-search').fill('');
    await click('account-settings-open');
    const inspection=get('account-inspection-enabled'), auto=get('account-auto-enabled');
    if(await inspection.isChecked()) await inspection.uncheck();
    await inspection.check();
    if(await auto.isChecked()) await auto.uncheck();
    await auto.check(); await get('account-interval').fill('25');
    await click('account-settings-save');
    await page.waitForFunction(()=>document.getElementById('account-settings-save').disabled);
    await page.locator('[data-account-surface-close=settings]').last().click();
    let saved=await read('/accounts/settings');
    assert(saved.inspection_enabled && saved.auto_relogin_enabled && saved.interval_minutes===25);
    reports.push('Global inspection, 25 minute interval and auto-login consent submitted together.');
    async function edit(id) {
      const source=(await read('/accounts')).items.find(a=>a.id===id);
      await get('account-search').fill(source.email);
      await page.locator('[data-account-row="'+id+'"] [data-account-action=more]').click();
      await page.locator('[data-account-menu-action=edit]').click();
      await get('account-editor-dialog').waitFor(); await page.waitForFunction(()=>document.querySelector('#account-email').value.length>0);
    }
    await edit('fixture-new');
    await get('account-editor-save').waitFor({state:'attached'});
    await page.locator('#account-login-options summary').click();
    const destination = get('account-login-target'), existing = await destination.locator('option').nth(1).getAttribute('value');
    await destination.selectOption(existing); await destination.selectOption('');
    assert.equal(await destination.inputValue(),'');
    await click('account-editor-close'); await hidden('account-editor-dialog');
    reports.push('An unbound profile switches between an existing target and creating a credential; closing submits no login.');
    await edit('fixture-enabled'); await click('account-email'); assert(await get('account-email').evaluate(n=>n.readOnly));
    await click('account-copy-material'); assert(await page.evaluate(()=>window.copyLength>10));
    const permit=get('account-auto-relogin'); await permit.setChecked(!(await permit.isChecked()));
    await click('account-editor-cancel'); await hidden('account-editor-dialog');
    assert(!writes.some(([,p])=>p.endsWith('/accounts/entry')));
    await edit('fixture-new'); await get('account-login-options').locator('summary').click();
    await get('account-login-target').selectOption({index:1}); await click('account-login-start'); await get('account-login-dialog').waitFor();
    await click('account-login-close'); await hidden('account-login-dialog');
    if(await get('account-editor-dialog').isVisible()) await click('account-editor-cancel');
    assert(!writes.some(([,p])=>p.endsWith('/accounts/start')));
    reports.push('Profile read-only email, synthetic clipboard, unsaved account permission discarded, existing credential selected then login closed.');
    await edit('fixture-uncertain'); await click('account-security-recovery-secret');
    assert(await get('account-security-recovery-secret').evaluate(n=>n.readOnly && n.value.length>0));
    await click('account-security-complete'); await hidden('account-editor-dialog');
    assert.equal(writes.filter(([,p])=>p.includes('/accounts/security')).length,1);
    reports.push('Confirmed recovery material shown read-only; completing local save submitted only the local completion route (mocked).');
    await click('account-convert-open'); await click('account-convert-close'); await hidden('account-convert-dialog');
    await click('account-convert-open'); await get('account-convert-paste').locator('summary').click();
    await get('account-convert-source').fill('{"accounts":[{}]}'); await click('account-convert-preview');
    await get('account-convert-results').waitFor(); await click('account-convert-edit'); await get('account-convert-input').waitFor();
    await click('account-convert-close'); await hidden('account-convert-dialog');
    assert(!writes.some(([,p])=>p.endsWith('/conversion/upload')));
    await click('account-history-open'); const job=page.locator('[data-login-job="fixture-job-enabled"]');
    await job.click(); await click('login-history-delete-open'); await click('login-history-delete-no');
    assert(!writes.some(([m])=>m==='DELETE'));
    reports.push('Preview reset and close perform no upload. Cancelling history deletion performs no delete.');
    assert.deepEqual(errors,[]);
    for(const id of imported){
      const current=(await read('/accounts/detail?id='+encodeURIComponent(id))).account;
      const response=await call('/accounts/entry',{method:'DELETE',headers:{'Content-Type':'application/json','Idempotency-Key':'delete-'+id},body:JSON.stringify({id,revision:current.revision})});
      assert.equal(response.status,200);
    }
    saved=await read('/accounts/settings');
    const response=await call('/accounts/settings',{method:'PUT',headers:{'Content-Type':'application/json','Idempotency-Key':'restore-fixture-settings'},
      body:JSON.stringify({...savedSettings,revision:saved.revision})});
    assert.equal(response.status,200);
    assert.equal((await read('/accounts')).items.length,initialAccounts);
    fs.mkdirSync(process.argv[2],{recursive:true}); fs.writeFileSync(path.join(process.argv[2],'controls.json'),
      JSON.stringify({layer:'controlled browser API',run:child.pid,imported:23,removed:23,settings_restored:true,external_actions:0,
        mocked:['business API in-memory fixture','clipboard','confirmed recovery and completion','conversion preview','initial empty list'],
        reports},null,2)+'\n');
  } finally {await browser?.close(); child.kill(); await exit;}
}
run().catch(error=>{console.error(error);process.exitCode=1;});
