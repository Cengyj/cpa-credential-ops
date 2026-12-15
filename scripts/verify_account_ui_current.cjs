'use strict';
// Current-surface replacement for the historical six-column journey. All data
// and all writes are confined to a child process with an in-memory fixture.
const assert = require('node:assert/strict');
const path = require('node:path');
const {spawn} = require('node:child_process');
const {once} = require('node:events');
const {createInterface} = require('node:readline');
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const prefix = '/v0/management/plugins/credential-ops';
const settle = page => page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
function latch() {
  const {promise:seen,resolve:mark} = Promise.withResolvers();
  const {promise:wait,resolve:release} = Promise.withResolvers();
  return {seen,mark,wait,release};
}
async function barrier(promise) {
  let timer;
  try {
    await Promise.race([promise,new Promise((_,reject)=>{timer=setTimeout(()=>reject(Error('Fixture did not receive request')),5000)})]);
  } finally { clearTimeout(timer); }
}
const diagnostic = [
  {id:1,time:'2026-11-16T11:51:13.126737Z',level:'info',status:'queued',phase:'queued'},
  {id:2,time:'2026-11-16T11:51:13.140813Z',level:'info',status:'running',phase:'authorization'},
  {id:3,time:'2026-11-16T11:51:15.757957Z',level:'warn',status:'interaction_required',phase:'',
    error_code:'interaction_required',error_stage:'authorization',error_reason:'unsupported_request'},
];
const forbidden = 'UNPROJECTED_FIXTURE_TEXT';
async function journey(browser, info, mode) {
  const origin = new URL(info.url).origin;
  const context = await browser.newContext({viewport:{width:1440,height:900},locale:'zh-CN',
    timezoneId:'Asia/Shanghai',reducedMotion:'reduce'});
  const writes = [], errors = [], holds = new Set();
  const state = {mode,history:'normal',logRevision:1};
  function hold(key) {
    const gate = latch();
    holds.add(gate);
    state[key] = gate;
    return gate;
  }
  const pause = async key => {
    const gate = state[key];
    if (!gate) return;
    delete state[key]; gate.mark();
    await gate.wait; holds.delete(gate);
  };
  try {
    await context.addInitScript(({origin,prefix,key}) => {
      if (window !== window.top || location.origin !== origin) return;
      localStorage.setItem('credential-ops:management-key:' + prefix,key);
      Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText: async message => {
        if (window.denyCopy) throw Error('Clipboard blocked');
        window.copiedLog = message;
      }}});
    },{origin,prefix,key:info.management_key});
    await context.route('**/*',async route => {
      const req = route.request(), u = new URL(req.url()), method = req.method();
      const reject = () => {errors.push('Unexpected '+method+' request');return route.abort()};
      if (u.origin !== origin) return reject();
      if (!u.pathname.startsWith(prefix + '/')) return method==='GET'?route.continue():reject();
      if (req.headers().authorization !== 'Bearer '+info.management_key) return reject();
      const name = u.pathname.slice(prefix.length);
      if (method !== 'GET') {
        writes.push(method+' '+name);
        if (mode==='row-login') {
          if (name!=='/login/accounts/start' || method!=='POST' || !state.expectedRow) return reject();
          const data = req.postDataJSON();
          assert.deepEqual(data,{id:state.expectedRow,revision:1,upload_to_cpa:true});
          assert.ok(req.headers()['idempotency-key']);
          state.expectedRow = '';
          await pause('accept');
          return route.continue();
        }
        if (mode!=='forms') return reject();
        if (name==='/login/accounts/import' && method==='POST') {
          const data=req.postDataJSON();
          assert.equal(data.entries.length,1);
          assert.ok(data.entries[0].password==='  test----value  ');
          assert.equal(data.proxy_url,'direct');
          if (state.failWrite) return route.fulfill({status:503,json:{code:'storage_unavailable',message:forbidden}});
          await pause('import');
        } else if (name==='/login/accounts/entry' && method==='PUT') {
          await pause('save');
        } else if (name!=='/login/accounts/inspect' || method!=='POST') return reject();
        return route.continue();
      }
      if (mode==='row-login' && name==='/login/targets') return reject();
      if (state.deny && name==='/login/accounts') return route.fulfill({status:401,json:{code:'unauthorized'}});
      if (name==='/login/vault/status') {
        if (mode==='legacy') return route.fulfill({json:{available:true,initialized:false}});
        if (mode==='unavailable') return route.fulfill({json:{available:false,initialized:true,storage_mode:'plaintext'}});
      }
      if (name==='/login/accounts/detail') await pause('detail');
      if (mode==='dense' && name==='/login/accounts') {
        const response=await route.fetch({maxRedirects:0}), {items}=await response.json();
        const example=items.find(row=>row.id==='fixture-enabled');
        const moreRows=Array.from({length:26},(_,n)=>({
          ...example,id:'fixture-extra-'+n,email:'operations.'+n+'@example.test',label:n===24?'生产主账号':'',
          revision:1,auth_id:'sample-'+n+'.json',health_status:'unknown',health_reason:'no_auth_failure_observed',
          auto_relogin:false,last_job_id:'',last_job_status:'committed',last_job_credential_enabled:true,
          attention_required:n%4===0,security_pending:false,
        }));
        Object.assign(moreRows[1],{auth_id:'',health_status:'not_linked',last_job_status:'running'});
        moreRows[2].last_job_status='commit_unknown';
        moreRows[3].last_job_status='saved_not_adopted';
        Object.assign(moreRows[5],{proxy_source:'account',proxy_error:'invalid_proxy'});
        Object.assign(moreRows[6],{proxy_source:'login_default',proxy_error:'proxy_auth_unsupported'});
        moreRows[7].email='very.long.account.name.for.workspace@example.test';
        return route.fulfill({response,json:{items:[example,...moreRows]}});
      }
      if (mode==='history' && name==='/login/detail') await pause('historyRead');
      if (mode==='history' && name==='/login/jobs') {
        const response=await route.fetch({maxRedirects:0}), data=await response.json();
        if (state.bump) data.items[1].revision++;
        return route.fulfill({response,json:data});
      }
      if (mode!=='logs' || !['/login/logs','/login/jobs','/login/accounts'].includes(name)) return route.continue();
      if (name==='/login/logs') {
        await pause('log');
        if (state.failLogs) return route.fulfill({status:503,json:{code:'storage_unavailable',message:forbidden}});
        if (state.short && u.searchParams.get('id')==='fixture-job-failed') {
          return route.fulfill({json:{job_id:'fixture-job-failed',entries:diagnostic.map(e=>({...e,unused:forbidden}))}});
        }
      }
      const response=await route.fetch({maxRedirects:0}), data=await response.json();
      if (name==='/login/jobs') {
        const job=data.items.find(j=>j.id==='fixture-job-failed');
        if (job) {
          job.revision=state.logRevision;
          if (state.short) Object.assign(job,{status:'interaction_required',error_code:'interaction_required',error_stage:'authorization',error_reason:'unsupported_request'});
          if (state.history==='foreign' && u.searchParams.get('account_id')==='fixture-failed') {
            data.items.push({...job,id:'wrong-owner',account_id:'fixture-new'});
          }
        }
      } else if (name==='/login/logs') {
        for (const entry of data.entries) entry.unused=forbidden;
        if (data.job_id==='fixture-job-failed' && state.logRevision>1) {
          data.entries.push({...data.entries.at(-1),id:8,revision:state.logRevision});
          data.retained_count=8;data.last_id=8;
        }
      }
      return route.fulfill({response,json:data});
    });
    const page=await context.newPage();
    page.setDefaultTimeout(5300);
    page.on('pageerror', error=>errors.push(error.name));
    const $=s=>page.locator(s), click=s=>$(s).click(), focused=s=>$(s).evaluate(n=>n===document.activeElement);
    const row=id=>'[data-account-row="fixture-'+id+'"]';
    const act=(id,key)=>row(id)+' .account-action[data-account-action="'+key+'"]';
    const edit=async id=>{await click(act(id,'more'));await click('[data-account-menu-action=edit]')};
    const ready=()=>$('#account-editor-save:enabled').waitFor();
    const hide=selector=>$(selector).waitFor({state:'hidden'});
    const checkClear=async()=>assert.ok(await page.evaluate(()=>![...document.querySelectorAll('#account-editor [data-login-secret]')].some(n=>n.value)));
    const refresh=async()=>{
      const response=page.waitForResponse(r=>new URL(r.url()).pathname.endsWith('/login/accounts'));
      await $('#refresh').evaluate(node=>node.click());
      await (await response).finished();
      await page.waitForFunction(()=>!document.getElementById('refresh').hasAttribute('aria-busy'));
      await settle(page);
    };
    await page.goto(info.url);
    await $('#account-import-open:enabled').waitFor();
    await $(act(mode==='dense'?'enabled':'new','more')+':enabled').waitFor();
    assert.equal(await $('tbody#account-list').count(),1);
    assert.equal(await $('[data-page=login][aria-current=page]').count(),1);
    assert.equal(await $('[data-login-view]').count(),0);
    assert.deepEqual(await $('.account-table thead th').allTextContents(),['账号','CPA 状态','最近操作','操作']);
    assert.deepEqual(await $('#account-status-filter option').evaluateAll(nodes=>nodes.map(n=>n.value)),['all','attention','linked','active']);
    assert.equal(await $('#account-list .account-expand,#account-vault-init,#login-vault-init').count(),0);
    assert.equal(await $('dialog[open]').count(),0);
    assert.equal(writes.length,0);
    const text='#account-import-text', invalid='#account-import-error', submit='#account-import-submit';
    const sample='roundtrip@example.test----  test----value  ----JBSWY3DPEHPK3PXP';
    if (['legacy','unavailable'].includes(mode)) {
      await click('#account-import-open');
      await $(text).fill(sample);
      await $('#account-vault-note').filter({hasText:/不支持|不可用|升级/}).waitFor();
      assert.ok(await $(submit).isDisabled());
      // A read-only list may still advertise independent login capability.
      // Verify the blocked store mutations without invoking those actions.
      assert.ok(await $(act('new','delete')).isDisabled());
      await click('#account-import-cancel');
      await edit('enabled');await page.waitForFunction(()=>document.getElementById('account-email').value.length>0);
      assert.ok(await $('#account-editor-save').isDisabled());
      assert.ok(await $('#account-delete-open').isDisabled());
      await click('#account-editor-close');await checkClear();
    } else if (mode==='forms') {
      await $('#account-search').fill('fixture-new');
      await click('#account-import-open');
      assert.ok(await focused(text));
      assert.ok(await $('#account-import-dialog').evaluate(n=>n.matches(':modal')));
      await $(text).fill(sample+'\n \n');
      assert.match(await $('#account-import-count').innerText(),/^1 \/ 100/);
      const nav=await $('[data-page=operations]').boundingBox();
      await page.mouse.click(nav.x+nav.width/2,nav.y+nav.height/2);
      assert.ok(await $('[data-page=login][aria-current=page]').isVisible());
      await page.keyboard.press('Escape');await hide('#account-import-dialog');
      assert.ok(await focused('#account-import-open'));assert.equal(await $(text).inputValue(),'');
      await click('#account-import-open');await $(text).fill(sample);await click('#account-import-cancel');
      assert.ok(await focused('#account-import-open'));assert.equal(await $(text).inputValue(),'');
      assert.equal(await $('#account-search').inputValue(),'fixture-new');
      await $('#account-search').fill('');await click('#account-import-open');
      for (const input of ['invalid row',sample+'\n'+sample.replace('roundtrip','ROUNDTRIP')]) {
        await $(text).fill(input);await click(submit);
        assert.ok(await focused(invalid));assert.ok(await $(text).evaluate((el,v)=>el.value===v,input));
      }
      assert.deepEqual(writes,[]);
      await click('#account-import-dialog .login-proxy-options summary');
      const fill=async()=>{await $(text).fill(sample);await $('#account-import-proxy').fill('direct')};
      state.failWrite=true;await fill();await click(submit);
      await $(invalid).filter({hasText:/无法保存登录记录/}).waitFor();
      assert.ok(!(await $(invalid).textContent()).includes(forbidden));
      assert.equal(await $(text).inputValue(),'');assert.equal(await $('#account-import-proxy').inputValue(),'');
      assert.equal(await $('#account-list').getByText('roundtrip@example.test').count(),0);
      state.failWrite=false;
      const pending=hold('import');
      await fill();await click(submit);await barrier(pending.seen);
      assert.equal(await $(text).inputValue(),'');assert.equal(await $('#account-import-proxy').inputValue(),'');
      await page.keyboard.press('Escape');assert.ok(await $('#account-import-dialog').isVisible());
      await $('#account-import-form').dispatchEvent('submit');await settle(page);
      assert.equal(writes.length,2);pending.release();await hide('#account-import-dialog');
      await $('#account-search').fill('roundtrip@example.test');
      const imported=$('[data-account-row]').filter({hasText:'roundtrip@example.test'});
      await imported.waitFor();assert.equal(await imported.count(),1);
      await imported.locator('[data-account-action=more]').click();
      await click('[data-account-menu-action=edit]');await ready();
      assert.equal(await $('#account-proxy-url').inputValue(),'direct');
      assert.ok(await $('#account-password').evaluate(n=>n.value==='  test----value  '));
      assert.ok(await $('#account-email').evaluate(n=>n.readOnly));
      assert.ok(await $('#account-auto-relogin').isDisabled());
      await $('#account-label').fill('保存后可搜索');
      await $('#account-proxy-url').fill('');
      const save=hold('save');await click('#account-editor-save');await barrier(save.seen);
      assert.ok(await $('#account-editor-save').isDisabled());
      assert.equal(await $('#account-password').inputValue(),'');assert.equal(await $('#account-totp').inputValue(),'');
      await page.keyboard.press('Escape');assert.ok(await $('#account-editor-dialog').isVisible());
      save.release();await hide('#account-editor-dialog');await checkClear();
      await $('#account-search').fill('保存后可搜索');
      await imported.waitFor();
      await imported.locator('[data-account-action=more]').click();
      await click('[data-account-menu-action=edit]');await ready();
      assert.equal(await $('#account-proxy-url').inputValue(),'');
      await page.keyboard.press('Escape');await checkClear();
      await $('#account-search').fill('');await click('#account-inspect');
      await $('#account-inspect:enabled').waitFor();
      assert.deepEqual(writes,['POST /login/accounts/import','POST /login/accounts/import','PUT /login/accounts/entry','POST /login/accounts/inspect']);
    } else if (mode==='dense') {
      const filter=$('#account-status-filter'), search=$('#account-search');
      const list=$('#account-list .account-row'), viewport=$('#account-table-wrap');
      assert.equal(await list.count(),20);
      assert.deepEqual(await filter.locator('option').evaluateAll(opts=>opts.map(n=>Number(n.textContent.split('·')[1]))),[27,9,26,1]);
      assert.equal(await $(row('extra-0')+' .account-health-tag.good').count(),0);
      assert.match(await $(row('extra-0')+' .account-health-tag').innerText(),/状态未知/);
      assert.match(await $(row('extra-7')).innerText(),/very.long.account.name.for.workspace@example.test/);
      assert.doesNotMatch(await list.first().innerText(),/synthetic@example/);
      for(const n of [1,2,3,5,6])assert.ok(await $(act('extra-'+n,'start')).isDisabled());
      assert.equal(await $('#account-list .account-proxy-value,#account-list .account-network').count(),0);
      await click('#account-page-next');assert.equal(await list.count(),7);
      assert.ok(await $('#account-page-next').isDisabled());
      await click('#account-page-prev');assert.equal(await list.count(),20);
      for(const [value,count] of [['active',1],['attention',9],['linked',20],['all',20]]) {
        await filter.selectOption(value);
        assert.equal(await list.count(),count);
      }
      for (const query of ['operations.24@example.test','生产主账号','sample-24.json']) {
        await search.fill(query);assert.equal(await list.count(),1);
        assert.equal(await list.first().getAttribute('data-account-row'),'fixture-extra-24');
      }
      await search.fill('fixture-cpa-enabled.json');await filter.selectOption('linked');
      await edit('enabled');await ready();
      assert.ok(await $('#account-editor-dialog').evaluate(d=>d.matches(':modal') && d.contains(document.activeElement)));
      await search.evaluate(n=>n.focus());
      assert.ok(await $('#account-editor-dialog').evaluate(d=>d.contains(document.activeElement)));
      await page.keyboard.press('Escape');await checkClear();
      await click('#account-import-open');await $(text).fill(sample);await click('#account-import-cancel');
      assert.equal(await search.inputValue(),'fixture-cpa-enabled.json');
      assert.equal(await filter.inputValue(),'linked');assert.equal(await list.count(),1);
      await search.fill('query-without-any-matches');await $('#account-no-results').waitFor();
      await click('#account-clear-filter');
      assert.equal(await search.inputValue(),'');assert.equal(await filter.inputValue(),'all');
      assert.equal(await list.count(),20);
      for(const theme of ['light','white','dark']) {
        await $('#theme-toggle').selectOption(theme);
        for(const [width,height] of [[1280,720],[1554,605]]) {
          await page.setViewportSize({width,height});await settle(page);
          // The current four-column layout scrolls with the document. The
          // pre-redesign table had a separate vertical scroll owner.
          await page.evaluate(()=>window.scrollTo(0,0));await settle(page);
          const shape=await viewport.evaluate(v=>{
            const root=document.scrollingElement, first=v.querySelector('tbody tr').getBoundingClientRect();
            return {tall:root.scrollHeight>root.clientHeight,owner:root.tagName,
              local:v.scrollHeight>v.clientHeight+1,firstRow:first.bottom<=innerHeight+1};
          });
          assert.deepEqual(shape,{tall:true,owner:'HTML',local:false,firstRow:true});
          await $('#account-page-next').scrollIntoViewIfNeeded();await settle(page);
          assert.ok(await $('#account-page-next').evaluate(n=>n.getBoundingClientRect().bottom<=innerHeight+1));
        }
      }
      await page.evaluate(()=>window.scrollTo(0,0));await settle(page);
      const top=await page.evaluate(()=>{window.scrollTo(0,96);return window.scrollY});assert.ok(top>0);
      await click('#account-import-open');await $(text).fill(sample+'\n\n'+sample.replace('roundtrip','second'));
      assert.match(await $('#account-import-count').innerText(),/^2 \/ 100/);
      await click('#account-import-close');assert.equal(await page.evaluate(()=>window.scrollY),top);
      await click('#account-import-open');assert.match(await $('#account-import-count').innerText(),/^0 \/ 100/);
      await $(text).fill(sample);
      await page.evaluate(()=>location.hash='#manual');await hide('#account-import-dialog');
      assert.equal(await $(text).inputValue(),'');
      await click('[data-page=login]');await $('#account-import-open:enabled').waitFor();
      assert.equal(await list.count(),20);
    } else if (mode==='row-login') {
      // The current surface has the upload choice first. Accepting it once
      // must never require an additional commit or navigate to another page.
      assert.equal(info.state,'memory-only');
      assert.equal(info.control_url,origin+'/__fixture/control');
      for (const [id,intent,binding] of [
        ['new','import','fixture-fixture-new.json'],
        ['enabled','reauthorize','fixture-cpa-enabled.json'],
      ]) {
        const start=$(act(id,'start')), target=$(row(id));
        const count=writes.length;
        await start.click();
        await $('#account-login-upload').check();
        assert.equal(writes.length,count);
        state.expectedRow='fixture-'+id;
        const held=hold('accept');
        const result=page.waitForResponse(response=>response.url().endsWith('/login/accounts/start')&&response.request().method()==='POST');
        await click('#account-login-submit');await barrier(held.seen);
        assert.ok(await start.isDisabled());
        assert.match(await start.innerText(),/提交中/);
        await $('#account-login-form').evaluate(form=>form.requestSubmit());
        await settle(page);assert.equal(writes.length,count+1);
        held.release();
        const job=await (await result).json();
        assert.equal(job.account_id,'fixture-'+id);
        assert.equal(job.intent,intent);
        assert.ok(job.auto_commit&&job.enable_credential&&!job.credential_enabled);
        await start.filter({hasText:'登录中'}).waitFor();
        const completion=await fetch(info.control_url,{method:'POST',redirect:'error',
          headers:{'Content-Type':'application/json','X-Fixture-Key':info.control_key},
          body:JSON.stringify({action:'job',id:job.id,status:'committed'})});
        assert.ok(completion.ok && (await completion.json()).credential_enabled);
        await refresh();
        await target.locator('.account-job-status').filter({hasText:'已保存并启用'}).waitFor();
        assert.ok((await target.locator('.account-status').getAttribute('title')).includes(binding));
        assert.equal(await target.locator('.account-health-tag.good').count(),0);
        assert.ok(await start.isEnabled());
        assert.equal(await $('dialog[open]').count(),0);
        assert.equal(await $('[data-page=login][aria-current=page]').count(),1);
        assert.equal(writes.length,count+1);
      }
      assert.deepEqual(writes,['POST /login/accounts/start','POST /login/accounts/start']);
    } else if (mode==='history') {
      const list=$('#login-jobs'), detail=$('#login-job-detail');
      const selected=()=>list.locator('[aria-pressed=true]').getAttribute('data-login-job');
      await click('#account-history-open');await list.locator('[data-login-job]').nth(50).waitFor({state:'attached'});
      const chosen=list.locator('[data-login-job]').nth(47), id=await chosen.getAttribute('data-login-job');
      await chosen.click();await detail.locator('.login-detail-identity').waitFor();
      assert.equal(await selected(),id);
      const visible=()=>list.evaluate(l=>{
        const rect=l.getBoundingClientRect(), item=l.querySelector('[aria-pressed=true]').getBoundingClientRect();
        return item.top>=rect.top-1 && item.bottom<=rect.bottom+1;
      });
      assert.ok(await visible());
      await list.evaluate(n=>n.scrollTop=0);state.bump=true;
      await refresh();assert.equal(await list.evaluate(n=>n.scrollTop),0);
      await page.keyboard.press('Escape');await click('#account-history-open');await settle(page);
      assert.equal(await selected(),id);assert.ok(await visible());
      const slow=list.locator('[data-login-job="fixture-job-failed"]'), next=list.locator('[data-login-job="fixture-job-enabled"]');
      const held=hold('historyRead');
      const late=page.waitForResponse(r=>r.url().includes('/login/detail?id=fixture-job-failed'));
      await slow.click();await barrier(held.seen);
      assert.equal(await detail.locator('[data-login-action],.login-detail-identity').count(),0);
      await next.click();
      await detail.locator('.login-detail-identity').filter({hasText:'fixture-enabled@example.test'}).waitFor();
      held.release();await (await late).finished();await settle(page);
      assert.equal(await selected(),'fixture-job-enabled');
      assert.match(await detail.innerText(),/fixture-enabled@example.test/);
      assert.doesNotMatch(await detail.innerText(),/fixture-failed@example.test/);
    } else if (mode==='privacy') {
      const held=hold('detail');await edit('new');await barrier(held.seen);
      await click('#account-editor-close');await checkClear();
      await edit('enabled');await ready();
      const returned=page.waitForResponse(r=>r.url().includes('/accounts/detail?id=fixture-new'));
      held.release();await (await returned).finished();await settle(page);
      assert.equal(await $('#account-email').inputValue(),'fixture-enabled@example.test');
      await click('#account-delete-open');await click('#account-delete-no');
      assert.ok(await $('#account-password').evaluate(n=>!!n.value));
      await page.keyboard.press('Escape');await checkClear();assert.ok(await focused(act('enabled','more')));
      const late=hold('detail');await edit('new');await barrier(late.seen);
      state.deny=true;
      const denied=page.waitForResponse(r=>r.status()===401);
      await $('#refresh').evaluate(node=>node.click());await denied;
      await hide('#account-editor-dialog');late.release();await settle(page);
      await checkClear();assert.equal(await $('[data-account-row]').count(),0);
      assert.ok(await page.evaluate(()=>[localStorage,sessionStorage].every(store=>!Object.values(store).some(v=>/example\.test|SYNTHETIC|offline-key|JBSWY/.test(v)))));
    } else if (mode==='logs') {
      const panel='.account-log-panel', area='#account-log-viewport', entry=area+' .account-log-entry';
      const tool=name=>'[data-account-log-action="'+name+'"]';
      const waitLog=async n=>{await $(entry).nth(n-1).waitFor();await $(tool('refresh')+':enabled').waitFor();assert.equal(await $(entry).count(),n)};
      const log=id=>click(act(id,'logs'));
      const refreshLog=async()=>{await click(tool('refresh'));await $(tool('refresh')+':enabled').waitFor()};
      await log('failed');await waitLog(7);
      assert.equal(await $(row('failed')+' + .account-log-row td[colspan="4"]').count(),1);
      await click(tool('errors'));assert.ok(await $(entry).count()>0&&await $(entry).count()<7);
      await click(tool('copy'));await page.waitForFunction(()=>!!window.copiedLog);
      assert.ok(await page.evaluate(text=>!window.copiedLog.includes(text)&&window.copiedLog.includes('proxy_connection_failed')&&window.copiedLog.includes('queued'),forbidden));
      await page.evaluate(()=>{window.denyCopy=true});await click(tool('copy'));
      await $('.account-log-read-error').filter({hasText:'复制失败'}).waitFor();
      await click(tool('all'));await refreshLog();await waitLog(7);
      await $('[data-log-search]').fill('proxy_connection_failed');assert.equal(await $(entry).count(),1);
      await $('[data-log-search]').fill('');await waitLog(7);
      const summary=$(entry+' summary').first();
      await summary.click();
      assert.ok(await $(area+' details').first().evaluate(n=>n.open));
      assert.equal(await $(tool('follow')).getAttribute('aria-pressed'),'false');
      const top=await $(area).evaluate(n=>{n.scrollTop=10;return n.scrollTop});
      assert.ok(top>0);await summary.focus();
      await refresh();
      assert.ok(await summary.evaluate(node=>document.activeElement===node&&node.parentElement.open));
      assert.equal(await $(area).evaluate(n=>n.scrollTop),top);
      state.logRevision++;
      await $(tool('refresh')).evaluate(n=>n.click());await waitLog(8);
      assert.ok(await summary.evaluate(node=>document.activeElement===node&&node.parentElement.open));
      assert.equal(await $(area).evaluate(n=>n.scrollTop),top);
      state.failLogs=true;await refreshLog();
      await $('.account-log-read-error').filter({hasText:'保留'}).waitFor();
      assert.equal(await $(entry).count(),8);
      state.failLogs=false;await refreshLog();await hide('.account-log-read-error');
      state.history='foreign';await click(tool('history'));
      await $('.account-log-read-error').filter({hasText:'保留'}).waitFor();
      assert.equal(await $('[data-log-job] option[value=wrong-owner]').count(),0);
      state.history='normal';await refreshLog();await hide('.account-log-read-error');
      await click(tool('current'));
      const delayed=hold('log');await click(tool('refresh'));await barrier(delayed.seen);
      await log('history');await waitLog(2);
      delayed.release();await settle(page);
      assert.equal(await $(panel).count(),1);assert.match(await $(panel).innerText(),/早期任务/);
      assert.match(await $(panel).innerText(),/#21/);
      assert.equal(await $(entry).count(),2);await log('history');await hide(panel);
      state.short=true;state.logRevision++;await log('failed');await waitLog(3);
      assert.match(await $('.account-log-overview').innerText(),/2\.63\s*s/);
      const explanation=await $('.account-log-result').innerText();
      assert.match(explanation,/暂不支持/);assert.match(explanation,/授权/);
      assert.match(explanation,/不代表密码或 2FA 错误/);
      assert.doesNotMatch(explanation,/账号被封禁|临时登录/);
      assert.doesNotMatch(await $(entry).nth(1).innerText(),/完成登录授权/);
      assert.equal(await $(entry+'.is-warning').count(),1);
      await $(entry+' summary').last().click();
      assert.equal(await $(panel).evaluate((node,text)=>node.textContent.includes(text),forbidden),false);
      const download=page.waitForEvent('download');await click(tool('export'));
      const file=await download, stream=await file.createReadStream();
      const chunks=[];for await (const part of stream) chunks.push(part);
      const json=JSON.parse(Buffer.concat(chunks).toString('utf8'));
      assert.equal(json.jobs.length,1);assert.deepEqual(json.jobs[0].events,diagnostic);
      assert.equal(json.read_incomplete,false);assert.ok(!JSON.stringify(json).includes(forbidden));
      await file.delete();
      for(const theme of ['light','white','dark'])for(const [width,height] of [[1554,605],[1440,900],[1280,720],[800,900],[768,900],[390,844],[360,800],[320,700]]){
        await $('#theme-toggle').selectOption(theme);
        await page.setViewportSize({width,height});await settle(page);
        assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
        const shape=await $(row('failed')).evaluate(n=>({
          groups:['primary','secondary'].map(name=>[...n.querySelectorAll('.account-'+name+'-actions button')].map(button=>button.dataset.accountAction)),
          row:getComputedStyle(n).display,toolbar:[...n.querySelectorAll('.account-action')].every(button=>button.checkVisibility()&&button.offsetWidth>0),
        }));
        assert.deepEqual(shape.groups,[['start','reset_totp','delete'],['upload','logs','more']]);
        assert.equal(shape.row,width<=800?'grid':'table-row');assert.ok(shape.toolbar);
        assert.equal(await $(panel).count(),1);
      }
    } else throw Error('Unknown mode');
    if (!['forms','row-login'].includes(mode)) assert.deepEqual(writes,[]);
    assert.deepEqual(errors,[]);
    console.log('PASS',mode,'synthetic writes',writes.length);
  } finally {
    for (const gate of holds) gate.release();
    await context.close();
  }
}
(async()=>{
  const child=spawn(process.execPath,[path.join(__dirname,'login_ui_fixture.cjs')],{stdio:['ignore','pipe','inherit']});
  const stopped=once(child,'exit');
  let browser;
  try {
    const [line]=await Promise.race([once(createInterface({input:child.stdout}),'line'),stopped.then(()=>{throw Error('No fixture')})]);
    const info=JSON.parse(line),u=new URL(info.url);
    assert.equal(info.fixture,'synthetic-plugin-ui');assert.equal(info.pid,child.pid);assert.equal(info.model_execution,'disabled');
    assert.ok(u.protocol==='http:'&&u.hostname==='127.0.0.1'&&u.port&&!['8317','8318'].includes(u.port));
    browser=await chromium.launch({executablePath:process.env.CHROME_PATH,args:['--disable-background-networking']});
    assert.equal(info.state,'memory-only');
    assert.equal(info.control_url,u.origin+'/__fixture/control');
    for (const mode of ['dense','history','legacy','unavailable','privacy','logs','forms','row-login']) {
      // Each journey starts from the same synthetic revisions, including after edits.
      const reset=await fetch(info.control_url,{method:'POST',redirect:'error',
        headers:{'Content-Type':'application/json','X-Fixture-Key':info.control_key},
        body:JSON.stringify({action:'reset'})});
      assert.ok(reset.ok && (await reset.json()).reset);
      await journey(browser,info,mode);
    }
  } finally {await browser?.close();child.kill('SIGTERM');await stopped}
})().catch(error=>{console.error(error);process.exitCode=1});
