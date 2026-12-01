import assert from 'node:assert/strict';
import { auditLabel, credentialBlock, frozenRunIdentity, manualDisabledProbe, manualModelInput, manualModels, previewLimit, previewSource, providerRouteReady, questionTestSelection, reasonLabel, renderHistoryResult, renderQualityDetail, renderQualityRuns, renderRuleActivityContext, renderRuleRows, renderRunEvidence, renderSampleEvidence, ruleScopeDescription, ruleTargetType, sampleReachedOutputTokenLimit, statusTag, verdictTag } from '../plugin/ui/view.js';

const question = { id: 'logic-candy', title: '糖果逻辑测试', kind: 'logic', answer: '21', prompt: 'Only this exact prompt owns the reference answer.', version: 'v1' };
assert.deepEqual(questionTestSelection(question, question.prompt), { question_id: 'logic-candy' });
for (const prompt of [`${question.prompt} `, question.prompt.replace('exact', 'changed'), 'A different question']) {
  assert.deepEqual(questionTestSelection(question, prompt), { question_id: 'custom', prompt });
}
assert.deepEqual(questionTestSelection(undefined, 'My question'), { question_id: 'custom', prompt: 'My question' });

const fixedRule = { target_scope: 'single', object_types: ['oauth','provider'], target_object_type: 'provider', target_auth_index: 'saved-index',
  auth_id: 'codex:apikey:000000000001-2', provider: 'codex' };
const fixedRoute = { auth_id: fixedRule.auth_id, provider: 'codex', auth_index: 'saved-index', object_type: 'provider', is_provider: true, provider_family: 'codex', provider_name: '原供应商' };
const replacingFile = { auth_id: fixedRule.auth_id, provider: 'codex', auth_index: 'saved-index', object_type: 'oauth', email: 'replacement@example.test' };
assert.equal(ruleTargetType({ ...replacingFile, auth_id: 'saved-file.json' }), 'oauth');
assert.equal(ruleTargetType(fixedRoute), 'provider');
for (const unverified of [
  replacingFile, { ...fixedRoute, auth_id: 'claude:apikey:000000000001' }, { ...fixedRoute, auth_id: 'file.json' },
  { ...fixedRoute, auth_id: 'openai-compatibility:codex:000000000001' }, { ...fixedRoute, auth_id: 'codex:apikey:000000000001-0' },
  { ...replacingFile, object_type: 'unknown' }, { ...replacingFile, object_type: undefined },
  { ...replacingFile, type: 'config_api_key' }, { ...replacingFile, auth_index: '' },
  { ...fixedRoute, provider_family: 'openai-compatibility', provider_name: 'Codex' },
  { ...fixedRoute, provider_family: 'claude' }, { ...fixedRoute, provider_family: undefined },
  { ...fixedRoute, object_type: 'oauth' }, { ...fixedRoute, reasons: ['identity_conflict'] },
  { ...fixedRoute, reasons: ['provider_route_unverified'] }, { ...fixedRoute, provider: 'other' },
]) assert.equal(ruleTargetType(unverified), 'unknown');
assert.match(ruleScopeDescription(fixedRule, [fixedRoute]), /原供应商/);
for (const directory of [[replacingFile], [], [{ ...fixedRoute, auth_index: 'new-index', provider_name: '替换名称' }]]) {
  const label = ruleScopeDescription(fixedRule, directory);
  assert(label.includes(fixedRule.auth_id)); assert.match(label, /供应商路由.*saved-index.*原绑定待核实/);
  assert.doesNotMatch(label, /replacement@example|替换名称/);
}
const oldUnclassified = { ...fixedRule, target_object_type: '' };
assert.match(ruleScopeDescription(oldUnclassified, []), /对象.*原绑定待核实/);

const waitingTimer = { id: 'fixture-rule', name: 'fixture', enabled: true, scheduling_enabled: true, timer_active: true,
  timer_wait_reason: '部分对象等待管理目录。', next_run_local: '2026-11-22T08:00:00+08:00', pending_schedule: { due: '2026-11-21T00:00:00Z' } };
const waitingRows = renderRuleRows([waitingTimer], [], { connected: true, targetsFresh: true });
assert.match(waitingRows, /部分对象等待管理目录/);
assert.match(waitingRows, /aria-checked="true"/);
const waitingDetails = renderRuleActivityContext(waitingTimer, id => id, {});
const due = new Date(waitingTimer.pending_schedule.due);
assert.match(waitingDetails, /待补检周期.*UTC/);
assert(waitingDetails.includes(due.toTimeString().slice(0, 8)));
assert.match(waitingRows, /调度时区.*下次 UTC\+08:00/);
const loginHold = renderRuleRows([{ ...waitingTimer, status: 'credential_write_unknown', timer_active: false }], [], { connected: true, targetsFresh: true });
assert.match(loginHold, /凭证写入待核对/);
assert.match(loginHold, /data-rule-run="fixture-rule" disabled/);

const run = {
  source: 'manual_test', status: 'completed', action_status: 'not_applicable', created_at: '2026-11-20T13:00:00Z',
  config: { models: ['example-model'], samples: 1, question, judge: { mode: 'manual' } },
  samples: [{ model: 'example-model', index: 0, execution_status: 'completed', quality_verdict: 'unknown', reason: 'manual assessment required', output: '<svg onload="alert(1)"></svg>', usage_known: false }],
};
const simple = renderRunEvidence(run);
const recordedPolicy = { code: 'error_policy_disabled', reason: 'CPA 注册目录缺少所选模型', model: 'old-model' };
const external = { auth_id: 'fake-active', credential_handling: 'disabled', error_policy_block: recordedPolicy, runtime_status: 'active', effective_available: true, models: ['example-model'] };
const manual = { manual: true };
const config = { auth_id: external.auth_id, models: ['example-model'] };
assert.equal(credentialBlock(config, [external], manual), '');
assert.match(credentialBlock({ ...config, models: ['old-model'] }, [external], manual), /当前目录没有所选模型 old-model/);
assert.match(credentialBlock(config, [{ ...external, retained_pause: true }], manual), /质量暂停/);
assert.match(credentialBlock(config, [{ ...external, runtime_status: 'disabled' }], manual), /已在 CPA 停用/);
assert.match(credentialBlock(config, [{ ...external, effective_available: false }], manual), /当前不可用/);
assert.equal(credentialBlock(config, [{ ...external, error_policy_block: null }], manual), '');
assert.equal(credentialBlock({ control_auth_id: external.auth_id }, [external], manual), '');
assert.equal(credentialBlock({ judge: { mode: 'llm', auth_id: external.auth_id } }, [external], manual), '');
assert.equal(credentialBlock(config, [external]), '');
const disabledFile = { ...external, object_type: 'oauth', provider: 'codex', auth_index: 'file-index',
  manual_disabled: true, runtime_status: 'disabled', effective_available: false, manual_probe_available: true, models: [] };
