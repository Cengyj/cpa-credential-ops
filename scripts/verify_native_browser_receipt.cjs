// The controller starts a new offline host and exposes its real UI/API over loopback.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');

async function main() {
  const [origin, checkpoint] = process.argv.slice(2);
  const url = new URL(origin);
  assert.equal(url.hostname, '127.0.0.1');
  assert(!['8317','8318',''].includes(url.port));
  const key = fs.readFileSync(0, 'utf8').trim();
  const browser = await chromium.launch({executablePath:process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'});
  try {
    const context = await browser.newContext({viewport:{width:1280,height:800},reducedMotion:'reduce'});
    context.setDefaultTimeout(15000);
    const base = origin+'/v0/resource/plugins/credential-ops/index.html';
    let page = await context.newPage();
    await page.goto(base+'#manual');
    await page.waitForFunction(() => document.querySelector('#connection-build')?.textContent.startsWith('UI '));
    await page.click('#connection-open');
    await page.fill('#management-key',key);
    await page.click('#connection-submit');
    await page.locator('body.connected').waitFor();
    await page.selectOption('#target','offline.json');
    await page.selectOption('#models','kimi-k2.5');
    await page.selectOption('#question','logic-candy');
    await page.fill('#samples','1');
    const dropped=page.waitForEvent('requestfailed',{predicate:req=>req.method()==='POST' && new URL(req.url()).pathname.endsWith('/runs')});
    await page.click('#run-submit');
    await dropped;
    const id=fs.readFileSync(path.join(checkpoint,'accepted'),'utf8');
    assert(/^[a-f0-9]+$/.test(id));
    await page.close();
    const blockedUntil=Date.now()+10000;
    while(!fs.existsSync(path.join(checkpoint,'calls')) && Date.now()<blockedUntil)
      await new Promise(done=>setTimeout(done,40));
    assert(fs.existsSync(path.join(checkpoint,'calls')),'fake upstream must be waiting at its checkpoint');
    const clearBeforeCompletion=await context.request.delete(origin+'/v0/management/plugins/credential-ops/runs/history',{
      headers:{Authorization:'Bearer '+key}
    });
    assert.equal(clearBeforeCompletion.status(),200);
    const protectedRun=await clearBeforeCompletion.json();
    assert.equal(protectedRun.kept,1);
    assert.equal(protectedRun.deleted,0);
    fs.writeFileSync(path.join(checkpoint,'release'),'1');
    page=await context.newPage();
    await page.goto(base+'#manual');
    await page.locator('body.connected').waitFor();
    await page.locator('[data-page=manual]').click();
    await page.click('[data-manual-view=history]');
    const row=page.locator('tr[data-history-id="'+id+'"]');
    await row.waitFor();
    await row.locator('button').first().click();
    await page.waitForFunction(expected=>document.querySelector('#run-frozen-data')?.textContent.includes(expected),id);
    await page.click('[data-page=operations]');
    const request = async (route,method='GET',body) => {
      const response=await context.request.fetch(origin+'/v0/management/plugins/credential-ops'+route,{
        method,headers:{Authorization:'Bearer '+key},data:body
      });
      assert(response.ok(), method+' '+route+' returned '+response.status());
      return response.json();
    };
    const rule=await request('/rules','POST',{idempotency_key:'edit-while-running-create',
      name:'Edit checkpoint',enabled:true,action:'observe_only',activation:'keep',object_types:['oauth'],
      target_scope:'all_enabled',models:['kimi-k2.5'],question_id:'logic-candy',samples:1,parameters:{reasoning_effort:'high'}});
    await page.click('#refresh');
    await page.click('[data-rule-edit="'+rule.id+'"]');
    await page.fill('#rule-name','Rename from original draft');
    await request('/rules/run','POST',{id:rule.id,revision:rule.revision,idempotency_key:'edit-while-running-dispatch'});
    const awaitRule=async predicate=>{
      const deadline=Date.now()+15000;
      while(Date.now()<deadline){
        const found=(await request('/rules')).items.find(r=>r.id===rule.id);
        if(found&&predicate(found))return found;
        await new Promise(done=>setTimeout(done,125));
      }
      throw Error('Rule did not reach the expected checkpoint');
    };
    const finished=await awaitRule(r=>r.last_run && r.last_scope_batch);
    assert.equal(await page.inputValue('#rule-name'),'Rename from original draft');
    await page.click('#rule-form button[type=submit]');
    await page.locator('#rule-dialog').waitFor({state:'hidden'});
    const saved=await awaitRule(r=>r.name==='Rename from original draft');
    assert(saved.revision>rule.revision);
    assert.equal(saved.last_run,finished.last_run);
    assert.equal(saved.last_scope_batch,finished.last_scope_batch);
    const latest=await request('/runs/detail?id='+encodeURIComponent(saved.last_run));
    assert.equal(latest.status,'completed');
    assert.equal(latest.config.rule_revision,rule.revision);
    assert.equal(latest.samples[0].execution_status,'completed');
    await request('/rules','DELETE',{id:rule.id,revision:saved.revision,idempotency_key:'edit-while-running-delete'});
    const until=Date.now()+15000;
    while(Date.now()<until && (await request('/rules')).items.length)await new Promise(done=>setTimeout(done,125));
    assert.equal((await request('/rules')).items.length,0);
    await context.close();
    console.log(JSON.stringify({browser:browser.version(),real_packaged_frontend:true,
      dropped_admission_response:true,browser_tab_closed_before_upstream_release:true,
      run_id_from_browser:id,returned_to_original_detail:true,history_clear_while_model_waited:protectedRun,
      rule_editor_kept_background_result:{original_revision:rule.revision,saved_revision:saved.revision,
        last_run_preserved:true,scope_batch_preserved:true,completed_sample:1,cleaned_rules:1}}));
  } finally {await browser.close();}
}
main().catch(error=>{console.error(error);process.exitCode=1;});
