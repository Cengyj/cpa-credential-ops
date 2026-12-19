// Synthetic command admission and reconciliation. No write reaches even the local fixture.
const assert = require('node:assert/strict');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { createInterface } = require('node:readline');
const path = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');

const prefix = '/v0/management/plugins/credential-ops';
async function main() {
  const fixture = spawn(process.execPath, [path.join(__dirname, 'login_ui_fixture.cjs')], {stdio:['ignore','pipe','inherit']});
  const ended = once(fixture, 'exit');
  let browser;
  try {
    const [line] = await once(createInterface({input:fixture.stdout}), 'line');
    const info = JSON.parse(line);
    const {origin,hostname,port} = new URL(info.url);
    assert.equal(info.pid,fixture.pid);
    assert.equal(info.model_execution,'disabled');
    assert.equal(hostname,'127.0.0.1');
    assert(!['8317','8318'].includes(port));
    browser = await chromium.launch({executablePath:process.env.CHROME_PATH});
    for (const kind of ['legacy-frozen','legacy-unbound','acknowledged-reload','wrong-detail','navigation-while-hashing','version-appeared','contract-changed','digestless-receipt','generic404','empty202','conflict','upstream503','wrong-source','changed-identity','gone','acknowledged404']) {
      const context = await browser.newContext({locale:'zh-CN',timezoneId:'Asia/Shanghai',reducedMotion:'reduce'});
      const page = await context.newPage();
      page.setDefaultTimeout(6500);
      const errors = [], writes = [];
      let lookups = 0, allow = false, changed = false, fresh = 0;
      const contract = kind === 'contract-changed';
      const oldKey = kind === 'digestless-receipt' ? 'old-session-reference' : '';
      const legacy = kind.startsWith('legacy-');
      const acknowledged = kind === 'acknowledged-reload' || kind === 'acknowledged404' || kind === 'wrong-detail';
      let wrongDetail = false;
      const model = 'gpt-6.3-astra';
      const row = {auth_id:'synthetic-file',provider:'codex',object_type:'oauth',auth_index:'slot',identity_version:'original',
        models:[model],reasoning:{[model]:{levels:['high'],modes:['persistent']}},effective_available:true,runtime_status:'active'};
      page.on('pageerror', error => errors.push(error.message));
      await context.addInitScript(([key,prefix]) => window.top === window && localStorage.setItem('credential-ops:management-key:'+prefix,key),[info.management_key,prefix]);
      if(oldKey) await context.addInitScript(([prefix,id]) => window.top === window && sessionStorage.setItem('credential-ops:manual-receipt:'+prefix,id),[prefix,oldKey]);
      await context.route('**/*', async route => {
        const request = route.request(), url = new URL(request.url());
        assert.equal(url.origin,origin);
        if(!url.pathname.startsWith(prefix+'/')) return route.continue();
        const name = url.pathname.slice(prefix.length);
        assert.equal(request.headers().authorization,'Bearer '+info.management_key);
        if(name==='/targets') {
          if(url.searchParams.get('fresh')==='1')fresh++;
          const version = kind==='version-appeared' && fresh===0 ? '' : changed ? 'replaced' : row.identity_version;
          return route.fulfill({json:{items:[{...row,identity_version:version}],
            snapshot:'fixture',total:1,offset:0,limit:100,manual_binding_version:legacy || contract && fresh<2 ? undefined : 1,provider_directory_verified:true}});
        }
        if(name==='/runs' && request.method()==='POST') {
          const draft = request.postDataJSON();
          writes.push(draft);
          if((contract && writes.length===1) || kind==='version-appeared')return route.abort('connectionfailed');
          if(legacy) {
            assert(!Object.hasOwn(draft,'expected_identity_version'));
            return route.fulfill({status:202,json:{run_id:'legacy-'+writes.length}});
          }
          assert.equal(draft.expected_identity_version,'original');
          if(contract || oldKey)return route.fulfill({status:202,json:{run_id:'fresh-draft'}});
          if(acknowledged)return route.fulfill({status:202,json:{run_id:'known'}});
          if(kind==='empty202')return route.fulfill({status:202,json:{run_id:42}});
          if(kind==='upstream503')return route.fulfill({status:503,json:{error:{code:'invalid_request'}}});
          if(kind==='conflict')return route.fulfill({status:409,json:{error:{code:'conflict'}}});
          return route.fulfill({status:404,json:{error:'no route'}});
        }
        assert.equal(request.method(),'GET');
        if(name==='/runs/detail') {
          const key = url.searchParams.get('idempotency_key');
          if((contract || oldKey) && url.searchParams.get('id')==='fresh-draft') {
            return route.fulfill({json:{id:'fresh-draft',source:'manual_test',status:'completed',config:writes.at(-1),samples:[]}});
          }
          if(legacy) {
            const id = url.searchParams.get('id');
            const config = {...writes.at(-1),subject_auth_index:row.auth_index};
            if(kind==='legacy-frozen')config.identity_version=row.identity_version;
            return route.fulfill({json:{id,source:'manual_test',status:'completed',config,samples:[]}});
          }
          if(kind==='wrong-detail' && !key) {
            return route.fulfill({json:{id:'known',source:wrongDetail?'scheduled_probe':'manual_test',
              status:wrongDetail?'completed':'running',config:writes[0],samples:[]}});
          }
          if(key) {
            lookups++;
            if(oldKey) {
              assert.equal(key,oldKey);
              return route.fulfill({status:404,json:{code:'not_found',error:'not_found: submission receipt'}});
            }
            assert.equal(key,writes[0].idempotency_key);
            if(contract)return route.fulfill({status:404,json:{error:{code:'command_not_accepted'}}});
            if(kind==='gone')return route.fulfill({status:410,json:{error:{code:'gone'}}});
            if(allow) return route.fulfill({json:{id:'known',source:'manual_test',status:'completed',config:writes[0],samples:[]}});
            if(kind==='wrong-source')return route.fulfill({json:{id:'other',source:'scheduled_probe',status:'completed',config:writes[0]}});
            if(acknowledged)return route.fulfill({status:404,json:{error:{code:'command_not_accepted'}}});
          }
          return route.fulfill({status:404,json:{code:'not_found',error:'no route'}});
        }
        return route.continue();
      });
      try {
        await page.goto(origin+'/#manual');
        await page.selectOption('#target',row.auth_id);
        await page.selectOption('#reasoning','persistent');
        await page.waitForSelector('#run-submit:enabled');
        await page.clock.install();
        changed = kind==='changed-identity';
        const initialLookups = lookups;
        if(oldKey) {
          assert(initialLookups>0,'The old session reference must be checked on entry');
          assert.equal(writes.length,0);
          assert.equal(await page.locator('#run-submit-label').innerText(),'开始测试');
        }
        if(kind==='navigation-while-hashing') {
          await page.evaluate(()=>{
            const digest=crypto.subtle.digest.bind(crypto.subtle);
            crypto.subtle.digest=async (...args)=>{
              crypto.subtle.digest=digest;
              await new Promise(release=>window.resumeDigest=release);
              return digest(...args);
            };
          });
        }
        await page.locator('#run-submit').click();
        if(oldKey) {
          await page.waitForSelector('#run-submit:enabled');
          assert(lookups>initialLookups,'Explicit submission must recheck the digestless reference');
          assert.equal(writes.length,1);
          assert.equal(fresh,1);
          assert(writes[0].idempotency_key);
          assert.notEqual(writes[0].idempotency_key,oldKey);
          await page.waitForFunction(()=>document.querySelector('#run-frozen-data').textContent.includes('fresh-draft'));
          assert.equal(await page.evaluate(([prefix,id])=>localStorage.getItem('credential-ops:manual-commands:'+prefix+':pending:'+id),[prefix,oldKey]),'legacy');
        } else if(legacy) {
          await page.waitForSelector('#run-rerun:visible');
          await page.waitForSelector('#run-submit:enabled');
          assert.equal(writes.length,1);
          assert.equal(await page.isEnabled('#run-rerun'),kind==='legacy-frozen');
          if(kind==='legacy-frozen') {
            await page.click('#run-rerun');
            await page.waitForFunction(()=>document.querySelector('#run-frozen-data').textContent.includes('legacy-2'));
            assert.equal(writes.length,2);
            const [{idempotency_key:first,...initial},{idempotency_key:second,...repeat}] = writes;
            assert.notEqual(first,second);
            assert.deepEqual(repeat,initial);
          } else {
            assert.match(await page.locator('#run-rerun').getAttribute('title'),/身份已变化/);
            assert(await page.isEnabled('#run-export'));
          }
        } else if(kind==='wrong-detail') {
          await page.waitForFunction(()=>document.querySelector('#manual-config-summary').textContent.includes('测试中'));
          wrongDetail=true;
          await page.click('#refresh');
          await page.waitForSelector('#refresh:not([aria-busy=true])');
          assert.equal(writes.length,1);
          assert(await page.isDisabled('#run-submit'));
          assert.match(await page.locator('#manual-config-summary').innerText(),/正在核对上次提交/);
          assert.equal(lookups,1);
        } else if(kind==='acknowledged-reload') {
          await page.waitForFunction(()=>document.querySelector('#manual-config-summary').textContent.includes('已查'));
          const checks=lookups;
          await page.reload();
          await page.waitForFunction(()=>/已查|未查到上次任务/.test(document.querySelector('#manual-config-summary').textContent));
          assert(lookups>checks);
          assert.equal(await page.locator('#run-submit').getAttribute('type'),'button','A known run cannot be resubmitted after a reload');
          assert.match(await page.locator('#manual-config-summary').innerText(),/正在核对上次提交/);
          assert.equal(writes.length,1);
          const references = () => page.evaluate(()=>Object.entries(localStorage)
            .filter(([key])=>key.startsWith('credential-ops:manual-accepted:')).map(([,value])=>value));
          assert.deepEqual(await references(),['known']);
          allow=true;
          await page.clock.fastForward(3000);
          await page.waitForSelector('#run-submit[type=submit]');
          assert.deepEqual(await references(),[]);
          assert.equal(writes.length,1);
        } else if(kind==='navigation-while-hashing') {
          await page.waitForFunction(()=>!!window.resumeDigest);
          await page.locator('[data-page=login]').click();
          await page.waitForSelector('#page-login:visible');
          await page.locator('[data-page=manual]').click();
          await page.waitForSelector('#page-manual:visible');
          await page.evaluate(()=>window.resumeDigest());
          await page.waitForFunction(()=>!document.querySelector('#run-submit').disabled || document.querySelector('#manual-config-summary').textContent.includes('核对'));
          assert.equal(writes.length,0,'Returning to the workspace cannot continue a prior unsubmitted draft');
          assert.equal(fresh,0);
        } else if(contract) {
          await page.waitForSelector('#run-submit:enabled');
          assert.equal(writes.length,1);
          assert(!Object.hasOwn(writes[0], 'expected_identity_version'));
          await page.locator('#run-submit').click();
          await page.waitForSelector('#run-submit:enabled');
          assert.equal(fresh,2);
          assert.equal(writes.length,1,'Retries cannot change the wire arguments of an existing key');
          assert.match(await page.locator('#notice').innerText(),/绑定协议/);
          await page.click('#run-submit');
          await page.waitForSelector('#run-submit:enabled');
          assert.equal(writes.length,1,'A protocol change alone must not create a new operation');
          const previousFresh = fresh;
          await page.selectOption('#reasoning','high');
          await page.click('#run-submit');
          await page.waitForSelector('#run-submit:enabled');
          assert.equal(writes.length,2,'An explicitly changed draft may use the new protocol');
          assert.equal(fresh,previousFresh+1);
          assert(writes[1].idempotency_key);
          assert.notEqual(writes[1].idempotency_key,writes[0].idempotency_key);
          assert.equal(writes[1].parameters.reasoning_effort,'high');
          await page.waitForFunction(()=>document.querySelector('#run-frozen-data').textContent.includes('fresh-draft'));
        } else if(changed || kind==='version-appeared') {
          await page.waitForSelector('#target option:checked:disabled',{state:'attached'});
          assert.equal(writes.length,0);
          assert(await page.isDisabled('#run-submit'));
        } else if(kind==='gone') {
          await page.locator('#notice').filter({hasText:'已清理'}).waitFor();
          await page.waitForSelector('#run-submit:enabled');
          assert.equal(writes.length,1);
          assert.equal(lookups,1);
        } else {
          await page.waitForFunction(()=>document.querySelector('#manual-config-summary').innerText.includes('已查'));
          assert(await page.isDisabled('#run-submit'));
          await page.clock.fastForward(3000);
          await page.waitForSelector('#run-submit[type=button]:enabled');
          await page.fill('#prompt','A different draft must never inherit a receipt');
          await page.locator('#run-submit').press('Enter');
          await page.waitForSelector('#run-submit[type=button]:enabled');
          await page.locator('#run-form').evaluate(form=>form.requestSubmit());
          assert.equal(writes.length,1);
          assert(lookups>=3);
          allow=true;
          await page.locator('#run-submit').click();
          await page.waitForFunction(()=>document.querySelector('#run-frozen-data').textContent.includes('known'));
          assert.equal(await page.inputValue('#prompt'),'A different draft must never inherit a receipt');
          assert.equal(writes.length,1);
        }
        assert.deepEqual(errors,[]);
        console.log(kind, 'passed', writes.length, 'synthetic submissions', lookups, 'lookups');
      } finally { await context.close(); }
    }
  } finally { await browser?.close(); fixture.kill(); await ended; }
}
main().catch(error=>{console.error(error);process.exitCode=1;});
