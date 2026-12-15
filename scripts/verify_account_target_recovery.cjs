// Reproduce the open editor recovery issue with a fresh, offline browser context.
'use strict';
const {spawn}=require('node:child_process');
const {createInterface}=require('node:readline');
const {once}=require('node:events');
const path=require('node:path');
const fs=require('node:fs');
const assert=require('node:assert/strict');
const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'playwright');
const api='/v0/management/plugins/credential-ops';
const el='#account-login-target';
const wait=ms=>new Promise(resolve=>setTimeout(resolve,ms));
const trials=Number(process.env.REPS||1);
const out=process.env.UI_OUTPUT;
const baseline=process.env.OBSERVE_ORIGINAL==='1';
const items=[0,1,2].map(i=>({auth_id:'fixture-slot-'+i,can_update:i!==2}));
const more='[data-account-row="fixture-new"] [data-account-action=more]';
const check=async page=>page.locator(el).evaluate(field=>({
  open:document.querySelector('#account-editor-dialog').open,
  options:Array.from(field.options,o=>o.value),selected:field.value,disabled:field.disabled,
  blocked:document.querySelector('#account-login-start').disabled
}));
async function show(page){
  await page.locator(more).click();
  await page.locator('[data-account-menu-action=edit]').click();
  await page.waitForFunction(()=>document.querySelector('#account-editor-dialog').open&&document.querySelector('#account-editor-note').textContent.includes('尚未绑定'));
  await page.locator('#account-login-options > summary').click();
  await page.locator(el).waitFor({state:'visible'});
}
async function sample(browser,info,index){
  const origin=new URL(info.url).origin;
  const context=await browser.newContext({viewport:{width:1440,height:900},locale:'zh-CN',timezoneId:'Asia/Shanghai',reducedMotion:'reduce'});
  let release;
  const hold=new Promise(resolve=>{release=resolve});
  const events=[],errors=[];
  await context.addInitScript(({key,api,origin})=>{
    if(location.origin===origin)localStorage.setItem('credential-ops:management-key:'+api,key);
  },{key:info.management_key,api,origin});
  await context.route('**/*',async route=>{
    const r=route.request(),u=new URL(r.url());
    if(u.origin!==origin||r.method()!=='GET'){errors.push('unexpected traffic');return route.abort()}
    if(u.pathname.startsWith(api+'/')&&r.headers().authorization!=='Bearer '+info.management_key){errors.push('missing authorization');return route.abort()}
    if(u.pathname===api+'/login/targets'){
      events.push(events.length===0?503:200);
      if(events.length===1)return route.fulfill({status:503,json:{error:'cpa_credential_unavailable',source:'sdk',retryable:true}});
      await hold;
      return route.fulfill({json:{items}});
    }
    return route.continue();
  });
  const page=await context.newPage();
  try{
    page.setDefaultTimeout(12000);
    page.on('pageerror',()=>errors.push('page error'));
    const unavailable=page.waitForResponse(r=>r.url().endsWith('/login/targets')&&r.status()===503);
    await page.goto(origin+'/#login');
    await page.waitForFunction(s=>document.querySelector(s)?.disabled===false,more);
    const before=events.length;
    await show(page);
    const name=page.locator('#account-label');
    await name.fill('测试草稿');
    await name.evaluate(node=>node.setSelectionRange(1,3));
    const capture=async label=>{
      if(out&&index===0){
        await page.locator('#account-editor-dialog').screenshot({path:path.join(out,label+'.png'),animations:'disabled',caret:'hide'});
      }
    };
    await unavailable;
    if(!baseline)await page.locator('#account-login-note').filter({hasText:'暂时无法核实'}).waitFor();
    assert.equal(events[0],503);
    const initial=await check(page);
    await capture('failed');
    const response=page.waitForResponse(r=>r.url().endsWith('/login/targets')&&r.status()===200);
    release();
    await response;
    await page.evaluate(()=>new Promise(done=>requestAnimationFrame(()=>requestAnimationFrame(done))));
    await wait(40);
    const settled=await check(page);
    await capture('settled');
    assert.deepEqual(await name.evaluate(node=>[node.value,document.activeElement===node,node.selectionStart,node.selectionEnd]),['测试草稿',true,1,3]);
    assert(settled.open);
    assert.equal(settled.selected,'');
    assert.deepEqual(settled.options,baseline?['']:['','fixture-slot-0','fixture-slot-1'],'successful recovery must populate the same editor');
    assert.deepEqual(events,[503,200]);
    if(!baseline)assert.equal(before,0,'the unopened directory must not be prefetched');
    await page.locator('#account-editor-close').click();
    await show(page);
    await page.waitForFunction(s=>document.querySelector(s).options.length===3,el);
    const reopened=await check(page);
    assert.deepEqual(reopened.options,['','fixture-slot-0','fixture-slot-1']);
    assert.equal(reopened.selected,'');
    assert.deepEqual(errors,[]);
    return {index,before,initial,settled,reopened,statuses:events.slice(),writes:0,errors};
  }finally{release();await context.close()}
}
(async()=>{
  const fixture=spawn(process.execPath,[path.resolve('scripts/login_ui_fixture.cjs')],{stdio:['ignore','pipe','inherit']});
  const stopped=once(fixture,'exit');
  let browser;
  try{
    const [line]=await once(createInterface({input:fixture.stdout}),'line'),info=JSON.parse(line),u=new URL(info.url);
    assert.equal(info.pid,fixture.pid);assert.equal(info.fixture,'synthetic-plugin-ui');assert.equal(info.model_execution,'disabled');
    assert.equal(u.hostname,'127.0.0.1');assert.equal(u.protocol,'http:');assert(!['8317','8318'].includes(u.port));
    browser=await chromium.launch({executablePath:process.env.CHROME_PATH,args:['--disable-background-networking']});
    const results=[];
    if(out)fs.mkdirSync(out,{recursive:true});
    for(let i=0;i<trials;i++)results.push(await sample(browser,info,i));
    if(out)fs.writeFileSync(path.join(out,'results.json'),JSON.stringify({browser:browser.version(),baseline,results},null,2)+'\n',{flag:'wx'});
    console.log('Account editor recovery',results.length,'verified',baseline?'(frozen behavior)':'(restored in place)');
  }finally{await browser?.close();fixture.kill('SIGTERM');await stopped}
})().catch(error=>{console.error(error);process.exitCode=1});