for (const handling of [{}, { credential_handling: 'disabled' }, { credential_handling: 'disabled', error_policy_block: recordedPolicy }]) {
  const file = { ...disabledFile, credential_handling: undefined, error_policy_block: undefined, ...handling };
  assert(manualDisabledProbe(file));
  assert(manualModelInput(file));
  assert.equal(credentialBlock(config, [file], manual), '');
  assert.notEqual(credentialBlock(config, [file]), '');
  assert.notEqual(credentialBlock({ control_auth_id: file.auth_id }, [file], manual), '');
}
for (const patch of [{ retained_pause: true }, { quality_paused: true }, { credential_handling: 'attention' },
  { handling_state_reason: '身份待核对' }, { reasons: ['identity_conflict'] }, { reasons: ['native_cooldown'] }, { manual_probe_available: false },
  { manual_probe_reason: '不支持此通道' }, { manual_probe_models: 'malformed' }]) {
  const held = { ...disabledFile, ...patch };
  assert(!manualDisabledProbe(held)); assert(!manualModelInput(held));
  assert.notEqual(credentialBlock(config, [held], manual), '');
}
const disabledProvider = { ...fixedRoute, manual_disabled: true, runtime_status: 'disabled', effective_available: false,
  manual_probe_available: true, manual_probe_models: ['route-alias'], models: ['business-model'] };
assert(manualDisabledProbe(disabledProvider));
assert.deepEqual(manualModels(disabledProvider), ['route-alias']);
assert(!manualModelInput(disabledProvider));
assert(!manualDisabledProbe({ ...disabledProvider, manual_probe_models: [] }));
const defaultMappedRoute = { ...disabledProvider, provider_probe_reason: '此提供商没有可核实的配置模型映射。' };
assert.equal(credentialBlock({ auth_id: defaultMappedRoute.auth_id, models: ['route-alias'] }, [defaultMappedRoute], manual), '');
assert.equal(credentialBlock({ auth_id: defaultMappedRoute.auth_id }, [defaultMappedRoute]), defaultMappedRoute.provider_probe_reason);
assert(manualDisabledProbe({ ...disabledFile, runtime_status: 'active' }));
const registered = { ...external, auth_id: fixedRoute.auth_id, is_provider: true, provider: 'codex', provider_family: 'codex', object_type: 'provider', auth_index: 'provider-route', runtime_status: 'registered' };
const providerConfig = { ...config, auth_id: registered.auth_id };
assert(providerRouteReady(registered));
assert.equal(credentialBlock(providerConfig, [registered], manual), '');
assert.equal(credentialBlock({ control_auth_id: registered.auth_id }, [registered]), '');
const probeReason = 'CPA 未提供可核实的供应商配置版本。';
for (const manual_disabled of [false, true]) {
  const blockedRoute = { ...registered, provider_probe_reason: probeReason, manual_disabled };
  assert.equal(ruleTargetType(blockedRoute), 'provider');
  assert.equal(providerRouteReady(blockedRoute), false);
  assert.equal(credentialBlock(providerConfig, [blockedRoute], manual), probeReason);
}
assert.equal(providerRouteReady(undefined), false);
for (const patch of [{ manual_disabled: true }, { runtime_status: 'disabled' }, { effective_available: false }, { retained_pause: true }]) {
  assert.equal(providerRouteReady({ ...registered, ...patch }), false);
  assert.notEqual(credentialBlock(providerConfig, [{ ...registered, ...patch }], manual), '');
}
assert.notEqual(credentialBlock(providerConfig, [{ ...registered, credential_handling: 'attention' }], manual), '');
assert.equal(credentialBlock(config, [{ ...external, handling_state_reason: 'CPA 管理连接不可用' }], manual), 'CPA 管理连接不可用');
const disposition = { action_id: 'fake-action', auth_id: 'fake-current', state: 'disabled', rule_id: 'answer-rule', answer_owner_rule_id: 'answer-rule',
  error_source: { rule_id: 'error-rule', condition: 'unauthorized', model: 'example-model' } };
const handlingView = record => renderRuleActivityContext({ id: 'answer-rule', handling: [record] }, id => id, { handlingOpen: true, canAcknowledge: true });
assert.match(handlingView(disposition), /错误来源规则 error-rule.*答错恢复归属 answer-rule/);
assert.match(handlingView(disposition), /触发模型 example-model/);
assert.match(handlingView(disposition), /退出答题和恢复复检/);
assert.doesNotMatch(handlingView(disposition), /data-handling-ack/);
assert.match(handlingView({ ...disposition, state: 'attention' }), /data-handling-ack/);
for (const state of ['disable_pending','delete_pending','restore_pending','entry_missing','precondition_failed','future_state'])
  assert.doesNotMatch(handlingView({...disposition,state}), /data-handling-ack/);
assert.match(handlingView({...disposition,state:'attention',can_acknowledge:false}), /data-handling-ack=[^>]+disabled/);
assert.match(handlingView({...disposition,state:'attention',can_acknowledge:true,acknowledge_group_size:2}), /2 条成员关联，核对将覆盖整组/);
assert.match(handlingView({...disposition,state:'attention',auth_id:'codex:apikey:012345abcdef'}), /旧记录未标明组范围/);
const originalIdentity = renderRuleActivityContext({id:'answer-rule',handling:[{...disposition,email:''}]}, () => 'new-directory@example.test', {handlingOpen:true,canAcknowledge:true});
assert.match(originalIdentity,/fake-current · 当前目录：new-directory@example.test/);
assert.match(handlingView({ ...disposition, state: 'externally_enabled' }), /本次处置关联已结束/);
for (const state of ['disabled','attention']) {
  const historical = handlingView({...disposition,operation:'pause_credential',state,can_acknowledge:true});
  assert.match(historical,/历史独立质量暂停归属已保留/);
  assert.doesNotMatch(historical,/答错恢复归属|已记录答错停用|手动启用后|data-handling-ack/);
}
assert.doesNotMatch(handlingView({ ...disposition, answer_owner_rule_id: '', rule_id: 'error-rule' }), /答错恢复归属/);
assert.match(handlingView({ ...disposition, error_source: {rule_id:'error-rule',condition:'model_unsupported',model:'missing-model',catalog_missing:true} }), /CPA 注册目录缺少 missing-model/);
assert.doesNotMatch(handlingView({ ...disposition, error_source: {rule_id:'<script>rule</script>',condition:'unauthorized',model:'<img src=x>'} }), /<script>|<img src=x>/);
const blockedHistory = { ...run, status: 'blocked', samples: [], error: 'blocked: credential already disabled by error policy' };
const blockedSummary = renderRunEvidence(blockedHistory).metaHTML;
assert.match(blockedSummary, /当前凭证状态尚未确认，无法开始智商测试。请刷新后重试。/);
assert.doesNotMatch(blockedSummary, /blocked|credential already disabled|错误策略|质量运维|处置/);
assert.equal(blockedHistory.error, 'blocked: credential already disabled by error policy');
for (const [answer_match, individual, overall] of [['correct', '答案正确', '正确'], ['incorrect', '答案错误', '错误'], ['unknown', '未判定', '未判定']]) {
  const one = renderRunEvidence({ ...run, samples: [{ ...run.samples[0], output: '29', answer_match }] });
  assert(one.samplesHTML.includes(`data-verdict="${answer_match}"`));
  assert(one.samplesHTML.includes('>' + individual + '<'));
  assert(one.conditionsHTML.includes('>' + overall + '<'));
  assert.doesNotMatch(one.metaHTML, />已完成<|>正确<|>错误<|>未判定</);
  assert.equal(one.samplesHTML.includes('<dt>标准答案</dt><dd>21</dd>'), answer_match === 'incorrect');
}
const wrongSample = { ...run.samples[0], output: '29', answer_match: 'incorrect' };
for (const sample of [{ ...wrongSample, review: 'unknown' }, { ...wrongSample, execution_status: 'failed' }]) {
  assert.doesNotMatch(renderRunEvidence({ ...run, samples: [sample] }).samplesHTML, /class="answer-reference"/);
}
const customConfig = { ...run.config, question: { ...question, kind: 'custom' } };
assert.doesNotMatch(renderRunEvidence({ ...run, config: customConfig, samples: [wrongSample] }).samplesHTML, /class="answer-reference"/);
assert.equal(simple.completed, 1);
assert.equal(simple.planned, 1);
assert.match(simple.metaHTML, /<h3[^>]*>糖果逻辑测试<\/h3>/);
assert.match(simple.metaHTML, />example-model</);
assert.match(simple.metaHTML, /<time datetime="2026-11-20T13:00:00Z">/);
assert.match(simple.samplesHTML, />模型回答</);
assert.doesNotMatch(simple.samplesHTML, /class="sample-number"/);
assert.doesNotMatch(renderRunEvidence({ ...run, created_at: undefined }).metaHTML, /<time/);
assert.doesNotMatch(simple.metaHTML, /无法判断|动作：/);
assert.doesNotMatch(simple.samplesHTML, /sample-state-label|需要人工评审|data-review-sample/);
assert.match(simple.samplesHTML, /&lt;svg onload=&quot;alert\(1\)&quot;&gt;/);
assert.doesNotMatch(simple.samplesHTML, /<svg onload/);
assert.doesNotMatch(simple.samplesHTML, /data-inline-preview|data-preview-sample/, 'An empty SVG tag is not a drawing');

