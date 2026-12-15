// Exercise operation receipts and retained handling with isolated fake management responses.
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { createInterface } = require('node:readline');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');

const baseRule = { id: 'retained-rule', revision: 1, name: '待核对规则', target_scope: 'all_enabled', object_types: ['oauth'],
  enabled: true, timer_active: false, action: 'observe_only', models: ['fixture-reasoner'], samples: 1,
  question_id: 'logic-candy', judge: { mode: 'deterministic' }, cron: '*/30 * * * *' };
const records = [
  { auth_id: 'file-one', action_id: 'file-action', state: 'attention', email: 'file@example.test' },
  { auth_id: 'route-one', action_id: 'shared-action', state: 'attention' },
  { auth_id: 'route-two', action_id: 'shared-action', state: 'attention' },
];
const ackRefusals = {
  404: {code:'not_found',message:'合成处置不存在。'},
  409: {code:'conflict',message:'合成对象当前仍停用。'},
  410: {code:'gone',message:'合成处置记录已清理。'},
};
const refusedRecords = Object.keys(ackRefusals).map(status => ({
  auth_id:'file-'+status,action_id:'action-'+status,state:'attention',can_acknowledge:true,
}));
function gate() {
  let resolve;
  return { wait: new Promise(done => { resolve = done; }), release: () => resolve() };
}

