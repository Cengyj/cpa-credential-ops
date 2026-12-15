'use strict';
// This fixture accepts only same-origin authenticated reads. Every row is synthetic.
const assert=require('node:assert/strict');
const {spawn}=require('node:child_process');
const {once}=require('node:events');
const {createInterface}=require('node:readline');
const path=require('node:path'),fs=require('node:fs');
const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'playwright');
const api='/v0/management/plugins/credential-ops';
const header='x-credential-ops-accounts';
const proof='accounts-v1=';
const rows=()=>Array.from({length:2000},(_,i)=>({
  id:'fixture-'+i,email:'sample-'+i+'@example.test',label:'合成账号 '+i,plan_type:'plus',
  auth_id:'fixture-slot-'+i,revision:1,health_status:'healthy',health_reason:'no_auth_failure_observed'
}));
const output=process.env.UI_OUTPUT;
function gate() { let release;const wait=new Promise(done=>release=done);return {wait,release}; }
async function check(browser,info){
  const origin=new URL(info.url).origin;
  const context=await browser.newContext({locale:'zh-CN',timezoneId:'Asia/Shanghai',viewport:{width:1440,height:900},reducedMotion:'reduce'});
  const items=rows(), calls=[], errors=[], held=gate(), late=gate();
  let mode='initial',version=1,jobs=0;
  const proofOf=()=>version.toString(16).padStart(64,'0');
  await context.addInitScript(({api,origin,key})=>{if(location.origin===origin)localStorage.setItem('credential-ops:management-key:'+api,key)}, {api,origin,key:info.management_key});
  await context.route('**/*',async route=>{
    const req=route.request(), url=new URL(req.url());
    if(url.origin!==origin || req.method()!=='GET'){errors.push('unexpected request');return route.abort()}
    if(!url.pathname.startsWith(api+'/'))return route.continue();
    const name=url.pathname.slice(api.length),headers=req.headers();
    if(headers.authorization!=='Bearer '+info.management_key||url.search.includes('accounts-v1')){errors.push('authentication');return route.abort()}
    if(name!=='/login/accounts'&&headers[header]){errors.push('misdirected validator');return route.abort()}
    if(name==='/login/targets'){errors.push('unnecessary targets');return route.abort()}
    if(name==='/login/jobs')return route.fulfill({json:{items:[{id:'log-'+(++jobs),account_id:'unrelated',status:'succeeded',revision:1}]}});
    if(name==='/login/capabilities'){
      if(mode==='initial')await held.wait;
      if(mode==='capability-error')return route.fulfill({status:503,json:{error:'unavailable'}});
    }
    if(name!=='/login/accounts')return route.continue();
    const basis=headers[header]||'',generation=proofOf();
    const event={mode,conditional:basis.startsWith(proof),offered:!!basis};calls.push(event);
    const reply={headers:{[header]:proof+generation},json:{items}};
    if(basis===proof+generation)reply.json={same_as:generation,total:items.length};
    if(mode==='wrong-count')reply.json.total=1999;
    if(mode==='contradiction')reply.json.items=[];
    if(mode==='old') {reply.headers={};reply.json={items}}
    if(mode==='no-proof')reply.headers={};
    if(mode==='bad-id')reply.json={items:[items[0],items[0]]};
    if(mode==='lost') {reply.status=503;reply.headers={};reply.json={error:'synthetic'}}
    if(mode==='late'){
      reply.json={items:[{...items[0],label:'迟到的旧数据'}]};
      await late.wait;
    }
    event.bytes=Buffer.byteLength(JSON.stringify(reply.json));event.short=!!reply.json.same_as;
    return route.fulfill(reply).catch(()=>{});
  });
  const page=await context.newPage(),el=s=>page.locator(s);
  const row=i=>el('[data-account-row="fixture-'+i+'"]');
  const more=row(0).locator('[data-account-action=more]');
  const waitPaint=()=>page.evaluate(()=>new Promise(done=>requestAnimationFrame(()=>requestAnimationFrame(done))));
  const refresh=async step=>{
    mode=step;
    const before=calls.length;
    const response=page.waitForResponse(r=>r.url().endsWith(api+'/login/accounts'));
    await el('#refresh').click();await response;
    await page.waitForFunction(()=>!document.querySelector('#refresh').hasAttribute('aria-busy'));
    await waitPaint();
    assert.equal(calls.length,before+1,step);
    return calls.at(-1);
  };
  const stale=async()=>{
    assert.ok(await el('#account-list-summary').isVisible());
    assert.equal(await el('.account-row').count(),20);
    assert.ok(await row(1).locator('[data-account-action=start]').isDisabled());
    assert.match(await el('#account-page-label').textContent(),/2000/);
  };
  const capture=async name=>{if(output)await page.screenshot({path:path.join(output,name+'.png'),caret:'hide'})};
  page.setDefaultTimeout(8000);
  page.on('pageerror',()=>errors.push('page error'));
  try{
    await page.goto(origin+'/#login');
    await more.waitFor();
    assert.equal(calls.length,1,'first verified list must be consumed');
    await more.click();await waitPaint();
    assert.ok(await el('#account-actions-menu').isVisible(),'the more menu must work before auxiliary reads finish');
    assert.ok(await el('#account-logout-all').isDisabled(),'no capability evidence');
    await page.keyboard.press('Escape');
    held.release();
    await page.waitForFunction(()=>!document.querySelector('[data-account-action=start]').disabled);
    assert.ok(calls[0].offered&&!calls[0].conditional);
    await waitPaint();
    await page.evaluate(()=>{
      window.previousRows=Array.from(document.querySelectorAll('.account-row'));
      window.listMutations=[];
      new MutationObserver(changes=>listMutations.push(...changes.map(c=>c.type))).observe(document.querySelector('#account-list'),{subtree:true,childList:true,attributes:true,characterData:true});
    });
    const same=await refresh('same');
    assert.ok(same.short&&same.bytes<128);
    assert.deepEqual(await page.evaluate(()=>listMutations),[],'an unrelated history row must not rebuild or mutate the account table');
    items[1].plan_type='enterprise';items[1].binding_read_error='identity_conflict';version++;
    const change=await refresh('host-change');
    assert.equal(change.short,false);
    assert.equal(await row(1).locator('.account-status-text').first().innerText(),'状态待核实');
    assert.ok(await row(1).locator('.account-health-tag.warn').isVisible());
    assert.equal(await row(1).locator('.account-plan-value').innerText(),'Enterprise');
    assert.match(await el('#account-status-filter option[value=attention]').textContent(),/· 1$/);
    assert.equal(await page.evaluate(()=>previousRows.filter(r=>r.isConnected).length),19);
    await capture('binding-unverified');
    await el('#account-status-filter').selectOption('attention');
    assert.equal(await el('.account-row').count(),1);
    assert.equal(await el('.account-row').getAttribute('data-account-row'),'fixture-1');
    await el('#account-status-filter').selectOption('all');
    await el('#account-page-next').click();
    assert.equal(await el('.account-row').first().getAttribute('data-account-row'),'fixture-20');
    await el('#account-search').fill('sample-1999@');
    assert.equal(await el('.account-row').count(),1);assert.ok(await row(1999).isVisible());
    await el('#account-search').fill('');
    for(const fault of ['wrong-count','no-proof','contradiction','bad-id','lost']){
      await refresh(fault);await stale();
      const restored=await refresh('restored');
      assert.equal(restored.conditional,false,'a broken proof must force a complete read');
      assert.ok(await el('#account-list-summary').isHidden());
      assert.ok(await row(0).locator('[data-account-action=start]').isEnabled());
    }
    await refresh('capability-error');
    assert.ok(await row(0).locator('[data-account-action=start]').isDisabled());
    assert.ok(await more.isEnabled());
    await refresh('old');
    assert.ok(await row(0).locator('[data-account-action=start]').isEnabled());
    assert.equal((await refresh('negotiated-again')).conditional,false);
    delete items[1].binding_read_error;items[1].plan_type='pro';version++;
    await refresh('recovered');
    assert.ok(await row(1).locator('.account-health-tag.good').isVisible());
    await capture('binding-restored');
    mode='late';
    const started=page.waitForRequest(r=>r.url().endsWith(api+'/login/accounts'));
    await el('#refresh').click();await started;
    await el('[data-page=manual]').click();await el('#target').waitFor();
    mode='returned';await el('[data-page=login]').click();
    await page.waitForFunction(()=>document.querySelector('#account-import-open')?.disabled===false);
    late.release();await waitPaint();
    await page.waitForFunction(()=>!document.querySelector('#refresh').hasAttribute('aria-busy'));
    await waitPaint();
    assert.equal(calls.at(-1).mode,'returned');
    assert.equal(calls.at(-1).conditional,false);
    assert.equal(await el('.account-row').count(),20);
    assert.doesNotMatch(await el('#account-list').textContent(),/迟到/);
    assert.ok(await page.evaluate(()=>!JSON.stringify([Object.entries(localStorage),Object.entries(sessionStorage)]).match(/example\.test|accounts-v1|fixture-slot-/)));
    assert.deepEqual(errors,[]);
    return {calls,jobs,writes:0,targets:0,unrelatedMutations:0,retainedRows:19,errors};
  }finally{held.release();late.release();await context.close()}
}
(async()=>{
  const child=spawn(process.execPath,[path.resolve('scripts/login_ui_fixture.cjs')],{stdio:['ignore','pipe','inherit']});
  const stopped=once(child,'exit');let browser;
  try{
    const [line]=await once(createInterface({input:child.stdout}),'line'), info=JSON.parse(line),url=new URL(info.url);
    assert.equal(info.fixture,'synthetic-plugin-ui');assert.equal(info.pid,child.pid);
    assert.equal(info.model_execution,'disabled');assert.equal(url.hostname,'127.0.0.1');assert.equal(url.protocol,'http:');assert(!['8317','8318'].includes(url.port));
    if(output)fs.mkdirSync(output,{recursive:true});
    browser=await chromium.launch({executablePath:process.env.CHROME_PATH,args:['--disable-background-networking']});
    const result=await check(browser,info);
    if(output)fs.writeFileSync(path.join(output,'projection.json'),JSON.stringify({browser:browser.version(),...result},null,2)+'\n');
    console.log('Verified original-position controls, list receipts, external changes, recovery and navigation.',result.calls.length,'list reads.');
  }finally{await browser?.close();child.kill('SIGTERM');await stopped}
})().catch(error=>{console.error(error);process.exitCode=1});
