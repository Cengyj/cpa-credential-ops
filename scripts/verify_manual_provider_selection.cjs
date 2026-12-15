// Exercise manual provider selection with synthetic identities and no CPA or model calls.
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const { createHash } = require('node:crypto');
const { once } = require('node:events');
const { spawn } = require('node:child_process');
const { createInterface } = require('node:readline');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');

const shared = 'shared-model';
const account = { auth_id: 'fixture-file', auth_index: 'credential-index', provider: 'codex', object_type: 'oauth', email: 'research@example.test',
  runtime_status: 'active', effective_available: true, models: [shared, 'regular-only'] };
const reindexedAccount = { ...account, auth_index: 'replacement-credential-index' };
function provider(id, index, executor, name, models) {
  return { auth_id: id, auth_index: index, provider: executor, provider_name: name, models, is_provider: true,
    object_type: 'provider', provider_family: 'codex',
    type: 'config_api_key', runtime_status: 'registered', effective_available: true, manual_disabled: false, quality_paused: false };
}
const northOne = provider('codex:apikey:000000000001', 'north-01', 'codex', '北辰云', [shared, 'north-first']);
const northTwo = provider('codex:apikey:000000000002', 'north-02', 'codex', '北辰云', ['north-second', shared]);
const west = provider('codex:apikey:000000000003', 'west-03', 'codex', '西岭云', [shared, 'west-only']);
const claudeAccount = { ...account, auth_id: 'claude-file', auth_index: 'claude-index', provider: 'claude' };
const unsupported = [
  claudeAccount,
  { ...account, auth_id: 'gemini-file', auth_index: 'gemini-index', provider: 'gemini', email: 'codex@example.test' },
  { ...account, auth_id: 'openai-file', auth_index: 'openai-index', provider: 'openai', manual_disabled: true, manual_probe_available: true },
  { ...northOne, auth_id: 'openai-compatibility:codex:000000000010', auth_index: 'compat-codex', provider: 'openai-compatible-codex', provider_family: 'openai-compatibility', provider_name: 'Codex' },
  { ...northOne, auth_id: 'openai-compatibility:codex:000000000004', auth_index: 'compat', provider_family: 'openai-compatibility', provider_name: 'Codex' },
  { ...northOne, auth_id: 'openai-compatibility:codex:000000000011', auth_index: 'contradictory-family', provider_name: 'Codex' },
  { ...northTwo, auth_id: 'claude:apikey:000000000005', auth_index: 'claude', provider_family: 'claude', provider: 'claude' },
  { ...west, auth_id: 'codex:apikey:000000000006', auth_index: 'ambiguous', object_type: 'unknown', reasons: ['identity_conflict'] },
  { ...west, auth_id: 'codex:apikey:000000000009', auth_index: 'no-family', provider_family: undefined, provider_name: 'Codex' },
  { ...account, auth_id: 'unverified-file', auth_index: 'unspecified', object_type: 'unknown' },
  { ...account, auth_id: 'claude:apikey:000000000012', auth_index: 'provider-id-file' },
];
const question = { id: 'logic-candy', title: '糖果逻辑题', kind: 'logic', prompt: '共有多少颗糖？', answer: '21' };
const pelican = { id: 'visual-pelican-html', title: '鹈鹕骑自行车（HTML）', kind: 'visual', prompt: 'Draw a pelican.', manual_output_tokens: 4096 };
const out = process.env.UI_OUTPUT;
const assets = require('../plugin/ui/public_assets.json');