const visualOutput = '<!doctype html><html><body><svg viewBox="0 0 10 10"><circle r="4"/></svg>';
const visualRun = { ...run, config: { ...run.config, question_id: 'visual-pelican-html', question: { id: 'visual-pelican-html', kind: 'visual' } },
  answer_preview: { model: 'example-model', index: 0, kind: 'html' } };
const visualIssues = [
  ['response limit exceeded', '响应数据超过采集上限，本次接收已停止。'],
  ['output limit exceeded', '回答正文超过输出上限，本次接收已停止。'],
  ['response answer limit exceeded', '回答正文超过输出上限，本次接收已停止。'],
  ['response frame limit exceeded', '单个响应帧超过采集上限，本次接收已停止。'],
  ['response transport limit exceeded', '流式响应累计数据超过传输上限，本次接收已停止。'],
  ['context deadline exceeded', '请求超时，本次接收已停止。'],
  ['host.model.stream_read: context deadline exceeded', '请求超时，本次接收已停止。'],
  ['read tcp 127.0.0.1:1234: i/o timeout', '请求超时，本次接收已停止。'],
];
for (const [error, explanation] of visualIssues) {
  const sample = { ...run.samples[0], execution_status: 'failed', error, output: visualOutput };
  const record = { ...visualRun, samples: [sample] }, original = JSON.stringify(record);
  const rendered = renderRunEvidence(record), evidence = renderSampleEvidence(sample, true);
  assert(rendered.samplesHTML.includes(explanation), error);
  assert(evidence.includes(explanation), error);
  assert.match(rendered.samplesHTML, /放大部分作品/);
  assert.match(rendered.samplesHTML, /data-inline-preview="0"/);
  assert.doesNotMatch(rendered.samplesHTML, /当前为已接收的部分内容|请求输出上限/);
  assert.match(renderHistoryResult(record), /HTML 部分作品/);
  assert.doesNotMatch(renderHistoryResult(record), /history-score/);
  if (error.includes('limit exceeded')) assert.doesNotMatch(rendered.samplesHTML, /超时|token 上限/);
  assert.equal(JSON.stringify(record), original, 'Error explanations must preserve stored evidence');
}
for (const [reason, explanation, forbidden] of [
  ['response output token limit reached', '回答达到输出 token 上限，未能完整生成。', /超时/],
  ['missing or truncated completion', '回答未完整结束或已截断，不作为答题质量失败证据', /token 上限|超时/],
]) {
  const sample = { ...run.samples[0], execution_status: 'incomplete', reason, output: visualOutput };
  const configured = { ...visualRun, config: { ...visualRun.config, parameters: { max_tokens: 2048 } }, samples: [sample] };
  const rendered = renderRunEvidence(configured);
  assert.equal(rendered.samplesHTML.match(/<p class="sample-reason"[^>]*>([^<]*)<\/p>/)?.[1], explanation);
  assert.equal(rendered.samplesHTML.includes('<dt>请求输出上限</dt><dd>2,048 token</dd>'), reason === 'response output token limit reached');
  assert.match(rendered.samplesHTML, /回答不完整/);
  assert.match(rendered.samplesHTML, /放大部分作品/);
  assert.match(rendered.samplesHTML, /查看原文/);
  assert.match(rendered.samplesHTML, /data-inline-preview="0"/);
  assert.doesNotMatch(rendered.samplesHTML, forbidden);
  for (const max_tokens of [undefined, 0]) {
    const historical = { ...configured, config: { ...configured.config, parameters: { max_tokens } } };
    assert.doesNotMatch(renderRunEvidence(historical).samplesHTML, /请求输出上限/);
  }
}
const undiagnosed = { ...run.samples[0], execution_status: 'incomplete', reason: '', output: visualOutput };
assert.match(renderRunEvidence({ ...visualRun, samples: [undiagnosed] }).samplesHTML, /当前为已接收的部分内容，作品可能不完整/);
const tokenStop = { execution_status: 'incomplete', reason: 'response output token limit reached' };
assert(sampleReachedOutputTokenLimit(tokenStop));
assert(sampleReachedOutputTokenLimit({ execution_status: 'failed', error: tokenStop.reason }));
for (const sample of [null, undiagnosed, { ...tokenStop, execution_status: 'running' }, { ...tokenStop, execution_status: 'completed' },
  { ...tokenStop, error: 'response frame limit exceeded' }, { ...tokenStop, reason: 'missing or truncated completion' }]) {
  assert.equal(sampleReachedOutputTokenLimit(sample), false);
}
for (const execution_status of ['empty', 'failed', 'running']) {
  const rendered = renderRunEvidence({ ...visualRun, samples: [{ ...run.samples[0], execution_status, output: '' }] });
  assert.doesNotMatch(rendered.samplesHTML, /data-preview-sample/);
  assert.match(rendered.samplesHTML, execution_status === 'running' ? /正在等待模型返回内容/ : /本次没有返回回答正文/);
}
const completedVisual = { ...visualRun, samples: [{ ...run.samples[0], output: visualOutput }] };
assert.match(renderRunEvidence(completedVisual).samplesHTML, /未判定/);
assert.doesNotMatch(renderRunEvidence(completedVisual).samplesHTML, /预览部分|当前为已接收/);
assert.match(renderHistoryResult(completedVisual), /HTML 作品/);
assert.equal(reasonLabel('Possible timeout reported by the model'), 'Possible timeout reported by the model');

