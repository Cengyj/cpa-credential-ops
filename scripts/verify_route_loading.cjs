'use strict';
// Cold static requests are gated in a fresh context. No business writes are allowed.
const assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path');
const {spawn}=require('node:child_process'),{once}=require('node:events'),{createInterface}=require('node:readline');
const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'playwright');
const api='/v0/management/plugins/credential-ops';
const quality=['evaluation.js','view.js','manual-commands.js','subjects.js','rule-list.js','rule-reads.js','manual-state.js','run-state.js','directory-index.js'];
const gate=()=>{let release;const wait=new Promise(done=>release=done);return {wait,release}};
async function test(browser,info,mode) {
  const touch=mode==='touch';
  const origin=new URL(info.url).origin, context=await browser.newContext({
    viewport:touch?{width:390,height:844}:{width:1440,height:900},locale:'zh-CN',timezoneId:'Asia/Shanghai',reducedMotion:'reduce',hasTouch:touch
  });
  const files=[],reads=[],failures=[],errors=[],hold=gate();
  const fail=mode==='root-error'?'evaluation.js':mode==='child-error'?'subjects.js':mode==='style-error'?'accounts.css':'';
  await context.addInitScript(({key,api,origin,legacy})=>{
    if(location.origin!==origin)return;
    localStorage.setItem('credential-ops:management-key:'+api,key);
    if(legacy){
      const supports=DOMTokenList.prototype.supports;
      DOMTokenList.prototype.supports=function(name){return name==='modulepreload'?false:supports.call(this,name)};
    }
  },{key:info.management_key,api,origin,legacy:mode==='unsupported'});
  await context.route('**/*',async route=>{
    const req=route.request(),url=new URL(req.url()),file=url.pathname.split('/').at(-1);
    if(req.method()!=='GET'||url.origin!==origin){errors.push('unexpected request');return route.abort()}
    if(url.pathname.startsWith(api+'/')){
      if(req.headers().authorization!=='Bearer '+info.management_key){errors.push('missing authorization');return route.abort()}
      reads.push(url.pathname.slice(api.length));
    }else if(/\.(js|css)$/.test(file)){
      if(req.headers().authorization){errors.push('unexpected credential on public asset');return route.abort()}
      files.push(file);
      if(file===fail&&!failures.length){failures.push(file);return route.fulfill({status:503,contentType:'text/plain',body:'Temporary fixture error'})}
      if(mode==='superseded'&&file==='evaluation.js')await hold.wait;
    }
    return route.continue().catch(()=>{});
  });
  const page=await context.newPage();
  page.on('pageerror',()=>errors.push('uncaught page error'));page.setDefaultTimeout(6000);
  const button=name=>page.locator('button[data-page="'+name+'"]');
  const ready=async name=>{
    await page.waitForFunction(name=>{
      const $=id=>document.getElementById(id);
      if (!$('page-'+name).checkVisibility()||$('page-'+name).inert||!document.body.classList.contains('connected'))return false;
      return name==='login'?!$('account-search').disabled&&!!$('account-list').children.length:name==='manual'?
        !$('target').disabled&&$('target').options.length===5&&$('question').options.length>1:
        name==='operations'?!!document.querySelector('.quality-rule')&&$('rule-count').textContent==='3':true;
    },name);
  };
  const paint=()=>page.evaluate(()=>new Promise(done=>requestAnimationFrame(()=>requestAnimationFrame(done))));
  try{
    const entry=mode==='style-error'?'manual':mode==='deep-task'?'tasks':'login';
    await page.goto(origin+'/#'+entry);
    await ready(entry);await paint();
    if(mode==='deep-task'){
      assert.ok(!files.includes('view.js')&&!files.includes('login.js')&&!files.includes('directory-index.js'));
      await button('login').click();await ready('login');
    }else if(mode==='style-error'){
      await button('login').click();await page.locator('#notice.error').waitFor();
      assert.ok(await page.locator('#page-manual').isVisible());
      await button('login').click();await ready('login');
      assert.equal(await page.locator('link#account-styles').count(),1);
    }else{
      assert.deepEqual(files.filter(f=>quality.includes(f)),[],'cold accounts must not fetch quality modules');
      assert.ok(!reads.includes('/targets')&&!reads.includes('/rules')&&!reads.includes('/questions'));
      if(mode==='keyboard'){
        await button('manual').focus();await page.keyboard.press('Enter');
      }else if(touch)await button('manual').tap();
      else if(mode==='hash')await page.evaluate(()=>{location.hash='#manual'});
      else await button('manual').click();
      if(fail){
        await page.locator('#notice.error').waitFor();
        assert.ok(await page.locator('#page-login').isVisible());
        assert.ok(!reads.includes('/targets'));
        await button('manual').click();
      }
      if(mode==='superseded'){
        await button('operations').click();await button('login').click();
        hold.release();await page.waitForFunction(()=>performance.getEntriesByType('resource').some(r=>r.name.endsWith('/evaluation.js')&&r.responseEnd>0));
        await paint();await ready('login');
        assert.equal(new URL(page.url()).hash,'#login');
        assert.ok(!reads.some(n=>['/rules','/questions','/targets'].includes(n)),'discarded route started business reads');
        await button('manual').click();
      }
      await ready('manual');await paint();
      const expected=quality.concat(fail?[fail]:[]).sort();
      assert.deepEqual(files.filter(name=>quality.includes(name)).sort(),expected);
      assert.equal(reads.filter(n=>n==='/targets').length,1);
      await button('operations').click();await ready('operations');
      await button('login').click();await ready('login');
      await button('manual').click();await ready('manual');
      assert.deepEqual(files.filter(name=>quality.includes(name)).sort(),expected);
    }
    const links=await page.locator('link[rel=modulepreload],link[rel=stylesheet]').evaluateAll(xs=>xs.map(x=>x.href));
    assert.equal(links.length,new Set(links).size);
    assert.ok(links.every(link=>new URL(link).origin===origin));
    assert.deepEqual(errors,[]);
    return {mode,files,reads,failures,errors};
  }finally{hold.release();await context.close()}
}
(async()=>{
  const child=spawn(process.execPath,[path.resolve('scripts/login_ui_fixture.cjs')],{stdio:['ignore','pipe','inherit']});
  const stopped=once(child,'exit');let browser;
  try{
    const [line]=await once(createInterface({input:child.stdout}),'line'),info=JSON.parse(line),url=new URL(info.url);
    assert.equal(info.fixture,'synthetic-plugin-ui');assert.equal(info.pid,child.pid);
    assert.equal(info.model_execution,'disabled');assert.equal(url.hostname,'127.0.0.1');assert.equal(url.protocol,'http:');assert(!['8317','8318'].includes(url.port));
    browser=await chromium.launch({executablePath:process.env.CHROME_PATH,args:['--disable-background-networking']});
    const cases=[];
    for(const mode of ['keyboard','touch','hash','root-error','child-error','style-error','superseded','deep-task','unsupported']){
      cases.push(await test(browser,info,mode));console.log('PASS',mode);
    }
    if(process.env.UI_OUTPUT){
      fs.mkdirSync(process.env.UI_OUTPUT,{recursive:true});
      fs.writeFileSync(path.join(process.env.UI_OUTPUT,'routes.json'),JSON.stringify({browser:browser.version(),cases},null,2)+'\n');
    }
  }finally{await browser?.close();child.kill('SIGTERM');await stopped}
})().catch(e=>{console.error(e);process.exitCode=1});