async function test() {
  const fixture = spawn(process.execPath,[path.join(__dirname,'login_ui_fixture.cjs')],{stdio:['ignore','pipe','inherit']});
  const ended = once(fixture,'exit');
  let browser;
  try {
    const [line] = await Promise.race([once(createInterface({input:fixture.stdout}),'line'),ended.then(()=>{throw Error('Fixture unavailable');})]);
    const info = JSON.parse(line), url = new URL(info.embedded_url);
    assert.equal(info.pid,fixture.pid); assert.equal(url.hostname,'127.0.0.1'); assert.notEqual(url.port,'8317');
    browser = await chromium.launch({executablePath:process.env.CHROME_PATH||'/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',headless:true});
    const context = await browser.newContext({viewport:{width:1440,height:900},timezoneId:'Asia/Shanghai',reducedMotion:'reduce'});
    const page = await context.newPage();
    page.setDefaultTimeout(6000);
    let statusWaiting = true;
    let targets = [northOne,account,west,northTwo,...unsupported], settingsFail = false, targetReads = 0;
    const runs = [], receipts = [], posted = [], captures = [], errors = [], unexpected = [], hashes = [];
    const finish = run => {
      run.status = 'completed';
      run.samples = [{model:run.config.models[0],index:0,execution_status:'completed',quality_verdict:'unknown',output:'21',answer_match:'correct'}];
    };
    page.on('pageerror',e=>errors.push(e.message));
    page.on('response',r=>{
      const u = new URL(r.url()), name = path.basename(u.pathname);
      if(u.origin===url.origin && assets.includes(name)) hashes.push(r.body().then(buf=>[name,createHash('sha256').update(buf).digest('hex')]));
    });
    const prefix = '/v0/management/plugins/credential-ops';
    await context.route('**/*',async route=>{
      const r = route.request(), u = new URL(r.url()), api = u.pathname.slice(prefix.length);
      if(u.origin!==url.origin || r.method()!=='GET' && !(api==='/runs' && r.method()==='POST')){
        unexpected.push(r.method()+' '+u.pathname);return route.abort();
      }
      if(!u.pathname.startsWith(prefix+'/')) return route.continue();
      assert.equal(r.headers().authorization,'Bearer '+info.management_key);
      if(api==='/connection' && statusWaiting) return route.fulfill({json:{state:'waiting', revision:3, configured:true, can_migrate:false}});
      if(api==='/questions') return route.fulfill({json:{items:[question,pelican]}});
      if(api==='/targets'){targetReads++;return route.fulfill({json:{items:targets,offset:0,total:targets.length}});}
      if(api==='/settings'){
        if(settingsFail)return route.fulfill({status:503,json:{error:{message:'模拟设置读取失败'}}});
        return route.fulfill({json:{include_provider_targets:false,capabilities:{mode:'official_observation',management_session:true}}});
      }
      if(api==='/runs' && r.method()==='POST'){
        const config = r.postDataJSON(), target = targets.find(t=>t.auth_id===config.auth_id);
        posted.push(config);
        if (target?.is_provider && statusWaiting) {
          assert.equal(posted.filter(p => p.expected_object_type === 'provider').length, 1);
          statusWaiting = false;
        }
        const frozen = { ...config, question: config.question_id === pelican.id ? pelican : question, provider_name: target?.provider_name, subject_auth_index: target?.is_provider ? target.auth_index : undefined };
        if (target?.manual_disabled && target.manual_probe_available) frozen.managed_probe = { disabled: true };
        if (!runs.length && target?.is_provider) {
          // Earlier releases saved only the provider name and subject index for reruns.
          delete frozen.expected_object_type;
          delete frozen.expected_auth_index;
        }
        const run = {id:'synthetic-iq-'+posted.length,source:'manual_test',status:'running',created_at:'2026-11-21T03:00:00Z',
          credential_email:target?.email,config:frozen,samples:[]};
        runs.unshift(run);
        return route.fulfill({status:202,json:{run_id:run.id}});
      }
      if(api==='/runs/detail'){
        const key = u.searchParams.get('idempotency_key');
        if(key) receipts.push(key);
        const run = runs.find(e=>key?e.config.idempotency_key===key:e.id===u.searchParams.get('id'));
        return run?route.fulfill({json:run}):route.fulfill({status:404,json:{error:{code:'not_found'}}});
      }
      if(api==='/runs' && u.searchParams.get('source')==='manual_test'){
        return route.fulfill({json:{total:runs.length,offset:0,items:runs.map(row=>({...row,samples:row.samples.map(({model,index,execution_status,quality_verdict,answer_match})=>({model,index,execution_status,quality_verdict,answer_match}))}))}});
      }
      return route.continue();
    });
    url.searchParams.set('page','manual');url.searchParams.set('theme','light');url.searchParams.set('demo','1');
    await page.goto(url.href);
    const ui = page.frameLocator('#fixture-plugin'), el = selector=>ui.locator(selector);
    const frame = ()=>page.frames().find(f=>f.url().includes('/index.html'));
    const wait = (fn,arg)=>frame().waitForFunction(fn,arg,{timeout:6000});
    const choices = selector=>el(selector+' option').evaluateAll(opts=>opts.filter(o=>o.value&&!o.disabled).map(o=>o.value));
    const select = target => el('#target').selectOption(target.auth_id);
    const ready = ()=>el('#run-submit:enabled').waitFor();
    const sameRequest = (body,target,model,questionID)=>{
      assert.equal(body.auth_id,target.auth_id);assert.equal(body.provider,target.provider);
      assert.equal(body.expected_object_type,target.is_provider ? 'provider' : 'oauth');
      assert.equal(body.expected_auth_index,target.auth_index);
      assert.deepEqual(body.models,[model]);assert.equal(body.question_id,questionID);
      assert.equal(body.judge.mode,'manual');assert(body.idempotency_key);
      for(const field of ['include_provider_targets','upstream_error_actions','managed_probe','provider_observation','subject_auth_index','rule_id'])
        assert(!Object.hasOwn(body,field),'manual submission included a rule or evidence field '+field);
    };
    const submit = async (target,model,selector='#run-submit',questionID=question.id)=>{
      const before=posted.length;
      const request=page.waitForRequest(r=>r.method()==='POST'&&new URL(r.url()).pathname===prefix+'/runs');
      await el(selector).click();
      sameRequest((await request).postDataJSON(),target,model,questionID);
      await el('#run-submit[aria-busy=true]').waitFor({state:'attached'});
      assert.equal(posted.length,before+1);
      return runs[0];
    };
    const refresh = async ()=>{
      const prev=targetReads;
      await el('#refresh').click();
      await el('#refresh:not([aria-busy=true])').waitFor({state:'attached'});
      assert(targetReads>prev,'refresh must read the current directory');
    };
    const snap = async (theme,width)=>{
      await page.locator('#fixture-theme').selectOption(theme);
      await wait(t=>document.documentElement.dataset.themeSource==='host' && document.documentElement.dataset.theme===t,theme);
      const dims = await el('#manual-setup').evaluate(n=>{
        const bounds=n.getBoundingClientRect();
        const overflow=['#target','#models','#reasoning'].filter(s=>{
          const control=n.querySelector(s);if(!control?.checkVisibility())return false;
          const rect=control.getBoundingClientRect();return rect.left<bounds.left-1 || rect.right>bounds.right+1;
        });
        return {width:n.clientWidth,scrollWidth:n.scrollWidth,root:document.documentElement.clientWidth,scrollRoot:document.documentElement.scrollWidth,overflow};
      });
      assert(dims.scrollWidth<=dims.width+1 && dims.scrollRoot<=dims.root+1,JSON.stringify(dims));
      assert.deepEqual(dims.overflow,[]);
      assert(await el('#target').isVisible());assert(await el('#models').isVisible());
      assert.equal(await el('#manual-provider,#manual-kind-provider,#manual-kind-credential').count(),0);
      assert(await el('#reasoning').isVisible());assert(await el('#reasoning').isEnabled());
      assert.equal(await el('#reasoning option[value="high"]').count(),1);
      if(out)await el('#manual-setup').screenshot({path:path.join(out,theme+'-'+width+'-manual-provider.png'),animations:'disabled'});
      captures.push({theme,width,...dims});
    };
    if(out)await fs.mkdir(out,{recursive:true});
    await el('body.connected').waitFor();await el('[data-page=manual]').click();
    await el('#target:enabled').waitFor();
    assert.deepEqual(await el('#target optgroup').evaluateAll(nodes => nodes.map(node => node.label)), ['Codex OAuth 账户', 'Codex AI 供应商 · 单条路由']);
    assert.deepEqual((await choices('#target')).sort(), [account.auth_id,northOne.auth_id,northTwo.auth_id,west.auth_id].sort());
    assert.equal(await el('#target option[value="fixture-file"]').textContent(), account.email);
    // A closed editor deliberately has no populated catalog. Exercise the visible path.
    const closedChoices = await choices('#rule-target');
    if (!closedChoices.length) {
      await el('[data-page=operations]').click();
      await el('#rule-new:enabled').click();
      await el('#rule-scope-single').check();
      await el('#rule-target:enabled').waitFor();
    }
    assert((await choices('#rule-target')).includes(claudeAccount.auth_id), 'Operations keeps non-Codex accounts');
    if (!closedChoices.length) {
      await el('#rule-scope-all').check();
      await page.keyboard.press('Escape');
      await el('#rule-dialog').waitFor({state:'hidden'});
      await el('[data-page=manual]').click();
      await el('#target:enabled').waitFor();
    }
    const mixedTargets = targets;
    targets = unsupported; await refresh();
    assert.equal(await el('#target option').count(), 1);
    assert.equal(await el('#target optgroup').count(), 0);
    assert.match(await el('#target option:checked').textContent(), /暂无 Codex/);
    assert(await el('#target').isDisabled()); assert(await el('#run-submit').isDisabled());
    targets = mixedTargets; await refresh();
    assert.match(await el('#manual-config-summary').textContent(), /请选择测试对象/);
    await el('#target').selectOption(account.auth_id);await el('#models').selectOption('regular-only');await el('#question').selectOption(question.id);await ready();
    const fewer = el('#run-form [data-sample-step="-1"]'), more = el('#run-form [data-sample-step="1"]');
    const ruleCount = await el('#rule-samples').inputValue();
    assert(await fewer.isDisabled());
    await more.click(); assert.equal(await el('#samples').inputValue(), '2');
    assert.equal(await el('#manual-config-summary').textContent(), '2 份回答');
    assert.equal(await el('#rule-samples').inputValue(), ruleCount);
    await fewer.click(); assert(await fewer.isDisabled());
    await el('#prompt').fill('临时题面');
    await el('#restore-prompt').click();
    assert.equal(await el('#prompt').inputValue(), question.prompt);
    assert(await el('#restore-prompt').isHidden());
    assert.equal(posted.length, 0);
    const replaceAccount = current => { targets = targets.map(target => target.auth_id === account.auth_id ? current : target); };
    replaceAccount(reindexedAccount);
    await refresh();
    assert(await el('#run-submit').isDisabled(), 'A refreshed OAuth index must not replace the index selected by the user');
    assert.match(await el('#target option:checked').textContent(), /原绑定待核实/);
    assert.equal(posted.length, 0);
    replaceAccount(account);
    await refresh(); await ready();
    assert.equal(await el('#models').inputValue(), 'regular-only');
    await el('[data-page=operations]').click();assert.equal(await el('#ops-include-providers').count(),0);await el('[data-page=manual]').click();
    await el('#target').selectOption('');assert(await el('#run-submit').isDisabled());
    await el('#target').selectOption(northTwo.auth_id);
    assert.deepEqual((await choices('#models')).sort(),[...northTwo.models].sort());
    await el('#models').selectOption(shared);await ready();
    const first=await submit(northTwo,shared);
    // Changing the form during a running test prepares the next request independently of the frozen run.
    await select(west);assert.equal(await el('#target').inputValue(),west.auth_id);
    await el('#models').selectOption(shared);assert(await el('#run-submit').isDisabled());assert.equal(posted.length,1);
    const originalReceipt=first.config.idempotency_key;
    await page.reload();await el('body.connected').waitFor();await el('[data-page=manual]').click();
    await el('#run-submit[aria-busy=true]').waitFor({state:'attached'});
    await wait(()=>document.querySelector('#manual-config-summary').textContent.includes('测试中'));
    assert(receipts.includes(originalReceipt),'reload must reconcile the original idempotency key');
    assert.equal(posted.length,1);
    await select(west);await el('#models').selectOption(shared);
    finish(first);await ready();
    // A history rerun must retain its binding across the submit-time directory read.
    targets = [northOne, account, { ...northTwo, auth_index: 'replacement-index' }, west];
    const checkedBinding = page.waitForResponse(response => new URL(response.url()).pathname === prefix + '/targets');
    await el('#run-rerun').click(); await (await checkedBinding).finished();
    await wait(() => document.querySelector('#run-submit').getAttribute('aria-busy') === 'false' && document.querySelector('#run-rerun').disabled);
    assert.equal(posted.length, 1, 'A late index replacement must not rerun a historical request on the new route');
    assert(await el('#run-rerun').isDisabled());
    targets = [northOne, account, northTwo, west]; await refresh(); await ready();
    const rerun=await submit(northTwo,shared,'#run-rerun');
    assert.notEqual(rerun.config.idempotency_key,originalReceipt);
    finish(rerun);await ready();
    const second=await submit(west,shared);finish(second);await ready();
    await el('#target').selectOption(account.auth_id);await el('#models').selectOption('regular-only');
    // The directory can change after selection but before the final submit-time read.
    replaceAccount(reindexedAccount);
    const oauthCheck = page.waitForResponse(response => new URL(response.url()).pathname === prefix + '/targets');
    await el('#run-submit').click();
    await (await oauthCheck).finished();
    await wait(() => document.querySelector('#run-submit').getAttribute('aria-busy') === 'false' &&
      document.querySelector('#target option:checked')?.disabled);
    assert.equal(posted.length, 3, 'A late OAuth index replacement must not submit the old selection');
    assert(await el('#run-submit').isDisabled());
    await select(reindexedAccount); await ready();
    assert.equal(await el('#models').inputValue(), shared, 'The replacement index starts with its own model selection');
    await el('#models').selectOption('regular-only');
    const third=await submit(reindexedAccount,'regular-only');finish(third);await ready();
    const swappedBindings = [
      account,
      provider(account.auth_id, reindexedAccount.auth_index, account.provider, '另一个供应商', account.models),
    ];
    for (const current of swappedBindings) {
      replaceAccount({ ...current, manual_disabled: true, runtime_status: 'disabled', effective_available: false });
      await refresh();
      assert(await el('#run-rerun').isDisabled(), 'A disabled replacement must not make a historical OAuth binding retryable');
      assert.match(await el('#target option:checked').textContent(), /原绑定待核实/);
    }
    replaceAccount({ ...reindexedAccount, manual_disabled: true, runtime_status: 'disabled', effective_available: false });
    await refresh();
    assert(await el('#run-rerun').isEnabled(), 'The same disabled binding may refresh its current state');
    const disabledCheck = page.waitForResponse(response => new URL(response.url()).pathname === prefix + '/targets');
    await el('#run-rerun').click();
    await (await disabledCheck).finished();
    await wait(() => document.querySelector('#run-submit').getAttribute('aria-busy') === 'false');
    assert.equal(posted.length, 4, 'Refreshing a still-disabled OAuth binding must not submit another run');
    replaceAccount(account); await refresh();
    await select(northTwo);await el('#models').selectOption(shared);
    await select(account);assert.equal(await el('#models').inputValue(),'regular-only');
    await select(northTwo);assert.equal(await el('#models').inputValue(),shared);
    // A failed operations settings read must have no effect on manual supplier admission.
    settingsFail=true;targets=[west,northTwo,account,northOne];await refresh();await ready();
    assert.equal(await el('#target').inputValue(),northTwo.auth_id);assert.equal(await el('#models').inputValue(),shared);
    targets=targets.filter(t=>t.auth_id!==northTwo.auth_id);await refresh();
    assert(await el('#run-submit').isDisabled());assert.notEqual(await el('#target').inputValue(),northOne.auth_id);
    await el('[data-manual-view=history]').click();
    const historical=el('#history-list [data-run="'+first.id+'"]');
    await historical.waitFor();assert((await historical.innerText()).includes(northTwo.provider_name));assert((await historical.innerText()).includes(northTwo.auth_index));
    await historical.click();
    const origin=el('#run-meta .answer-run-supplier');
    await origin.waitFor();assert((await origin.innerText()).includes(northTwo.provider_name));assert((await origin.innerText()).includes(northTwo.auth_index));
    assert(await el('#run-rerun').isDisabled());
    targets=[northOne,account,{...northTwo,auth_index:'replacement-index'},west];await refresh();
    assert(await el('#run-rerun').isDisabled());assert((await origin.innerText()).includes(northTwo.auth_index));
    targets=[northOne,account,{...northTwo,models:['north-second']},west];await refresh();
    assert(await el('#run-submit').isDisabled());assert.notEqual(await el('#models').inputValue(),'north-second');
    const priorPause = { ...northTwo, credential_handling: 'disabled',
      error_policy_block: { code: 'error_policy_disabled', reason: 'CPA 注册目录缺少所选模型', model: 'former-model' } };
    const showPolicyRoute = async current => {
      targets = [northOne, account, current, west];
      await refresh();
    };
    await showPolicyRoute({ ...priorPause, manual_disabled: true, runtime_status: 'disabled', effective_available: false });
    await ready();
    await el('#run-submit').click();
    await ready();
    assert.equal(posted.length, 4, 'Submitting a currently disabled route only refreshes state');
    targets = [northOne, account, priorPause, west];
    const beforeReadmission = targetReads;
    const recovered = await submit(priorPause, shared);
    assert(targetReads > beforeReadmission, 'The submit itself must read CPA after external enablement');
    assert.equal(await el('#target-summary').textContent(), '通过 Codex 供应商的 Responses 接口测试');
    finish(recovered);
    await ready();
    await showPolicyRoute({ ...priorPause, runtime_status: 'active' });
    await ready();
    const unavailableRoutes = [
      [{ runtime_status: 'disabled', manual_disabled: true, effective_available: false }, /供应商路由已在 CPA 停用/],
      [{ provider_probe_reason: '无法核实 Codex 配置映射' }, /无法核实 Codex 配置映射/],
      [{ runtime_status:'disabled', manual_disabled:true, effective_available:false, provider_probe_reason:'无法核实 Codex 配置映射' }, /无法核实 Codex 配置映射/],
      [{ effective_available: false }, /配置路由尚未确认/],
      [{ runtime_status: 'active', effective_available: false, reasons: ['native_cooldown'] }, /正在 CPA 冷却/],
      [{ runtime_status: 'error', effective_available: false, reasons: ['native_unavailable'] }, /CPA 标记为不可用/],
      [{ runtime_status: 'unknown', effective_available: false, reasons: ['provider_route_unverified'] }, /原选供应商或密钥索引已离开当前目录/],
      [{ auth_index: '' }, /原选供应商或密钥索引已离开当前目录/],
      [{ effective_available: false, reasons: ['identity_conflict'] }, /原选供应商或密钥索引已离开当前目录/],
      [{ models: [], reasons: ['provider_models_unavailable'] }, /暂无已注册模型/],
      [{ models: ['north-second'] }, /没有所选模型 shared-model/],
      [{ retained_pause: true }, /质量暂停/],
    ];
    for (const [patch, message] of unavailableRoutes) {
      await showPolicyRoute({ ...priorPause, ...patch });
      assert.equal(await el('#run-submit').isEnabled(), patch.manual_disabled === true && !patch.provider_probe_reason);
      assert.match(await el('#target-summary').textContent(), message);
      assert.equal(posted.length, 5);
    }
    await select(west);
    targets=[northOne,account,northTwo,{...west,effective_available:false,runtime_status:'unknown',reasons:['provider_route_unverified']}];await refresh();
    assert(await el('#target option:checked').evaluate(option=>option.disabled));assert(await el('#run-submit').isDisabled());
    targets=[account];await refresh();assert(await el('#run-submit').isDisabled());assert.equal(posted.length,5);
    const namesake = provider('codex:apikey:000000000007','north-07','codex',northOne.provider_name,[shared]);
    const otherGroup = provider('codex:apikey:000000000008','lab-01','codex','北辰试验组',[shared]);
    targets=[namesake,account,northOne,northTwo,west,otherGroup,...unsupported];await refresh();
    const namesakes=await el('#target option').evaluateAll((opts,name)=>opts.filter(o=>o.value && o.textContent.includes(name)).map(o=>({id:o.value,label:o.textContent})),northOne.provider_name);
    assert.equal(namesakes.length,3);
    assert.equal(new Set(namesakes.map(option => option.label)).size,3);
    assert(namesakes.find(option => option.id===namesake.auth_id).label.includes(namesake.auth_index));
    await select(namesake);assert.equal(await el('#target').inputValue(),namesake.auth_id);
    await select(otherGroup);assert.equal(await el('#target').inputValue(),otherGroup.auth_id);
    const legacyRoute = unsupported.find(target => target.auth_index === 'compat');
    runs.unshift({ ...first, id: 'historical-non-codex', config: { ...first.config, auth_id: legacyRoute.auth_id,
      provider: legacyRoute.provider, subject_auth_index: legacyRoute.auth_index, provider_name: '旧兼容供应商' } });
    await el('[data-manual-view=history]').click();
    await el('#history-list [data-run="historical-non-codex"]').click();
    await el('#run-meta .answer-run-supplier').filter({hasText:'旧兼容供应商'}).waitFor();
    assert((await el('#run-meta .answer-run-supplier').innerText()).includes(legacyRoute.auth_index));
    assert(await el('#run-rerun').isDisabled(), 'An unsupported historical supplier stays read-only');
    assert(await el('#run-load-config').isHidden());
    runs.unshift({ ...third, id: 'historical-claude', config: { ...third.config, auth_id: claudeAccount.auth_id,
      provider: claudeAccount.provider, expected_auth_index: claudeAccount.auth_index } });
    await el('[data-manual-view=history]').click();
    await el('#history-list [data-run="historical-claude"]').click();
    await el('#run-identifier, #run-frozen-data .run-identifier').filter({ hasText: 'historical-claude' }).waitFor({ state: 'attached' });
    assert(await el('#run-rerun').isDisabled()); assert(await el('#run-load-config').isHidden());
    assert.equal(posted.length,5);
    settingsFail=false;targets=[account,northOne,northTwo,west];await refresh();
    await select(northTwo);await el('#models').selectOption(shared);await ready();
    for(const [width,height] of [[1440,900],[390,844],[320,750]]){
      await page.setViewportSize({width,height});
      if(width<900)await el('[data-manual-pane=setup]').click();
      for(const theme of ['light','white','dark']){
        await page.locator('#fixture-theme').selectOption(theme);
        await wait(t=>document.documentElement.dataset.theme===t,theme);
        await select(account);assert.equal(await el('#models').inputValue(),'regular-only');
        await select(west);assert.equal(await el('#target').inputValue(),west.auth_id);
        await select(northOne);await el('#models').selectOption(shared);
        await el('#target').selectOption(northTwo.auth_id);await el('#models').selectOption(shared);await ready();
        await el('#manual-setup').evaluate(card=>{card.scrollTop=0;});
        await snap(theme,width);
      }
    }
    assert.equal(statusWaiting, false, 'An exact route is readmitted after a fresh directory despite a stale waiting status');
    assert.equal(posted.length,5);

    await page.setViewportSize({ width: 1440, height: 900 });
    const disabled = { manual_disabled: true, runtime_status: 'disabled', effective_available: false, manual_probe_available: true, models: [] };
    const file = { ...account, ...disabled, reasons: ['operator_disabled'], runtime_status: 'active', auth_id: 'disabled-oauth', auth_index: 'disabled-file-index' };
    // A disabled key with no model overrides has a separate, verified default catalog for manual runs.
    const route = { ...northTwo, ...disabled, credential_handling: 'disabled', manual_probe_models: ['mapped-route-model', shared],
      reasons: ['operator_disabled', 'provider_group_disabled'], provider_probe_reason: '此提供商没有可核实的配置模型映射。' };
    const errorSource = { code: 'error_policy_disabled', reason: 'Synthetic upstream error' };
    const cooling = { ...file, reasons: ['operator_disabled', 'native_unavailable', 'native_cooldown'],
      manual_probe_reason: 'blocked: CPA 正在冷却此凭证。冷却结束后，点击「刷新」再测试。', manual_probe_available: false };
    targets = [cooling, northOne, route, west]; await refresh(); await select(cooling);
    assert.match(await el('#target-summary').textContent(), /正在冷却/);
    assert.equal(await el('#model-note').textContent(), '');
    assert(await el('#run-submit').isDisabled());
    targets = [file, northOne, route, west]; await refresh(); await select(file);
    const modelID = el('#manual-model-id');
    assert(await modelID.isVisible()); assert(await el('#models').isHidden());
    assert.equal(await el('#manual-model-label').getAttribute('for'), 'manual-model-id');
    await page.setViewportSize({ width: 320, height: 750 });
    await el('[data-manual-pane=setup]').click();
    assert(await modelID.evaluate(node => {
      const field = node.getBoundingClientRect(), card = node.closest('#manual-setup').getBoundingClientRect();
      return field.width > 0 && field.left >= card.left && field.right <= card.right + 1;
    }));
    await page.setViewportSize({ width: 1440, height: 900 });
    assert.match(await el('#target-summary').textContent(), /定向测试此凭证.*保持停用/);
    assert(await el('#run-submit').isDisabled());
    await modelID.fill('测'.repeat(90));
    assert(await el('#run-submit').isDisabled(), 'A typed model must fit the API byte limit');
    await modelID.fill('typed-model');
    await el('#reasoning').selectOption('high');
    const fileRun = await submit(file, 'typed-model');
    assert.equal(fileRun.config.parameters.reasoning_effort, 'high');
    finish(fileRun); await ready();
    await el('#run-frozen-data').filter({ hasText: '停用状态定向测试' }).waitFor({ state: 'attached' });

    targets = [{ ...file, credential_handling: 'disabled', error_policy_block: errorSource }, northOne, route, west];
    await refresh(); await select(northOne);
    assert.equal(await el('#models').isEnabled(), true);
    const fileRerun = await submit(file, 'typed-model', '#run-rerun');
    assert.equal(fileRerun.config.parameters.reasoning_effort, 'high');
    finish(fileRerun); await ready();
    await el('#run-load-config').click();
    assert.equal(await el('#target').inputValue(), file.auth_id);
    assert.equal(await modelID.inputValue(), 'typed-model');
    assert.equal(await el('#reasoning').inputValue(), 'high');
    assert.equal(posted.length, 7, 'Loading the disabled run must only fill the draft');

    await select(route); assert(await modelID.isHidden());
    assert.match(await el('#target option:checked').textContent(), /north-02.*已停用.*定向测试/);
    assert.deepEqual(await choices('#models'), route.manual_probe_models);
    assert.match(await el('#target-summary').textContent(), /定向测试此供应商路由.*保持停用/);
    await el('#models').selectOption('mapped-route-model');
    const routeRun = await submit(route, 'mapped-route-model'); finish(routeRun); await ready();
    targets = [file, northOne, { ...route, error_policy_block: errorSource }, west];
    await refresh(); await select(northOne);
    const routeRerun = await submit(route, 'mapped-route-model', '#run-rerun'); finish(routeRerun); await ready();
    await el('#run-load-config').click();
    assert.equal(await el('#target').inputValue(), route.auth_id);
    assert.equal(await el('#models').inputValue(), 'mapped-route-model');

    // Re-read the selected route immediately before sending. A healthy sibling or a history entry cannot supply a missing mapping.
    targets = [file, northOne, { ...route, manual_probe_models: [shared] }, west];
    const checked = page.waitForResponse(response => new URL(response.url()).pathname === prefix + '/targets');
    await el('#run-rerun').click(); await (await checked).finished();
    await wait(() => document.querySelector('#run-submit').getAttribute('aria-busy') === 'false');
    assert(await el('#run-rerun').isDisabled()); assert.equal(posted.length, 9);
    for (const patch of [
      { manual_probe_reason: '模型映射无法核实。', manual_probe_available: false }, { manual_probe_models: [] },
      { retained_pause: true }, { credential_handling: 'attention' }, { reasons: ['native_cooldown'] }, { reasons: ['identity_conflict'] },
    ]) {
      targets = [file, northOne, { ...route, ...patch }, west]; await refresh();
      assert(await el('#run-submit').isDisabled()); assert(await el('#run-rerun').isDisabled());
      assert.notEqual(await el('#target').inputValue(), northOne.auth_id);
    }
    targets = [{ ...file, manual_probe_models: ['catalog-file-model'] }, northOne, route, west]; await refresh(); await select(file);
    assert(await modelID.isHidden()); assert.deepEqual(await choices('#models'), ['catalog-file-model']);
    assert(await el('#run-submit').isDisabled(), 'Replacing a free entry with a concrete catalog must preserve the now-unavailable selection');
    await el('#models').selectOption('catalog-file-model'); await ready();

    const oldHTML = { ...routeRun, id: 'older-disabled-pelican', config: { ...routeRun.config, question: pelican, question_id: pelican.id,
      parameters: { ...routeRun.config.parameters, max_tokens: 2048 } },
      samples: [{ model: 'mapped-route-model', index: 0, execution_status: 'incomplete', reason: 'response output token limit reached' }] };
    runs.unshift(oldHTML);
    await el('[data-manual-view=history]').click();
    await el('#history-list [data-run="older-disabled-pelican"]').click();
    const higher = await submit(route, 'mapped-route-model', '#run-rerun-budget', pelican.id);
    assert.equal(higher.config.parameters.max_tokens, 4096);
    assert.equal(oldHTML.config.parameters.max_tokens, 2048);
    assert.deepEqual(errors,[]);assert.deepEqual(unexpected,[]);assert.equal(posted.length,10);
    // Validate optional assets explicitly, without charging them to the cold route.
    const loaded = new Set((await Promise.all(hashes)).map(([name])=>name));
    for (const name of assets.filter(name=>!loaded.has(name))) {
      const response = await frame().evaluate(async name => {
        const r = await fetch('./'+name);
        await r.arrayBuffer();
        return r.status;
      }, name);
      assert.equal(response,200);
    }
    const ui_source_sha256=Object.fromEntries(await Promise.all(hashes));assert.deepEqual(Object.keys(ui_source_sha256).sort(),assets.sort());
    const version=JSON.parse(await el('#build-info').textContent()).ui_version;
    if(out)await fs.writeFile(path.join(out,'manual-supplier-report.json'),JSON.stringify({version,synthetic:true,posted:posted.map(({auth_id,provider,expected_object_type,expected_auth_index,models})=>({auth_id,provider,expected_object_type,expected_auth_index,models})),verifiedReceipt:true,verifiedOAuthIndexReplacement:true,captures,ui_source_sha256,errors,unexpected},null,2));
    console.log('Verified ten isolated manual submissions, disabled OAuth and exact Codex routes, persisted error and answer suspensions, typed and mapped models, both history reruns, draft loading, identity and capability checks, receipts and nine theme/size combinations.');
  } finally {await browser?.close();fixture.kill();await ended;}
}
test().catch(e=>{console.error(e);process.exitCode=1;});