// Drawing detection is independent from question type and keeps the source untouched.
for (const value of ['', 'A plain answer.', 'Explain <svg> and <html> tags.', '&lt;svg&gt;', '<svg></svg>', '```javascript\nconst markup = "<svg viewBox=\"0 0 10 10\"></svg>";\n```']) {
  assert.equal(previewSource(value), null, value);
}
const standaloneSVG = '<svg viewBox="0 0 10 10"><circle r="4"/></svg>';
for (const value of [standaloneSVG, '```svg\n' + standaloneSVG + '\n```', '<?xml version="1.0"?>\n' + standaloneSVG]) {
  assert.deepEqual(previewSource(value), { kind: 'svg', source: standaloneSVG });
}
assert.deepEqual(previewSource('<style>circle{fill:red}</style>' + standaloneSVG), { kind: 'html', source: '<style>circle{fill:red}</style>' + standaloneSVG });
const svgWithStyles = standaloneSVG + '\n<style>@keyframes pulse{to{opacity:.5}}</style>\n<style>circle{animation:pulse 1s infinite alternate}</style>';
assert.deepEqual(previewSource(svgWithStyles + '\nEnd of answer.'), { kind: 'html', source: svgWithStyles });
const scene = [
  '<figure class="scene">',
  '<style>@keyframes turn{to{transform:rotate(1turn)}} .scene #wheel{animation:turn 2s linear infinite}</style>',
  '<svg viewBox="0 0 10 10"><circle id="wheel" r="3"/></svg>',
  '<figcaption>One complete turn</figcaption>',
  '</figure>',
].join('\n');
for (const output of [scene, '~~~html\n' + scene + '\n~~~', 'Scene follows.\n' + scene + '\nEnd of answer.']) {
  assert.deepEqual(previewSource(output), { kind: 'html', source: scene }, 'Keep the HTML wrapper, CSS and caption');
}
const styledFragment = '<style>.panel { color: teal }</style>\n<main class="panel">\n' + standaloneSVG + '\n</main>';
assert.deepEqual(previewSource(styledFragment), { kind: 'html', source: styledFragment });
const closedFragment = '<section><header>Clock</header><p>Round one</p></section>';
assert.deepEqual(previewSource(closedFragment), { kind: 'html', source: closedFragment });
const cssScene = '<style>@keyframes swing{to{transform:rotate(10deg)}} .sail{animation:swing 2s infinite}</style>\n<div class="sail">Boat</div>';
assert.deepEqual(previewSource('Scene follows.\n' + cssScene + '\nEnd of answer.'), { kind: 'html', source: cssScene });
assert.equal(previewSource('```html\n' + visualOutput)?.source, visualOutput, 'A truncated fenced HTML answer remains identifiable');
const completedMarkup = renderRunEvidence(completedVisual).samplesHTML;
assert.match(completedMarkup, /<iframe[^>]*data-inline-preview="0"[^>]*data-part="preview"[^>]*sandbox=""[^>]*referrerpolicy="no-referrer"/);
assert.doesNotMatch(completedMarkup, /<iframe[^>]*(?:inert|srcdoc|allow-scripts|allow-same-origin)/);
assert.match(completedMarkup, /<details[^>]*data-source-sample="0"[^>]*><summary>查看原文<\/summary>/);
assert.doesNotMatch(completedMarkup, /<details[^>]*data-source-sample="0"[^>]*\bopen/);
assert.match(completedMarkup, /放大作品/);
assert.doesNotMatch(completedMarkup, /data-expand-sample/);
const tooLarge = '<html><body>' + 'x'.repeat(previewLimit) + '</body></html>';
const tooLargeMarkup = renderRunEvidence({ ...completedVisual, samples: [{ ...completedVisual.samples[0], output: tooLarge }] }).samplesHTML;
assert.doesNotMatch(tooLargeMarkup, /data-inline-preview|data-preview-sample/);
assert.match(tooLargeMarkup, /1 MiB/);
assert(tooLargeMarkup.includes('&lt;html&gt;&lt;body&gt;' + 'x'.repeat(previewLimit)));
const contentBytes = previewLimit - '<div></div>'.length;
const fullPreview = '<div>' + '鹈'.repeat(Math.floor(contentBytes / 3)) + 'x'.repeat(contentBytes % 3) + '</div>';
assert.equal(Buffer.byteLength(fullPreview), previewLimit);
for (const [output, allowed] of [[fullPreview, true], [fullPreview.replace('</div>', 'x</div>'), false]]) {
  const card = renderRunEvidence({ ...completedVisual, samples: [{ ...completedVisual.samples[0], output }] }).samplesHTML;
  assert.equal(card.includes('data-inline-preview'), allowed);
  assert.equal(card.includes('data-preview-sample'), allowed);
}
const mixedMarkup = renderRunEvidence({ ...completedVisual, config: { ...completedVisual.config, samples: 3 }, samples: [
  completedVisual.samples[0], { ...completedVisual.samples[0], index: 1, output: 'Plain second sample' },
  { ...completedVisual.samples[0], index: 2, output: standaloneSVG, execution_status: 'incomplete' },
] }).samplesHTML;
assert.deepEqual([...mixedMarkup.matchAll(/data-inline-preview="(\d+)"/g)].map(match => match[1]), ['0', '2']);
assert.deepEqual([...mixedMarkup.matchAll(/data-source-sample="(\d+)"/g)].map(match => match[1]), ['0', '2']);
assert.match(mixedMarkup, /Plain second sample/);

const scheduled = renderRunEvidence({ ...run, source: 'scheduled_probe' });
assert.match(scheduled.metaHTML, /无法判断/);
assert.match(scheduled.samplesHTML, /sample-state-label/);
assert.match(scheduled.samplesHTML, /data-review-sample/);
const partial = renderRunEvidence({...run, source:'scheduled_probe', action_status:'insufficient_evidence',
  config:{...run.config, samples:2}, samples:[{...run.samples[0], comparable:false, quality_verdict:'correct'}]});
assert.match(partial.metaHTML, /正确 1/);
assert.match(partial.metaHTML, /1 \/ 2 样本已结束/);
assert.match(partial.metaHTML, /整轮判定依据不足，未处理凭证/);
assert.doesNotMatch(partial.samplesHTML, /证据不足/);

const truncatedRun = { ...run, source: 'scheduled_probe', action_status: 'insufficient_evidence',
  config: { ...run.config, models: ['gpt-6.1-sol'], judge: { mode: 'deterministic' }, parameters: { max_tokens: 1024 } },
  samples: [{ model: 'gpt-6.1-sol', index: 0, execution_status: 'incomplete', quality_verdict: 'unknown',
    reason: 'response output token limit reached', output: '', usage: { output_tokens: 1024 } }],
};
const gaps = record => renderQualityDetail(record, []).match(/<section class="quality-evidence-gaps"[\s\S]*?<\/section>/)?.[0] || '';
assert.match(gaps(truncatedRun), /gpt-6\.1-sol · 样本 1[\s\S]*已用 1024，请求上限 1024 token[\s\S]*未收到回答正文/);
assert.equal(gaps({ ...truncatedRun, action_status: 'observe_only' }), '');
const mixedGaps = gaps({ ...truncatedRun, config: { ...truncatedRun.config, samples: 3 }, samples: [
  { model: 'gpt-6.1-sol', index: 0, execution_status: 'completed', quality_verdict: 'correct' },
  { model: 'gpt-6.1-sol', index: 2, execution_status: 'completed', quality_verdict: 'unknown', reason: '<invalid>' },
] });
assert.match(mixedGaps, /样本 3[\s\S]*&lt;invalid&gt;/);
assert.match(mixedGaps, /样本 2[\s\S]*缺少这份计划样本/);
assert.doesNotMatch(mixedGaps, /样本 1|<invalid>/);
assert.doesNotMatch(gaps({ ...truncatedRun, samples: [], pruned_samples: 1 }), /缺少这份计划样本/);
const routedSample = { ...truncatedRun.samples[0], reason: 'exact answer', execution_status: 'completed',
  quality_verdict: 'correct', comparable: false, evidence: { verified: false, path: 'provider_config_probe',
    requested_model: 'gpt-6.1-sol', resolved_model: 'gpt-6.1-sol', auth_id: 'fake-route', payload_fingerprint: 'fixture' } };
