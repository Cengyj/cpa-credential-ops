// Only the loopback, memory-only fixture serves GETs. No command reaches a server.
'use strict';
const {spawn}=require('node:child_process');
const {once}=require('node:events');
const {createInterface}=require('node:readline');
const fs=require('node:fs');
const path=require('node:path');
const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'playwright');
const assert=require('node:assert/strict');
const prefix='/v0/management/plugins/credential-ops';
const items=['a','b','c'].map((auth_id,i)=>({auth_id,auth_index:'slot-'+i,email:'same@example.test',can_update:i!==2,identity_version:'v1'}));
const field='#account-login-target', panel='#account-login-options', start='#account-login-start';
const more=id=>`[data-account-row="fixture-${id}"] [data-account-action="more"]`;
const delay=ms=>new Promise(resolve=>setTimeout(resolve,ms));
const gate=()=>{let release;const wait=new Promise(done=>release=done);return {wait,release}};
async function scenario(browser,info,kind) {
  const context=await browser.newContext({viewport:{width:1440,height:900},locale:'zh-CN',timezoneId:'Asia/Shanghai',reducedMotion:'reduce'});
  const origin=new URL(info.url).origin, errors=[], writes=[], reads=[], calls=[];
  const barrier=gate();
  const listMarker='display-forbidden';
  const editorProxy='http://fixture:editor-only@proxy.invalid:8080';
  let next=items, failure=0, binding=false, changed=false, hold=false, heldList=false, expected=null;
  await context.addInitScript(({key,prefix,origin})=>{
    if(location.origin===origin&&!localStorage.getItem('credential-ops:management-key:'+prefix))localStorage.setItem('credential-ops:management-key:'+prefix,key);
  },{key:info.management_key,prefix,origin});
  await context.route('**/*',async route=>{
    const req=route.request(), u=new URL(req.url()), path=u.pathname.slice(prefix.length);
    if(u.origin!==origin){errors.push('wrong origin');return route.abort()}
    if(!u.pathname.startsWith(prefix+'/'))return route.continue();
    if(req.headers().authorization!=='Bearer '+info.management_key){errors.push('invalid fixture identity');return route.abort()}
    if(req.method()!=='GET'){
      if(req.method()!=='POST'||path!=='/login/accounts/start'||!expected){errors.push('unexpected mutation');return route.abort()}
      const data=req.postDataJSON();
      assert.equal(data.id,'fixture-new');
      assert.equal(data.revision,1);
      assert.equal(data.target_auth_id,expected==='new'?undefined:expected);
      assert.ok(req.headers()['idempotency-key']);
      writes.push(expected); expected=null;
      return route.fulfill({status:400,json:{code:'invalid_request'}});
    }
    calls.push(path);
    if(kind==='privacy' && (path==='/login/accounts/detail'||path==='/login/accounts')){
      const detail=path.endsWith('/detail');
      if(detail)await barrier.wait;
      if(detail)return route.fulfill({json:{account:{id:'fixture-new',revision:1,proxy_url:editorProxy,effective_proxy_url:editorProxy,proxy_source:'account'},credentials:{email:'example@example.test',password:'',totp_secret:''}}}).catch(()=>{});
      const response=await route.fetch(), data=await response.json();
      const row=data.items.find(a=>a.id==='fixture-new');
      row.proxy_url='http://fixture:'+listMarker+'@proxy.invalid:8080';
      row.effective_proxy_url=row.proxy_url;
      row.proxy_source='account';
      return route.fulfill({response,json:data}).catch(()=>{});
    }
    if(heldList&&path==='/login/accounts')await barrier.wait;
    if(kind==='detail'&&hold&&path==='/login/accounts/detail')await barrier.wait;
    if(path==='/login/targets') {
      const data=next, status=failure||200;
      reads.push(status);
      if(hold)await barrier.wait;
      return route.fulfill({status,json:status===200?{items:data}:{code:'sdk_unavailable'}}).catch(()=>{});
    }
    if(path==='/login/accounts'&&binding||path==='/login/accounts/detail'&&changed) {
      const response=await route.fetch(), data=await response.json();
      const account=path.endsWith('/detail')?data.account:data.items.find(row=>row.id==='fixture-new');
      account.auth_id='now-bound';account.identity_version='changed';account.revision++;
      return route.fulfill({response,json:data});
    }
    return route.continue();
  });
  const page=await context.newPage(), get=sel=>page.locator(sel), click=sel=>get(sel).click();
  page.on('pageerror',()=>errors.push('page error'));
  page.setDefaultTimeout(7000);
  const paint=()=>page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))));
  const open=async(id='new',expand=true)=>{
    await click(more(id));
    await click('[data-account-menu-action="edit"]');
    await page.waitForFunction(()=>document.querySelector('#account-editor-dialog').open&&document.querySelector('#account-editor').getAttribute('aria-busy')==='false');
    if(expand)await click(panel+' summary');
  };
  const close=()=>click('#account-editor-close');
  const waitOptions=n=>page.waitForFunction(n=>document.querySelector('#account-login-target').options.length===n&&document.querySelector('#account-login-target').getAttribute('aria-busy')!=='true',n);
  const refresh=async()=>{
    const pending=page.waitForResponse(r=>r.url().endsWith('/login/targets'));
    await page.evaluate(()=>document.querySelector('#refresh').click());
    await pending;
    await page.waitForFunction(()=>!document.querySelector('#refresh').hasAttribute('aria-busy')&&document.querySelector('#account-login-target').getAttribute('aria-busy')!=='true');
    await paint();
  };
  const invalid=async()=>{
    assert.equal(await get(field).inputValue(),'a');
    assert.equal(await get(field).getAttribute('aria-invalid'),'true');
    assert.match(await get('#account-login-note').textContent(),/失效/);
    assert.ok(await get(start).isDisabled());
  };
  try{
    await page.goto(origin+'/#login');
    await page.waitForFunction(s=>document.querySelector(s)?.disabled===false,more('new'));
    await paint();
    assert.equal(reads.length,0,'ordinary accounts must not issue a directory scan');
    if(kind==='privacy') {
      const started=page.waitForRequest(r=>r.url().includes('/login/accounts/detail?'));
      await click(more('new'));
      await click('[data-account-menu-action="edit"]');await started;
      const proxy=get('#account-proxy-url'), saved=get('#account-effective-proxy');
      assert.ok(await get('#account-editor-save').isDisabled());
      assert.ok(!(await proxy.inputValue()).includes(listMarker),'only the detail response may supply a proxy password');
      assert.ok(!(await saved.textContent()).includes(listMarker));
      barrier.release();
      await page.waitForFunction(()=>!document.querySelector('#account-editor-save').disabled);
      assert.ok(await proxy.inputValue()===editorProxy);
      assert.ok(await proxy.isEditable());
      await close();await paint();
      assert.ok(!(await proxy.inputValue())&&!(await saved.textContent()));
      assert.equal(reads.length,0);
    } else if(kind==='bound') {
      await open('enabled',false); assert.ok(await get(panel).isHidden()); await close();
      changed=true;await open('new',false);assert.ok(await get(panel).isHidden());await close();
      assert.equal(reads.length,0);
    } else if(kind==='pending'||kind==='identity') {
      hold=true;
      const started=page.waitForRequest(r=>r.url().endsWith('/login/targets'));
      await open();await started;
      assert.match(await get('#account-login-note').textContent(),/核实/);
      assert.ok(await get(start).isDisabled());
      if(kind==='identity') {
        await page.evaluate(prefix=>{
          const key='credential-ops:management-key:'+prefix;
          localStorage.removeItem(key);
          dispatchEvent(new StorageEvent('storage',{key,newValue:null}));
        },prefix);
        await get('#account-editor-dialog').waitFor({state:'hidden'});
        barrier.release();await paint();assert.equal(await get(field+' option').count(),1);
        assert.equal(await get('[data-account-row]').count(),0);
      } else {
        await close();
        assert.ok(await get(more('new')).isEnabled());
        assert.ok(await get('#account-search').isEnabled());
        await click('[data-account-row="fixture-enabled"] [data-account-action="logs"].account-logs-action');
        await get('#account-log-viewport').waitFor();
        next=[items[1]];hold=false;
        await open('failed');await waitOptions(2);
        await get(field).selectOption('b');
        barrier.release();await delay(70);await paint();
        assert.equal(await get(field).inputValue(),'b');
        assert.equal(await get(field+' option').count(),2);
        assert.deepEqual(reads,[200,200]);
      }
    } else if(kind==='detail') {
      hold=true;
      const started=page.waitForRequest(r=>r.url().includes('/login/accounts/detail?'));
      await click(more('new'));
      await click('[data-account-menu-action="edit"]');await started;
      await page.evaluate(()=>dispatchEvent(new PageTransitionEvent('pagehide',{persisted:true})));
      const late=page.waitForResponse(r=>r.url().includes('/login/accounts/detail?'));
      hold=false;barrier.release();await (await late).finished();
      await page.evaluate(()=>dispatchEvent(new PageTransitionEvent('pageshow',{persisted:true})));
      await paint();
      assert.ok(await get('#account-editor-retry').isEnabled());
      assert.ok(await get('#account-editor-save').isDisabled());
      assert.ok(await get('#account-password').evaluate(input=>!input.value));
      assert.equal(calls.filter(path=>path==='/login/accounts/detail').length,1);
      await click('#account-editor-retry');
      await page.waitForFunction(()=>document.querySelector('#account-editor').getAttribute('aria-busy')==='false'&&document.querySelector('#account-editor-retry').hidden);
      await click(panel+' summary');
      await waitOptions(3);
      assert.equal(calls.filter(path=>path==='/login/accounts/detail').length,2);
    } else if(kind==='resume') {
      await open();await waitOptions(3);
      await get(field).selectOption('a');
      await get('#account-label').fill('保留未保存的资料修改');
      heldList=true;
      const sent=page.waitForRequest(r=>r.url().endsWith('/login/accounts'));
      await page.evaluate(()=>document.querySelector('#refresh').click());
      await sent;
      await page.evaluate(()=>dispatchEvent(new PageTransitionEvent('pagehide',{persisted:true})));
      const count=reads.length;
      next=[items[1]];heldList=false;
      barrier.release();
      await delay(100);
      assert.equal(reads.length,count);
      await page.evaluate(()=>dispatchEvent(new PageTransitionEvent('pageshow',{persisted:true})));
      await get(field+'[aria-invalid=true]').waitFor({timeout:1800});
      await invalid();
      assert.equal(reads.length,count+1,'one fresh validation after the interrupted list read');
      assert.equal(await get('#account-label').inputValue(),'保留未保存的资料修改');
    } else if(kind==='empty') {
      next=[];await open();
      await get('#account-login-note').filter({hasText:'没有可更新'}).waitFor();
      assert.equal(await get(field+' option').count(),1);
      assert.ok(await get(start).isEnabled());
      await click(panel+' summary');await click(panel+' summary');await paint();
      assert.deepEqual(reads,[200]);
    } else if(kind==='recovery'||kind==='binding'||kind==='revoked'||kind==='replacement'||kind==='new'||kind==='existing') {
      await open('new',false);
      assert.equal(reads.length,0);
      await click(panel+' summary');
      await waitOptions(3);
      await get(field).selectOption('a');
      if(kind==='recovery') {
        failure=503;await refresh();
        assert.equal(await get(field).inputValue(),'a');assert.ok(await get(start).isDisabled());
        assert.match(await get('#account-login-note').textContent(),/上次/);
        failure=0;next=items.slice().reverse();await refresh();
        assert.equal(await get(field).inputValue(),'a');assert.ok(await get(start).isEnabled());
        next=[items[0],items[0]];await refresh();
        assert.equal(await get(field).inputValue(),'a');assert.ok(await get(start).isDisabled());
        next=items;await refresh();
        assert.ok(await get(start).isEnabled());
      } else if(kind==='binding') {
        binding=true;await refresh();
        assert.ok(await get(start).isDisabled());
        assert.match(await get('#account-login-note').textContent(),/绑定/);
      } else if(kind==='existing'||kind==='new') {
        if(kind==='new')await get(field).selectOption('');
        expected=kind==='new'?'new':'a';
        await click(start);
        await click('#account-login-submit');
        await page.waitForFunction(()=>!document.querySelector('#account-login-dialog').open);
        await paint();
        assert.deepEqual(writes,[kind==='new'?'new':'a']);
      } else {
        await click(start);
        next=kind==='replacement'?[{...items[0],identity_version:'v2'},items[1]]:[items[1]];
        await refresh();
        assert.ok(await get('#account-login-submit').isDisabled());
        await page.evaluate(()=>document.querySelector('#account-login-form').requestSubmit());
        assert.ok(await get('#account-login-dialog').isVisible());
        await click('#account-login-cancel');await invalid();
        next=items;await refresh();await invalid();
        await get(field).selectOption('');
        assert.ok(await get(start).isEnabled());
        await get(field).selectOption('b');
        assert.ok(await get(start).isEnabled());
        await click(start);await click('#account-login-cancel');
      }
    }
    assert.equal(writes.length,['new','existing'].includes(kind)?1:0);
    assert.deepEqual(errors,[]);
    return {kind,reads,writes:writes.length,details:calls.filter(p=>p==='/login/accounts/detail').length,errors};
  }finally{barrier.release();await context.close()}
}
(async()=>{
  const child=spawn(process.execPath,[path.resolve('scripts/login_ui_fixture.cjs')],{stdio:['ignore','pipe','inherit']});
  const stopped=once(child,'exit');
  let browser;
  try{
    const [line]=await once(createInterface({input:child.stdout}),'line'),info=JSON.parse(line),url=new URL(info.url);
    assert.equal(info.fixture,'synthetic-plugin-ui');assert.equal(info.pid,child.pid);
    assert.equal(info.model_execution,'disabled');assert.equal(url.hostname,'127.0.0.1');assert.equal(url.protocol,'http:');assert(!['8317','8318'].includes(url.port));
    browser=await chromium.launch({executablePath:process.env.CHROME_PATH,args:['--disable-background-networking']});
    const trials=[];
    for (const name of ['privacy','detail','resume','bound','empty','pending','identity','binding','recovery','replacement','revoked','new','existing']) {
      const trial=await scenario(browser,info,name);trials.push(trial);console.log(name,'passed');
    }
    if(process.env.UI_OUTPUT) {
      fs.mkdirSync(process.env.UI_OUTPUT,{recursive:true});
      fs.writeFileSync(path.join(process.env.UI_OUTPUT,'lifecycle.json'),JSON.stringify({browser:browser.version(),trials},null,2)+'\n');
    }
  }finally{await browser?.close();child.kill('SIGTERM');await stopped}
})().catch(e=>{console.error(e);process.exitCode=1});