async function main() {
  const fixture = spawn(process.execPath, [path.join(__dirname, 'login_ui_fixture.cjs')], { stdio: ['ignore', 'pipe', 'inherit'] });
  const exit = once(fixture, 'exit');
  let browser;
  try {
    const [line] = await once(createInterface({ input: fixture.stdout }), 'line');
    const info = JSON.parse(line), { origin, port, hostname } = new URL(info.url);
    assert.equal(hostname, '127.0.0.1'); assert(!['8317','8318'].includes(port));
    browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' });
    const out = process.env.UI_OUTPUT, report = {};
    if (out) await fs.mkdir(out, { recursive: true });
    async function scenario(name, interact, initialRules = [baseRule], initialOrphans = []) {
      if (process.env.UI_SCENARIO && process.env.UI_SCENARIO !== name) return;
      const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, reducedMotion: 'reduce' });
      const page = await context.newPage();
      page.setDefaultTimeout(6500);
      await page.clock.install();
      const control = { rules: structuredClone(initialRules), orphans: structuredClone(initialOrphans), acknowledgements: [],
        writes: [], failRules: false, failTargets: false, nextMetricsUnauthorized: false, ruleReads: 0 };
      const errors = [];
      page.on('pageerror', error => errors.push(error.message));
      await context.route('**/*', async route => {
        const request = route.request(), url = new URL(request.url());
        assert.equal(url.origin, origin);
        const api = url.pathname.slice('/v0/management/plugins/credential-ops'.length);
        if (request.method() === 'GET') {
          if (control.actionTasks && (api === '/tasks' || api === '/tasks/detail')) {
            assert.equal(request.headers().authorization, 'Bearer ' + info.management_key);
            if (api === '/tasks/detail') {
              const task = control.actionTasks.find(row => row.ref === url.searchParams.get('ref'));
              return route.fulfill({status:task ? 200 : 404,json:task || {error:'Synthetic task not found'}});
            }
            const items = control.actionTasks;
            return route.fulfill({json:{items,has_more:false,counts:{total:items.length,
              active:items.filter(row => row.active).length,attention:items.filter(row => row.needs_attention).length}}});
          }
          if (api === '/rules/commands' && control.deletion?.idempotency_key === url.searchParams.get('idempotency_key')) return route.fulfill({ json: control.deletion });
          if (api === '/rules') {
            control.ruleReads++;
            if (control.failRules) return route.fulfill({ status: 503, json: { error: 'Synthetic rule read failure' } });
            const offset = Number(url.searchParams.get('offset') || 0), limit = Number(url.searchParams.get('limit') || 100);
            if (control.oldRead?.page === request.frame().page() && !control.oldRead.started) {
              const held = control.oldRead;
              held.started = true;
              const snapshot = structuredClone({items:control.rules.slice(offset,offset+limit),total:control.rules.length,offset,orphaned_handling:control.orphans});
              held.entered.release(); await held.finish.wait;
              await route.fulfill({json:snapshot}); held.returned.release(); return;
            }
            return route.fulfill({ json: { items: control.rules.slice(offset, offset + limit), total: control.rules.length, offset, orphaned_handling: control.orphans } });
          }
          if (api === '/targets' && control.failTargets) return route.fulfill({ status: 503, json: { error: 'Synthetic directory failure' } });
          if (api === '/targets' && control.unverifiedProviders) {
            const reply = await (await route.fetch()).json();
            return route.fulfill({json:{...reply,provider_directory_verified:false}});
          }
          if (api === '/metrics') {
            if (control.metricsHold) {
              const held = control.metricsHold;
              control.metricsHold = null; held.entered.release(); await held.finish.wait;
            }
            if (control.nextMetricsUnauthorized) {
              control.nextMetricsUnauthorized = false;
              return route.fulfill({ status: 401, json: { error: 'Synthetic expired session' } });
            }
          }
          return route.continue();
        }
        const body = request.postDataJSON();
        control.writes.push({ api, method: request.method(), body });
        if (api === '/rules/timer' && request.method() === 'PUT') {
          if (control.timerSuccess) {
            const rule = control.rules.find(rule => rule.id === body.id);
            assert.equal(body.revision, rule.revision);
            Object.assign(rule, { scheduling_enabled: body.enabled, timer_active: body.enabled && rule.enabled, revision: rule.revision + 1 });
            return route.fulfill({ json: rule });
          }
          control.metricsHold = { entered: control.followupEntered, finish: control.followupFinish };
          return route.fulfill({ status: 409, json: { error: 'Synthetic stale rule' } });
        }
        if (api === '/rules/scope-preview' && request.method() === 'POST') return route.fulfill({ json: { verified: true, count: 1, skipped: 0, candidates: { oauth: 1, provider: 0 }, recovery_count: 0 } });
        if (api === '/rules/run' && request.method() === 'POST') {
          control.nextMetricsUnauthorized = true;
          return route.fulfill({ status: 503, json: { error: 'Synthetic unknown dispatch receipt' } });
        }
        if (api === '/rules' && request.method() === 'DELETE') {
          const deleted = control.rules.find(rule => rule.id === body.id && rule.revision === body.revision);
          assert(deleted);
          assert.equal(typeof body.idempotency_key, 'string');
          control.deletion = { idempotency_key: body.idempotency_key, kind: 'delete', rule_id: deleted.id, revision: body.revision,
            state: 'running', deletion: { stage: 'draining', waiting_reason: 'waiting_for_runs', pending_runs: 1 } };
          Object.assign(deleted, { status: 'deleting', deletion_command_id: body.idempotency_key });
          control.finishDeletion = () => {
            control.rules = control.rules.filter(rule => rule !== deleted);
            control.deletion = { idempotency_key: body.idempotency_key, kind: 'delete', state: 'completed', deletion: { stage: 'completed' } };
          };
          return route.fulfill({ status: 202, json: control.deletion });
        }
        if (api === '/rules' && request.method() === 'PUT') {
          const rule = control.rules.find(rule => rule.id === body.id);
          assert.equal(body.revision, rule.revision);
          assert.equal(body.activation, 'keep', 'Unchanged stored scheduling must not start or stop a rule');
          Object.assign(rule, body, { revision: rule.revision + 1 });
          return route.fulfill({ json: rule });
        }
        if (api === '/rules/handling/acknowledge' && request.method() === 'POST') {
          control.acknowledgements.push(body);
          const source = body.rule_id ? control.rules.find(rule => rule.id === body.rule_id)?.handling : control.orphans;
          const found = source?.find(record => record.auth_id === body.auth_id && record.action_id === body.action_id);
          if (!found) return route.fulfill({ status: 409, json: { error: 'Synthetic changed action identity' } });
          if (control.ackHold) {
            const held = control.ackHold; control.ackHold = null;
            held.entered.release(); await held.finish.wait;
          }
          if (control.ackRefusal) {
            if (control.ackRefusal === 409) found.can_acknowledge = false;
            else source.splice(source.indexOf(found),1);
            if (control.failRulesOnAckConflict) control.failRules = true;
            return route.fulfill({status:control.ackRefusal,json:{error:{...ackRefusals[control.ackRefusal],outcome_unknown:false}}});
          }
          if (body.rule_id) control.rules.find(rule => rule.id === body.rule_id).handling = source.filter(record => record !== found);
          else control.orphans = source.filter(record => record !== found);
          if (control.expireAfterAcknowledgement) control.nextMetricsUnauthorized = true;
          if (control.malformedAck) return route.fulfill({ json: {} });
          return route.fulfill({ json: { ok: true } });
        }
        throw Error('Unexpected synthetic mutation: ' + request.method() + ' ' + api);
      });
      const connect = async () => {
        await page.click('#connection-open'); await page.fill('#management-key', info.management_key);
        await page.click('#connection-form button[type=submit]'); await page.waitForSelector('body.connected');
      };
      const refresh = async () => {
        await page.click('#refresh'); await page.waitForSelector('#refresh:not([aria-busy=true])');
      };
      const tick = async () => { await page.clock.fastForward(5100); await page.waitForTimeout(100); };
      const capture = async suffix => out && page.screenshot({ path: path.join(out, name + '-' + suffix + '.png'), animations: 'disabled' });
      try {
        await page.goto(info.url); await connect(); await page.click('[data-page=operations]');
        await page.waitForSelector('#rule-new:enabled');
        report[name] = await interact({ page, control, connect, refresh, tick, capture });
        assert.deepEqual(errors, []);
      } catch (error) {
        await capture('failed');
        throw error;
      } finally { control.metricsHold?.finish.release(); control.followupFinish?.release(); control.oldRead?.finish.release(); await context.close(); }
    }

    await scenario('timer_error_after_disconnect', async ({ page, control }) => {
      control.followupEntered = gate(); control.followupFinish = gate();
      await page.click('[data-rule-timer=retained-rule]'); await control.followupEntered.wait;
      await page.click('#connection-top'); await page.click('#disconnect');
      await page.waitForSelector('body:not(.connected)'); await page.waitForTimeout(100);
      assert.match(await page.locator('#notice').innerText(), /已清除管理密钥与页面数据/);
      assert.doesNotMatch(await page.locator('#notice').innerText(), /规则状态已变更/);
      control.followupFinish.release();
      return { writes: control.writes.length, staleErrorDiscarded: true };
    });

    await scenario('unknown_run_after_expiry', async ({ page, control }) => {
      await page.click('[data-rule-run=retained-rule]'); await page.click('#action-confirm');
      await page.waitForSelector('body:not(.connected)'); await page.waitForTimeout(100);
      assert.match(await page.locator('#notice').innerText(), /管理鉴权已失效/);
      assert.doesNotMatch(await page.locator('#notice').innerText(), /提交结果未确认/);
      assert.equal(control.writes.filter(write => write.api === '/rules/run').length, 1);
      return { dispatchWrites: 1, staleReceiptDiscarded: true };
    });

    await scenario('acknowledgement_after_expiry', async ({ page, control }) => {
      await page.click('[data-rule-select=retained-rule]'); await page.click('[data-rule-handling] > summary');
      await page.click('[data-handling-ack=file-action]'); control.expireAfterAcknowledgement = true;
      await page.click('#action-confirm'); await page.waitForSelector('body:not(.connected)'); await page.waitForTimeout(100);
      assert.match(await page.locator('#notice').innerText(), /管理鉴权已失效/);
      assert.doesNotMatch(await page.locator('#notice').innerText(), /处置结果已核对/);
      assert.equal(control.acknowledgements.length, 1);
      return { acknowledgements: 1, staleSuccessDiscarded: true };
    }, [{ ...baseRule, handling: [records[0]] }]);

    await scenario('acknowledgement_conflict_refreshes_marker', async ({page,control,capture}) => {
      await page.click('[data-rule-select=retained-rule]'); await page.click('[data-rule-handling] > summary');
      const results = [];
      for (const [code,{message}] of Object.entries(ackRefusals)) {
        const status=Number(code),before=control.ruleReads,writes=control.acknowledgements.length;
        const button=page.locator('[data-handling-ack=action-'+code+']');
        await button.click(); control.ackRefusal=status;
        await page.click('#action-confirm'); await page.waitForSelector('#action-dialog',{state:'hidden'});
        const notice=page.locator('#notice');
        await notice.filter({hasText:message}).waitFor();
        assert.match(await notice.innerText(),/核对未执行。已重新读取最新状态/);
        assert(control.ruleReads>=before+2,'Required a new rules read after preflight');
        assert.equal(control.acknowledgements.length-writes,1,'A known refusal is never retried');
        assert.deepEqual(control.acknowledgements.at(-1),{rule_id:'retained-rule',auth_id:'file-'+code,action_id:'action-'+code});
        if (status===409) assert(await button.isDisabled());
        else assert.equal(await button.count(),0);
        await capture('http-'+code);
        results.push({status,requests:1,afterRefresh:status===409?'disabled':'absent',reasonVisible:true,dialogClosed:true});
      }
      assert.equal(control.writes.length,3);
      return {refusals:results,ruleRefresh:true,extraWrites:0};
    }, [{...baseRule,handling:refusedRecords}]);

    await scenario('acknowledgement_conflict_refresh_failure_disables_control', async ({page,control,capture}) => {
      await page.click('[data-rule-select=retained-rule]'); await page.click('[data-rule-handling] > summary');
      await page.click('[data-handling-ack=file-action]'); control.ackRefusal = 409; control.failRulesOnAckConflict = true;
      await page.click('#action-confirm');
      await page.waitForSelector('#action-dialog',{state:'hidden'});
      await page.locator('#notice').filter({hasText:'核对未执行，最新处置状态读取失败'}).waitFor();
      assert.equal(control.acknowledgements.length,1,'A known conflict is not retried when refresh fails');
      assert(await page.locator('[data-handling-ack=file-action]').isDisabled(),'Failed refresh cannot leave an actionable stale marker');
      await capture('refresh-failed');
      return {conflictWrites:1,refreshFailureReported:true,controlDisabled:true};
    }, [{...baseRule,handling:[{...records[0],can_acknowledge:true}]}]);

    await scenario('handling_states_and_identity', async ({page,control,capture}) => {
      await page.click('[data-rule-select=retained-rule]'); await page.click('[data-rule-handling] > summary');
      const rows = page.locator('.quality-handling-records');
      await rows.locator('[data-handling-ack=file-action]').waitFor();
      assert.equal(await rows.locator('[data-handling-ack]').count(),1,'Only attention can be acknowledged');
      for (const text of ['正在由 CPA 停用凭证','正在移除凭证','正在恢复凭证']) assert((await rows.innerText()).includes(text),text);
      assert((await rows.innerText()).includes('fixture-quality-primary'),'A historical marker must expose its original auth ID');
      const pause = rows.locator('div[data-key]').filter({hasText:'fixture-legacy-paused'});
      assert.match(await pause.innerText(),/历史独立质量暂停归属已保留/);
      assert.doesNotMatch(await pause.innerText(),/答错|手动启用|恢复复检/);
      assert.equal(await pause.getByRole('button').count(),0);
      await capture('states');
      await rows.locator('[data-handling-ack]').click();
      assert((await page.locator('#action-description').innerText()).includes('file-one'),'Identify the exact item in the confirmation');
      assert.equal(control.acknowledgements.length,0);
      return {pending:['disable_pending','delete_pending','restore_pending'],eligible:['attention'],explicitObject:true,
        historicalPauseSeparate:true,writes:0};
    }, [{ ...baseRule, handling:[records[0],{auth_id:'fixture-legacy-paused',action_id:'legacy-pause',
      operation:'pause_credential',state:'disabled',can_acknowledge:false},...['disable_pending','delete_pending','restore_pending','future-state'].map((state,i)=>({
      auth_id:i === 0 ? 'fixture-quality-primary' : 'pending-'+i, action_id:'pending-'+i, state,
    }))] }]);

    await scenario('credential_action_task_states', async ({page,control,capture}) => {
      const cases = [
        ['disabled','disable_credential','已记录 CPA 停用'],['deleted','delete_credential','已记录 CPA 删除'],
        ['restored','restore_credential','已记录 CPA 恢复启用'],['acknowledged','disable_credential','已人工核对处置'],
        ['externally_enabled','disable_credential','已核实 CPA 当前启用'],['entry_missing','disable_credential','原条目已不在 CPA 目录中'],
        ['precondition_failed','delete_credential','处置条件已变化，写入已中止'],['disabled','pause_credential','历史独立质量暂停归属已保留'],
        ['disable_pending','disable_credential','正在由 CPA 停用凭证'],['delete_pending','delete_credential','正在移除凭证'],
        ['restore_pending','restore_credential','正在恢复凭证'],['attention','disable_credential','处置结果待核对'],
        ['unrecognized_state','disable_credential','状态待核对'],
      ];
      control.actionTasks=cases.map(([status,disposition],index)=>({
        ref:'quality_action:example-'+index,id:'example-'+index,kind:'credential_action',domain:'quality',status,stage:status,disposition,
        active:status.endsWith('_pending'),needs_attention:['attention','precondition_failed'].includes(status),outcome_unknown:status==='attention',
        object:{id:'fixture-entry-'+index,label:'凭证处置'},summary:'合成凭证处置记录',allowed_actions:['view'],href:'#operations',
      }));
      await page.evaluate(()=>{location.hash='#tasks';});
      const rows=page.locator('#tasks-list .task-row');
      await rows.first().waitFor();
      assert.deepEqual(await rows.locator('.task-state').allTextContents(),cases.map(([, ,expected])=>expected));
      assert.deepEqual(await rows.locator('.task-title').allTextContents(),control.actionTasks.map(task=>task.object.id));
      await capture('list');
      for(const [index,[status,disposition,expected]] of cases.entries()){
        const task=control.actionTasks[index];
        await rows.filter({has:page.getByText(task.object.id,{exact:true})}).locator('.task-title').click();
        const detail=page.locator('#tasks-detail-content');
        await detail.locator('h3').filter({hasText:task.object.id}).waitFor();
        assert.equal(await detail.locator('.task-state').innerText(),expected);
        assert.equal(await detail.locator('[data-key=unknown]').count(),Number(status==='attention'));
        const action=detail.locator('.task-detail-facts > div').filter({has:page.getByText('处置动作',{exact:true})});
        assert.equal(await action.locator('dd').innerText(),{disable_credential:'停用凭证',delete_credential:'移除凭证',
          restore_credential:'恢复凭证',pause_credential:'独立质量暂停'}[disposition]);
        if(disposition==='pause_credential') await capture('historical-pause');
        await page.getByRole('link',{name:'返回后台任务'}).click(); await rows.first().waitFor();
      }
      assert.equal(control.writes.length,0);
      return {listAndDetailCases:cases.length,ordinaryFinalStates:7,pendingStates:3,historicalPause:true,unknownFallback:true,writes:0};
    });

    await scenario('stale_handling_confirmation_in_peer', async ({page,control}) => {
      const open = async p => {
        await p.click('[data-rule-select=retained-rule]'); await p.click('[data-rule-handling] > summary');
        await p.click('[data-handling-ack=file-action]');
      };
      await open(page);
      const peer=await page.context().newPage(); await peer.goto(origin+'/#operations'); await peer.waitForSelector('#rule-new:enabled');
      await open(peer);
      const held=control.oldRead={page,entered:gate(),finish:gate(),returned:gate()};
      await page.clock.fastForward(16000); await held.entered.wait;
      await peer.click('#action-confirm'); await peer.waitForSelector('#action-dialog',{state:'hidden'});
      assert.equal(control.acknowledgements.length,1);
      await page.click('#action-confirm');
      await page.locator('#notice').filter({hasText:'原处置已变化'}).waitFor();
      await page.waitForSelector('#action-dialog',{state:'hidden'}); await peer.close();
      held.finish.release(); await held.returned.wait; await page.waitForLoadState('networkidle');
      assert.equal(control.acknowledgements.length,1,'The stale browser must not submit an obsolete acknowledgement');
      assert.equal(await page.locator('[data-handling-ack=file-action]').count(),0);
      return {windows:2,confirmedCommands:1,staleWrites:0,oldRulesReadReleasedLast:true,obsoleteControlRemoved:true};
    }, [{...baseRule,handling:[records[0]]}]);

    await scenario('handling_incomplete_provider_directory', async ({page,control,refresh}) => {
      const codex='codex:apikey:012345abcdef', legacy='gemini:apikey:012345abcdef';
      const button = id => page.locator('[data-handling-auth="'+id+'"]');
      control.unverifiedProviders=true; await refresh();
      await page.click('[data-rule-select=retained-rule]'); await page.click('[data-rule-handling] > summary');
      await button(codex).waitFor(); assert(await button(codex).isDisabled()); assert(await button(legacy).isDisabled());
      assert(await button('file-one').isEnabled());
      control.unverifiedProviders=false; await refresh(); assert(await button(codex).isEnabled()); assert(await button(legacy).isDisabled());
      assert.equal(control.acknowledgements.length,0);
      return {partialDirectoryBlocksCodex:true,unknownLegacyFamilyBlocked:true,fileCanVerifyAbsence:true,freshCodexDirectoryRecovers:true,writes:0};
    },[{...baseRule,handling:[records[0],...['codex','gemini'].map(id=>({auth_id:id+':apikey:012345abcdef',action_id:'test-'+id,state:'attention'}))]}]);

    await scenario('handling_group_authorization_and_scope', async ({page,control,refresh,capture}) => {
      const button=page.locator('[data-handling-ack=group-action]');
      await page.click('[data-rule-select=retained-rule]'); await page.click('[data-rule-handling] > summary');
      await button.waitFor(); assert(await button.isDisabled());
      const marker=control.rules[0].handling[0];
      marker.can_acknowledge=true; await refresh(); await button.click();
      assert((await page.locator('#action-description').innerText()).includes('2 条成员关联，核对将覆盖整组'));
      await capture('confirmation');
      marker.acknowledge_group_size=3;
      await page.click('#action-confirm'); await page.locator('#notice').filter({hasText:'原处置已变化'}).waitFor();
      assert.equal(control.acknowledgements.length,0);
      await button.click(); assert((await page.locator('#action-description').innerText()).includes('3 条成员关联'));
      marker.can_acknowledge=false;
      await page.click('#action-confirm'); await page.waitForSelector('#action-dialog',{state:'hidden'}); assert(await button.isDisabled());
      assert.equal(control.acknowledgements.length,0);
      return {serverDenialDisables:true,originalGroupSize:2,changedGroupSize:3,changedScopeOrPermissionWrites:0};
    },[{...baseRule,handling:[{auth_id:'codex:apikey:012345abcdef',action_id:'group-action',state:'attention',can_acknowledge:false,acknowledge_group_size:2}]}]);

    await scenario('handling_preflight_read_failure', async ({page,control}) => {
      await page.click('[data-rule-select=retained-rule]'); await page.click('[data-rule-handling] > summary');
      await page.click('[data-handling-ack=file-action]'); control.failRules=true; await page.click('#action-confirm');
      await page.locator('#action-error').filter({hasText:'Synthetic rule read failure'}).waitFor();
      assert.equal(control.acknowledgements.length,0);
      control.failRules=false; await page.click('#action-confirm'); await page.waitForSelector('#action-dialog',{state:'hidden'});
      assert.equal(control.acknowledgements.length,1);
      return {failedPreflightWrites:0,explicitRetryWrites:1};
    },[{...baseRule,handling:[records[0]]}]);

    await scenario('handling_changed_or_deleting_at_confirmation', async ({page,control}) => {
      await page.click('[data-rule-select=retained-rule]'); await page.click('[data-rule-handling] > summary');
      await page.click('[data-handling-ack=file-action]');
      Object.assign(control.rules[0],{status:'deleting',deletion_command_id:'synthetic-active-deletion'});
      await page.click('#action-confirm'); await page.locator('#notice').filter({hasText:'原处置已变化'}).waitFor();
      assert.equal(control.acknowledgements.length,0);
      assert.equal(await page.locator('[data-handling-ack=file-action]:enabled').count(),0);
      return {previouslyOpenedDialog:true,deletionInProgress:true,acknowledgements:0};
    }, [{...baseRule,handling:[records[0]]}]);

    await scenario('handling_malformed_ack', async ({page,control}) => {
      await page.click('[data-rule-select=retained-rule]'); await page.click('[data-rule-handling] > summary');
      await page.click('[data-handling-ack=file-action]'); control.malformedAck=true;
      await page.click('#action-confirm'); await page.locator('#notice').filter({hasText:'核对回执未确认'}).waitFor();
      assert.equal(control.acknowledgements.length,1);
      assert.doesNotMatch(await page.locator('#notice').innerText(),/处置结果已核对/);
      assert.equal(await page.locator('[data-handling-ack=file-action]').count(),0);
      return {invalid2xx:true,reportedSuccess:false,submittedOnce:true,reloadedCurrentRecords:true};
    }, [{...baseRule,handling:[records[0]]}]);

    await scenario('deleted_rule_cleans_ordinary_handling', async ({ page, control, refresh, capture }) => {
      await page.click('[data-rule-delete=retained-rule]'); await page.click('#action-confirm');
      await page.waitForSelector('#action-dialog', { state: 'hidden' });
      await page.locator('.rule-command-progress').filter({ hasText: '等待运行任务停止' }).waitFor();
      assert.doesNotMatch(await page.locator('#notice').innerText(), /已删除/);
      assert(await page.locator('[data-rule-run=retained-rule]').isDisabled());
      control.finishDeletion(); await refresh();
      await page.locator('.rule-command-progress').filter({ hasText: '已删除，关联记录已清理' }).waitFor();
      const panel = page.locator('#ops-orphaned-handling');
      assert(await panel.isHidden()); assert.equal(control.rules.length, 0); assert.equal(control.orphans.length, 0);
      assert.equal(await page.locator('[data-handling-ack]').count(), 0);
      control.failRules = true; await refresh();
      assert(await panel.isHidden()); assert.equal(await page.locator('[data-rule-select]').count(), 0);
      control.failRules = false; await refresh(); await capture('cleaned');
      assert.equal(control.acknowledgements.length, 0);
      assert.equal(control.writes.filter(write => write.api === '/rules').length, 1);
      assert.equal(control.writes.filter(write => write.api === '/rules/run' || write.api === '/rules/timer').length, 0);
      return { deletedRules: 1, ordinaryRecordsRemoved: 3, acknowledgements: 0, pendingNotSuccess: true, noOrphanBarrier: true, noCPAChanges: true };
    }, [{ ...baseRule, handling: records }]);

    await scenario('orphan_read_paginated_and_reconnect', async ({ page, control, connect, tick, capture }) => {
      const panel = page.locator('#ops-orphaned-handling'); await panel.waitFor({ state: 'visible' });
      // Count actual reachable identities, including the final item on page two.
      await page.locator('#rule-summary').filter({hasText: '显示 101 / 101 条规则'}).waitFor();
      const seen = await page.locator('#rules-list').evaluate(async list => {
        const ids = new Set();
        for (let pass = 0; pass < 150; pass++) {
          for (const node of list.querySelectorAll('[data-rule-select]')) ids.add(node.dataset.ruleSelect);
          if (list.scrollTop + list.clientHeight >= list.scrollHeight - 1) break;
          list.scrollTop += list.clientHeight;
          await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
        }
        list.scrollTop = 0;
        return [...ids];
      });
      assert.equal(seen.length, 101);
      assert.deepEqual(seen, control.rules.map(row => row.id));
      await panel.locator('summary').click();
      await panel.locator('[data-handling-ack]').waitFor();
      assert.equal(await panel.locator('[data-handling-ack]').count(), 1);
      await tick(); assert.equal(await panel.locator('[data-handling-ack]').count(), 1);
      await page.setViewportSize({ width: 390, height: 844 });
      await panel.scrollIntoViewIfNeeded(); await capture('mobile');
      const dimensions = await page.evaluate(() => ({ width: document.documentElement.clientWidth, scroll: document.documentElement.scrollWidth }));
      assert(dimensions.scroll <= dimensions.width + 1);
      await page.click('#connection-top'); await page.click('#disconnect'); await panel.waitFor({ state: 'hidden' });
      control.orphans = []; await connect(); await page.waitForSelector('#rule-new:enabled');
      assert(await panel.isHidden()); assert.equal(control.acknowledgements.length, 0);
      return { rules: 101, orphanRecords: 1, noDuplicatesAcrossPages: true, disconnectClearsRecords: true, dimensions };
    }, Array.from({ length: 101 }, (_, index) => ({ ...baseRule, id: 'rule-' + index, name: 'Rule ' + index })), [records[0]]);

    for (const [name, patch] of [
      ['global_off', { scheduling_enabled: true, timer_active: false }],
      ['rule_paused', { scheduling_enabled: true, timer_active: false, enabled: false, status: 'paused' }],
      ['running', { scheduling_enabled: true, timer_active: true }],
      ['legacy_running', { timer_active: true }],
    ]) {
      await scenario('stored_timer_' + name, async ({ page, control, capture }) => {
        const toggle = page.locator('[data-rule-timer=retained-rule]');
        assert.equal(await toggle.getAttribute('aria-checked'), 'true', 'Stored timer authorization must remain visible even when inactive');
        if (!patch.timer_active) {
          assert.equal(await toggle.innerText(), patch.enabled === false ? '规则已停止' : '定时未运行');
          assert.match(await toggle.getAttribute('title'), patch.enabled === false ? /规则已停止/ : /规则仍启用/);
          assert.match(await toggle.getAttribute('title'), /关闭已保存定时/);
        }
        await page.click('[data-rule-edit=retained-rule]');
        assert(await page.locator('#rule-timer').isChecked());
        assert.equal(await page.locator('#rule-timer').getAttribute('data-initial'), 'true');
        if (!patch.timer_active) assert.match(await page.locator('#rule-schedule-note').innerText(), /保留定时设置.*保存不会重新启动/);
        await page.fill('#rule-name', 'Renamed only');
        await page.click('#rule-form button[type=submit]');
        await page.waitForSelector('#rule-dialog', { state: 'hidden' });
        assert.equal(control.rules[0].enabled, patch.enabled ?? true);
        assert.equal(control.rules[0].timer_active, patch.timer_active);
        assert.equal(control.writes[0].body.activation, 'keep');
        await capture('preserved');
        control.timerSuccess = true;
        await toggle.click();
        await page.waitForFunction(() => document.querySelector('[data-rule-timer=retained-rule]').getAttribute('aria-checked') === 'false');
        const writes = control.writes.filter(write => write.api === '/rules/timer');
        assert.equal(writes.length, 1); assert.equal(writes[0].body.enabled, false);
        assert.equal(control.rules[0].scheduling_enabled, false);
        assert.equal(control.rules[0].enabled, patch.enabled ?? true);
        await page.click('[data-rule-edit=retained-rule]'); assert(!await page.locator('#rule-timer').isChecked());
        await page.click('#rule-form .editor-footer [data-close]');
        return { keptActivation: 'keep', storedPermissionRevoked: true, preservedEnabled: patch.enabled ?? true, timerWrites: 1 };
      }, [{ ...baseRule, ...patch }]);
    }

    if (out) await fs.writeFile(path.join(out, 'operations-sessions.json'), JSON.stringify(report, null, 2) + '\n');
    console.log(JSON.stringify(report));
  } finally { await browser?.close(); fixture.kill(); await exit; }
}
main().catch(error => { console.error(error); process.exitCode = 1; });