const routedRun = { ...truncatedRun, config: { ...truncatedRun.config, samples: 2, auth_id: 'fake-route',
  managed_probe: { provider_mechanism: 'excluded_models' } }, samples: [routedSample] };
assert.doesNotMatch(gaps(routedRun), /样本 1/);
assert.match(gaps({ ...routedRun, samples: [{ ...routedSample, evidence: { ...routedSample.evidence, conditions_changed: true } }] }),
  /样本 1[\s\S]*执行条件在探测期间发生变化/);

// A provider flag identifies the run, not the rule's permission to act or restore.
const managedProviderRun = { ...run, id: 'provider-round', source: 'scheduled_probe', action_status: 'observe_only',
  config: { ...run.config, auth_id: 'fake-provider', provider: 'codex', provider_name: 'Synthetic provider', subject_auth_index: 'fake-route',
    provider_observation: true, managed_probe: { provider_mechanism: 'excluded_models' }, rule_id: 'provider-rule', rule_revision: 7,
    judge: { mode: 'deterministic' } },
  samples: [{ ...run.samples[0], quality_verdict: 'correct', answer_match: 'correct', output: '21', evidence: { path: 'provider_config_probe' } }],
};

// Stored verdicts survive export, but an unsuccessful execution has no answer verdict.
for (const [execution_status, error, outcome, statusLabel, upstream_condition] of [
  ['completed', 'upstream HTTP 502', 'failed', '执行失败'],
  ['completed', '', 'failed', '执行失败', 'unauthorized'],
  ['refused', '', 'refused', '模型拒答'],
  ['skipped', 'route unavailable before request', 'skipped', '未执行'],
]) {
  for (const quality_verdict of ['correct', 'incorrect']) {
    const sample = Object.freeze({ ...managedProviderRun.samples[0], execution_status, error, quality_verdict, upstream_condition });
    const record = { ...managedProviderRun, samples: [sample] };
    assert.match(renderQualityRuns([record], []), new RegExp('data-outcome="' + outcome + '">' + statusLabel + ' 1'));
    const detail = renderQualityDetail(record, []);
    assert.match(detail, new RegExp('class="quality-sample-status" data-outcome="' + outcome + '"'));
    assert(detail.includes(statusLabel + ' 1'));
    if (upstream_condition) assert.match(detail, /上游 HTTP 401/);
    const evidence = renderSampleEvidence(sample);
    assert(evidence.includes('执行</span><span class="tag '));
    assert(evidence.includes('>' + statusLabel + '</span>'));
    assert.match(evidence, /答案<\/span><span class="tag neutral">无法判断</);
    assert(evidence.includes('&quot;quality_verdict&quot;: &quot;' + quality_verdict + '&quot;'));
    const manualEvidence = renderSampleEvidence(sample, true);
    assert.doesNotMatch(manualEvidence, /按本次题目的标准答案核对/);
    const manualStatus = manualEvidence.split('</div>')[0];
    assert(manualStatus.includes('>' + statusLabel + '</span>'));
    assert.doesNotMatch(manualStatus, /已完成|答案正确|答案错误/);
  }
}
// A run-level issue invalidates the whole-round score, while a sound sample remains judged.
for (const [error, explanation] of [
  ['token_budget_exhausted', '历史任务受当日 token 额度限制，这次模型调用未发出。'],
  ['budget_exhausted', '历史任务的调用预算不足，原记录未区分次数或 token 限额。'],
  ['storage_limit: retention or archival required', '插件存储达到容量上限，后续调用已停止。已记录的样本可在历史中查看，请清理或归档历史后再提交。'],
]) {
  const partial = { ...managedProviderRun, status: 'failed', error, config: { ...managedProviderRun.config, samples: 2 } };
  const manual = { ...partial, source: 'manual_test' };
  const surfaces = [renderQualityRuns([partial], []), renderQualityDetail(partial, []), renderRunEvidence(partial).metaHTML,
    renderRunEvidence(manual).metaHTML, renderHistoryResult(manual)];
  for (const html of surfaces) {
    assert(html.includes(explanation), error);
    assert.doesNotMatch(html, /本轮未执行/);
  }
  assert.match(surfaces[0], /data-outcome="correct">答对 1/);
  assert.match(surfaces[1], /data-outcome="correct"/);
  assert.doesNotMatch(surfaces[0], /class="history-score"/);
  assert.match(surfaces[4], /答对 1/);
  assert.doesNotMatch(surfaces[4], /class="history-score"/);
}
for (const [reason, explanation] of [
  ['judge_token_budget_exhausted', '历史任务受当日 token 额度限制，独立判题调用未发出。'],
  ['judge budget exhausted', '历史任务的独立判题预算不足，具体限额未记录，无法判定。'],
]) {
  const sample = { ...managedProviderRun.samples[0], quality_verdict: 'unknown', reason };
  const rendered = renderSampleEvidence(sample).split('<details class="raw-evidence">')[0];
  assert(rendered.includes(explanation));
  assert.match(rendered, /已完成/);
  assert.match(rendered, /无法判断/);
}
for (const issue of [{ error: 'round read failed' }, { block_reason: 'identity_conflict' },
  { cancel_requested: true }, { upstream_condition: 'unauthorized' }]) {
  const value = { ...managedProviderRun, ...issue };
  assert.doesNotMatch(renderQualityRuns([value], []), /class="history-score"/);
  assert.match(renderQualityRuns([value], []), /data-outcome="correct">答对 1/);
  assert.match(renderQualityDetail(value, []), /class="quality-sample-status" data-outcome="correct"/);
  const manual = { ...run, ...issue, samples: value.samples };
  assert.doesNotMatch(renderHistoryResult(manual), /class="history-score"/);
  assert.match(renderRunEvidence(manual).conditionsHTML, /留存回答判定/);
}

// Each round owns its frozen identity; a current directory or another round cannot rename it.
const identityCompleted = { ...managedProviderRun, id: 'identity-completed', config: { ...managedProviderRun.config,
  auth_id: 'provider-a', subject_auth_index: 'route-a', provider_name: 'Frozen provider', parameters: { reasoning_effort: 'high' } } };
const identitySkipped = { ...identityCompleted, id: 'identity-skipped', status: 'skipped', samples: [],
  skip_detail: { auth_id: 'provider-a', email: '供应商 · Frozen provider · route-a', code: 'identity_unverified',
    reason: 'Synthetic scope identity was not verified for this round.' } };
const liveIdentity = id => id ? `UNRELATED CURRENT DIRECTORY ${id}` : '';
const absentBinding = { ...identitySkipped, config: { ...identitySkipped.config, provider_observation: false, provider_name: '', auth_id: 'saved-route', subject_auth_index: 'saved-index' },
  skip_detail: { auth_id: 'saved-route', code: 'provider_directory_unavailable', reason: '上游配置目录本轮未读到。' } };
for (const [kind, code, wanted, idLabel] of [
  ['provider', 'provider_directory_unavailable', '供应商路由 · saved-index', '路由 ID'],
  ['provider_group', 'provider_directory_unavailable', '供应商配置组 · saved-route', '配置组 ID'],
  ['', 'group_missing', '供应商配置组 · saved-route', '配置组 ID'],
  ['', 'provider_directory_unavailable', '对象 · saved-route', '对象 ID'],
  ['oauth', 'credential_missing', 'saved-route', '凭证 ID'],
]) {
  const value = { ...absentBinding, skip_detail: { ...absentBinding.skip_detail, code, ...(kind ? {object_type: kind} : {}) } };
  for (const html of [renderQualityRuns([value], []), renderQualityDetail(value, [])]) {
    assert(html.includes(`<bdi>${wanted}</bdi>`), 'Missing binding identity: ' + wanted);
    assert(!html.includes('Frozen provider'));
  }
  assert(renderRunEvidence(value).conditionsHTML.includes(`<dt>${idLabel}</dt><dd>saved-route</dd>`));
}
const unrelatedGroupDetail = { ...identityCompleted, samples: [], skip_detail: { auth_id: 'different-group', code: 'group_missing', object_type: 'provider_group' } };
assert(renderQualityDetail(unrelatedGroupDetail, []).includes('<bdi>供应商路由 · route-a</bdi>'));
const providerCatalogEvidence = { ...identityCompleted, samples: [],
  preflight_detail: { code: 'missing_model', model: 'absent', auth_id: identityCompleted.config.auth_id, reason: 'CPA 已核实该凭证没有注册所选模型。' },
  config: { ...identityCompleted.config, catalog_missing_model: 'absent' } };
for (const markup of [renderQualityRuns([providerCatalogEvidence], []), renderQualityDetail(providerCatalogEvidence, [])]) {
  assert(markup.includes('CPA 供应商路由模型目录') && !markup.includes('CPA 凭证模型目录'));
  assert(!markup.split('<details class="quality-detail-conditions"')[0].includes('该凭证没有注册所选模型'));
}
assert.equal(providerCatalogEvidence.preflight_detail.reason, 'CPA 已核实该凭证没有注册所选模型。');
const historicalDependencies = { ...identityCompleted, config: { ...identityCompleted.config,
  control_auth_id: 'old-control-id', judge: { mode: 'llm', auth_id: 'old-judge-id' } } };
const historicalConditions = renderRunEvidence(historicalDependencies, liveIdentity).conditionsHTML;
assert.match(historicalConditions, /<dt>对照凭证 ID<\/dt><dd>old-control-id<\/dd>/);
assert.match(historicalConditions, /<dt>判题凭证 ID<\/dt><dd>old-judge-id<\/dd>/);
assert.doesNotMatch(historicalConditions, /UNRELATED CURRENT DIRECTORY/);
for (const change of [
  { status: 'queued', samples: [] }, { status: 'blocked', samples: [], block_reason: 'budget_exhausted' },
  { pruned_samples: 1, samples: [] }, { samples: [{ ...identityCompleted.samples[0], evidence: {} }] },
  { samples: [{ ...identityCompleted.samples[0], evidence: { path: 'toString' } }] },
]) {
  const record = { ...identityCompleted, ...change, config: { ...identityCompleted.config, provider_name: '' } };
  const row = renderQualityRuns([record], []), detail = renderQualityDetail(record, []);
  for (const surface of [row, detail]) assert.doesNotMatch(surface, /CPA 原生路由|配置定向探测|\[native code\]/);
  if (!record.samples.length && !record.pruned_samples) {
    assert(row.includes('计划强度 high'));
    assert(renderRunEvidence(record).conditionsHTML.includes('计划思考强度'));
  }
}
function assertFrozenIdentity(value, label, supplier = true) {
  const original = JSON.stringify(value);
  const list = renderQualityRuns([value], [], liveIdentity), detail = renderQualityDetail(value, [], liveIdentity);
  const evidence = renderRunEvidence(value, liveIdentity);
  const title = supplier ? `供应商路由 · ${value.config.subject_auth_index || value.config.auth_id}` : label;
  assert.equal(frozenRunIdentity(value).label, label);
  assert.equal(frozenRunIdentity(value).supplier, supplier);
  assert.equal(list.match(/class="quality-run-open"[^>]*><bdi>(.*?)<\/bdi>/)?.[1], title, 'List identity');
  assert.equal(detail.match(/class="quality-detail-identity"[^>]*><strong><bdi>(.*?)<\/bdi>/)?.[1], title, 'Detail identity');
  assert(evidence.conditionsHTML.includes(`<dt>${supplier ? '目标供应商' : '目标凭证'}</dt><dd>${title}</dd>`), 'Frozen condition identity');
  const header = detail.match(/class="quality-detail-identity"[\s\S]*?<\/header>/)?.[0];
  assert(header.includes(value.config.auth_id === title ? `<bdi>${title}</bdi>` : `<code>${value.config.auth_id}</code>`), 'Full ID is available for every outcome');
  if (value.status === 'skipped') {
    assert.match(header, /范围调度准入/, 'An unexecuted round identifies the admission check that actually happened');
    assert.doesNotMatch(header, /CPA 原生路由|配置定向探测/, 'A skipped round cannot claim a model execution path');
  }
  assert(list.includes(`${value.status === 'skipped' ? '计划强度' : '请求强度'} high`), 'Skipped and executed rounds retain the correct meaning of frozen effort');
  for (const markup of [list, detail, evidence.conditionsHTML]) assert.doesNotMatch(markup, /UNRELATED CURRENT DIRECTORY/);
  const manual = renderRunEvidence({ ...value, source: 'manual_test', config: { ...value.config, judge: { mode: 'manual' } } }, liveIdentity);
  assert(manual.conditionsHTML.includes(`<dt>${supplier ? '供应商' : '凭证'}</dt><dd>${label}</dd>`), 'Manual history uses the same frozen identity');
  assert.equal(JSON.stringify(value), original, 'Display must not rewrite retained evidence');
  return list;
}
const standardProviderIdentity = 'Frozen provider · route-a';
const completedIdentityList = assertFrozenIdentity(identityCompleted, standardProviderIdentity);
const skippedIdentityList = assertFrozenIdentity(identitySkipped, standardProviderIdentity);
assert.match(completedIdentityList, /class="history-score" data-tone="good"/); assert.match(completedIdentityList, /1 \/ 1/);
assert.doesNotMatch(completedIdentityList, /未发起模型请求/);
assert.match(skippedIdentityList, /未执行/); assert.match(skippedIdentityList, /未发起模型请求/);
assert(skippedIdentityList.includes(identitySkipped.skip_detail.reason));
assert.doesNotMatch(skippedIdentityList, /class="history-score"/);
for (const provider_observation of [true, false]) {
  assertFrozenIdentity({ ...identitySkipped, config: { ...identitySkipped.config, provider_name: '', provider_observation } }, standardProviderIdentity);
}
assertFrozenIdentity({ ...identitySkipped, skip_detail: { ...identitySkipped.skip_detail, email: '供应商 · Different recorded name · route-a' } }, standardProviderIdentity);
assertFrozenIdentity({ ...identitySkipped, credential_email: '供应商 · Older recorded name · route-a',
  config: { ...identitySkipped.config, provider_name: '' } }, 'Older recorded name · route-a');
assertFrozenIdentity({ ...identitySkipped, config: { ...identitySkipped.config, provider_name: '', subject_auth_index: '' } }, '供应商 · Frozen provider · route-a');
assertFrozenIdentity({ ...identitySkipped, config: { ...identitySkipped.config, provider_name: '' },
  skip_detail: { ...identitySkipped.skip_detail, email: '供应商 · Another route name · route-b' } }, '供应商 · Another route name · route-b');
assertFrozenIdentity({ ...identitySkipped, config: { ...identitySkipped.config, provider_name: '' },
  skip_detail: { ...identitySkipped.skip_detail, email: '' } }, '供应商（名称未记录） · route-a');
assertFrozenIdentity({ ...identitySkipped, config: { ...identitySkipped.config, provider_name: '' },
  skip_detail: { ...identitySkipped.skip_detail, auth_id: 'other-provider' } }, '供应商（名称未记录） · route-a');
assertFrozenIdentity({ ...identityCompleted, config: { ...identityCompleted.config, subject_auth_index: '' } }, 'Frozen provider · provider-a');
const secondRoute = { ...identityCompleted, id: 'identity-other-route', config: { ...identityCompleted.config, auth_id: 'provider-b', subject_auth_index: 'route-b' } };
assertFrozenIdentity(secondRoute, 'Frozen provider · route-b');
const together = renderQualityRuns([identityCompleted, identitySkipped, secondRoute], [], liveIdentity);
assert.equal((together.match(/class="quality-run-row"/g) || []).length, 3, 'Same-object rounds remain separate records');
for (const id of [identityCompleted.id, identitySkipped.id, secondRoute.id]) assert.equal((together.match(new RegExp(`data-run="${id}"`, 'g')) || []).length, 1);
assert.equal((together.match(/<bdi>供应商路由 · route-a<\/bdi>/g) || []).length, 2);
assert.equal((together.match(/<bdi>供应商路由 · route-b<\/bdi>/g) || []).length, 1);
assert.doesNotMatch(together, /class="quality-run-auth-id"/, 'Two rounds of one auth ID do not create an identity conflict');
const collidingRoute = { ...identityCompleted, id: 'identity-index-collision', config: { ...identityCompleted.config, auth_id: 'provider-c' } };
const ambiguousList = renderQualityRuns([identityCompleted, identitySkipped, collidingRoute], [], liveIdentity);
assert.equal((ambiguousList.match(/class="quality-run-row"/g) || []).length, 3);
for (const id of ['provider-a', 'provider-c']) assert(ambiguousList.includes(`class="quality-run-auth-id">路由 ID ${id}<`), 'Identical route indexes with different auth IDs must be visibly distinguishable');
for (const value of [identityCompleted, identitySkipped]) {
  const account = { ...value, credential_email: 'frozen@example.test', config: { ...value.config,
    auth_id: 'account.json', subject_auth_index: 'account-index', provider_name: '', provider_observation: false },
    ...(value.skip_detail ? { skip_detail: { ...value.skip_detail, auth_id: 'account.json', email: 'frozen@example.test' } } : {}) };
  assertFrozenIdentity(account, 'frozen@example.test', false);
  assertFrozenIdentity({ ...account, credential_email: '', skip_detail: account.skip_detail ? { ...account.skip_detail, email: '' } : undefined }, 'account.json', false);
}

const providerRules = [{ id: 'provider-rule', name: 'Provider rule', revision: 7, action: 'disable_credential', auto_restore: true }];
function assertRunHandling(value, label) {
  const list = renderQualityRuns([value], providerRules), detail = renderQualityDetail(value, providerRules, id => id);
  assert.match(list, /<th scope="col">对象与规则<\/th>/);
  assert.match(list, /<th scope="col">本轮处置<\/th>/);
  assert.match(list, /class="quality-handling-cell" data-label="本轮处置"/);
  assert(list.includes(`data-handling="${value.action_status || ''}">${label}</span>`), `List handling: ${value.status}/${value.action_status}`);
  assert(detail.includes(`<dt>本轮处置</dt><dd>${label}</dd>`), `Detail handling: ${value.status}/${value.action_status}`);
  for (const markup of [list, detail, renderRunEvidence(value).metaHTML]) {
    assert.doesNotMatch(markup, /供应商仅观察/);
  }
  if (value.status !== 'skipped') assert(renderRunEvidence(value).metaHTML.includes(`本轮处置 · ${label}`));
}
for (const provider_observation of [true, false]) {
  for (const action_status of ['observe_only', 'provider_observation', 'not_applicable']) {
    const value = { ...managedProviderRun, action_status, config: { ...managedProviderRun.config, provider_observation } };
    assertRunHandling(value, '本轮未处置');
    for (const status of ['queued', 'running', 'cancelling']) assertRunHandling({ ...value, status }, '检测中，尚未处置');
    for (const status of ['failed', 'cancelled', 'blocked']) assertRunHandling({ ...value, status }, '本轮未处置');
    assertRunHandling({ ...value, status: 'skipped', samples: [], skip_detail: { code: 'provider_unavailable', reason: 'Synthetic route unavailable' } }, '本轮未执行，未处置');
  }
}
// Answer counts and a passing retained sample cannot establish whole-round or group permissions.
for (const change of [
  { samples: [] },
  { samples: [{ ...managedProviderRun.samples[0], quality_verdict: 'incorrect' }] },
  { samples: [{ ...managedProviderRun.samples[0], quality_verdict: 'unknown', review: 'correct' }] },
  { config: { ...managedProviderRun.config, samples: 2 } },
  { samples: [managedProviderRun.samples[0], managedProviderRun.samples[0]] },
  { pruned_samples: 1 },
]) assertRunHandling({ ...managedProviderRun, ...change }, '本轮未处置');
const errorSkippedProvider = { ...managedProviderRun, status: 'skipped', samples: [],
  skip_detail: { code: 'error_policy_disabled', reason: 'Synthetic previous upstream error' } };
assertRunHandling(errorSkippedProvider, '保持停用，本轮未改写');
assertRunHandling({ ...errorSkippedProvider, action_status: undefined }, '保持停用，本轮未改写');
assertRunHandling({ ...managedProviderRun, action_status: 'credential_suspended', config: { ...run.config, auth_id: 'fake-account' } }, 'CPA 已停用凭证');
assertRunHandling({ ...managedProviderRun, action_status: 'credential_suspended', config: { ...managedProviderRun.config, provider_name: '' } }, 'CPA 已停用');
for (const [action_status, label] of Object.entries({
  policy_check_pending: '正在核对处置条件', policy_check_interrupted: '处置核对已中断',
  credential_suspended: 'CPA 已停用', credential_removed: '已移除凭证', credential_restored: '整轮通过，已恢复',
  credential_kept_disabled: '保持停用', credential_action_attention: '凭证处置待核对',
  insufficient_evidence: '整轮判定依据不足，未处理凭证', catalog_action_unconfirmed: '目录或凭证资格未能再次确认，未执行处置',
  credential_changed: '凭证已变更，未处理', provider_config_conflict: '提供商配置已变化，本次写入已终止',
  disable_pending: '正在由 CPA 停用凭证', delete_pending: '正在移除凭证', restore_pending: '正在恢复凭证',
  future_action_result: 'future_action_result', '': '未记录处理结果',
})) {
  assertRunHandling({ ...managedProviderRun, action_status }, label);
  assertRunHandling({ ...errorSkippedProvider, action_status }, action_status ? label : '保持停用，本轮未改写');
}
for (const [credential_action, label] of Object.entries({ disable_credential: '停用结果待核对', delete_credential: '移除结果待核对', restore_credential: '恢复结果待核对', '': '处置结果待核对' })) {
  assertRunHandling({ ...managedProviderRun, action_status: 'credential_action_uncertain', credential_action }, label);
  assertRunHandling({ ...errorSkippedProvider, action_status: 'credential_action_uncertain', credential_action }, label);
}

// Duplicate and out-of-plan records stay readable without completing a missing position.
const duplicate = { ...run, config: { ...run.config, samples: 2 }, samples: [
  { ...run.samples[0], output: 'duplicate A', answer_match: 'correct' },
  { ...run.samples[0], output: 'duplicate B', answer_match: 'correct' },
] };
assert.match(renderRunEvidence(duplicate).conditionsHTML, /部分已判定/);
assert.doesNotMatch(renderHistoryResult(duplicate), /class="history-score"/, 'Repeated model/sample positions cannot complete the history score');
const endedSample = { ...run.samples[0], answer_match: 'correct' };
for (const status of ['running', 'cancelled', 'failed']) {
  assert.doesNotMatch(renderHistoryResult({ ...run, status, samples: [endedSample] }), /class="history-score"/, status);
}
const anomalous = renderRunEvidence({ ...duplicate, samples: [...duplicate.samples,
  { ...run.samples[0], model: 'other-model', output: 'unplanned model' },
  { ...run.samples[0], index: -1, output: 'negative index' },
  { ...run.samples[0], index: 4, output: 'out of range' },
  { ...run.samples[0], index: undefined, output: 'unspecified index' },
] });
assert.equal(anomalous.completed, 1);
assert.equal(anomalous.planned, 2);
for (const answer of ['duplicate A', 'duplicate B', 'unplanned model', 'negative index', 'out of range', 'unspecified index']) {
  assert(anomalous.samplesHTML.includes('>' + answer + '</pre>'));
}
assert.match(anomalous.samplesHTML, /回答缺失/);
const trimmed = { ...run, source: 'scheduled_probe', pruned_samples: 1,
  config: { ...run.config, samples: 3 }, samples: [{ ...run.samples[0], index: 1 }],
  pruned_sample_slots: [{ model: 'example-model', index: 2 }],
};
const knownSlots = renderRunEvidence(trimmed);
assert.match(knownSlots.samplesHTML, /样本 1<\/span><\/h4><span class="tag warn">样本缺失/);
assert.match(knownSlots.samplesHTML, /样本 3<\/span><\/h4><span class="tag neutral">历史已裁剪/);
const partiallyKnown = renderRunEvidence({ ...trimmed, pruned_samples: 2 });
assert.match(partiallyKnown.samplesHTML, /样本 1<\/span><\/h4><span class="tag neutral">无留存回答/);
assert.match(partiallyKnown.samplesHTML, /样本 3<\/span><\/h4><span class="tag neutral">历史已裁剪/);

const failed = renderRunEvidence({ ...run, status: 'failed', error: 'network unavailable', samples: [{ ...run.samples[0], execution_status: 'failed', output: '', error: 'upstream disconnected' }] });
for (const count of [65, Number.MAX_SAFE_INTEGER]) {
  const last = { ...run.samples[0], index: count - 1, output: 'last synthetic answer' };
  const large = { ...run, config: { ...run.config, models: [last.model], samples: count }, samples: [last] };
  const first = renderRunEvidence(large);
  assert.equal(first.planned, count);
  assert((first.samplesHTML.match(/<article class="sample/g) || []).length <= 16, 'Render only the visible sample page');
  assert(!first.samplesHTML.includes('last synthetic answer'));
  const end = renderRunEvidence(large, { sampleOffset: count - 1 });
  assert(end.samplesHTML.includes('last synthetic answer'));
  assert(end.samplesHTML.includes('data-copy-sample="0"'), 'Display ordinals are independent of retained record indices');
}
assert.match(failed.metaHTML, /network unavailable/);
assert.match(failed.samplesHTML, /upstream disconnected/);
assert.match(failed.samplesHTML, /执行失败/);
assert.match(failed.metaHTML, />执行失败</);
assert.doesNotMatch(failed.metaHTML, /错误 1/);
const mixed = renderRunEvidence({ ...run, samples: [
  { ...run.samples[0], answer_match: 'correct' },
  { ...run.samples[0], index: 1, answer_match: 'incorrect' },
  { ...run.samples[0], index: 2, review: 'unknown', answer_match: 'correct' },
  { ...run.samples[0], index: 3, quality_verdict: 'incorrect', answer_match: 'correct' },
  { ...run.samples[0], index: 4, review: 'correct', quality_verdict: 'incorrect' },
] });
assert.match(mixed.conditionsHTML, />部分正确</);
assert.doesNotMatch(mixed.metaHTML, /部分正确/);
assert.doesNotMatch(mixed.metaHTML, /(正确|错误|未判定)\s*\d/);
assert.match(mixed.samplesHTML, />答案正确</);
assert.match(mixed.samplesHTML, />答案错误</);
assert.match(mixed.samplesHTML, />回答 2</);
for (const reason of ['cancelled', 'context canceled']) assert.equal(reasonLabel(reason), '测试已取消');
assert.equal(reasonLabel('unmapped upstream error'), 'unmapped upstream error');
assert.equal(auditLabel('credential_external_enable'), '已识别 CPA 人工启用');
assert.equal(auditLabel('credential_external_change'), '已识别 CPA 当前凭证变更');
const cancelledSample = { ...run.samples[0], execution_status: 'cancelled', error: 'context canceled', output: '' };
const cancelled = renderRunEvidence({ ...run, status: 'cancelled', samples: [cancelledSample] });
assert.match(cancelled.samplesHTML, /测试已取消/);
assert.equal(cancelledSample.error, 'context canceled');
for (const status of ['completed', 'complete', 'success', 'succeeded', 'released']) {
  assert.doesNotMatch(statusTag(status), /tag good/, 'Execution completion and owned release must not imply correct quality or full availability');
}
assert.match(verdictTag('correct'), /tag good/, 'Only an explicitly correct verdict uses the quality success color');
console.log('Question test prompt binding, manual result presentation, escaping and rule-view compatibility passed.');
