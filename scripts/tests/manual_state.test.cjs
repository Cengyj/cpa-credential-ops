const test = require('node:test');
const assert = require('node:assert/strict');
const api = import('../../plugin/ui/manual-state.js');
const model = 'gpt-6.3-astra';
const target = { auth_id:'item', auth_index:'slot', object_type:'oauth', identity_version:'version-1',
  provider:'codex', runtime_status:'active', effective_available:true, models:[model] };

test('a draft cannot silently acquire or lose a newly required identity version', async () => {
  const { manualBinding, manualBindingProblem } = await api;
  const unversioned = { ...target, identity_version:'' };
  assert.equal(manualBindingProblem(manualBinding(unversioned), unversioned), '');
  assert.equal(manualBindingProblem(manualBinding(target), target), '');
  assert.match(manualBindingProblem(manualBinding(unversioned), target), /身份已变化/);
  assert.match(manualBindingProblem(manualBinding(target), unversioned), /身份已变化/);
  assert.match(manualBindingProblem({ ...manualBinding(target), identity_version:'v2' }, target), /身份已变化/);
});

test('a retained disabled plan has a read-only path, never execution authority', async () => {
  const { manualDecision, manualBinding } = await api;
  const plan = { ...manualBinding(target), models:[model], parameters:{reasoning_effort:'high'} };
  const disabled = { ...target, manual_disabled:true, runtime_status:'disabled', effective_available:false, models:[] };
  function inspect(change, verified = false) {
    const row = { ...disabled, ...change };
    return manualDecision(plan, {target:row, targets:[row], connected:true, questionsReady:true,
      providerVerified:true, fresh:true, backendState:'ready', retainedModel:model, verified});
  }
  assert.deepEqual(inspect({}), {blocked:'目标凭证已在 CPA 停用，当前无法核实定向测试能力。', refreshable:true,
    modelNote:'当前缓存未提供此模型，开始测试时将刷新核对。'});
  for (const patch of [{manual_probe_available:false}, {manual_probe_reason:'blocked'}, {quality_paused:true}, {retained_pause:true},
    {auth_index:'other'}, {identity_version:'other'}, {identity_version:undefined}, {reasons:['identity_conflict']},
    {credential_handling:'attention'}, {reasons:['native_cooldown']}]) {
    assert.equal(inspect(patch).refreshable, false);
    assert(inspect(patch, true).blocked);
  }
  assert(inspect({}, true).blocked);
  assert.equal(inspect({}, true).refreshable, false);
  assert.equal(inspect({manual_probe_available:true,manual_probe_models:[model]}, true).blocked,'');
});

test('OAuth modes require the exact identity, model and explicit capability', async () => {
  const {availableReasoningLevels: levels} = await api;
  const options = (metadata, overrides={}) => [...levels({...target, reasoning:{[model]:metadata}, ...overrides}, model)];
  for (const value of [null, undefined, {}, {levels:[]}, {levels:['disabled','persistent']}, {levels:['future'],max:512}]) {
    assert.deepEqual(options(value),[]);
  }
  assert.deepEqual(options({modes:['persistent']}),['persistent']);
  assert.deepEqual(options({modes:['persistent']},{provider:'other'}),[]);
  assert.deepEqual(options({modes:['persistent']},{object_type:'unknown'}),[]);
  assert.deepEqual(options({max:512,zero_allowed:true,dynamic_allowed:true}),['minimal','low','medium','high','xhigh','max','none','auto']);
  assert.deepEqual(options({levels:['high','max'],modes:['persistent']}),['high','max','persistent']);
  assert.deepEqual(options({levels:['none'],zero_allowed:false,dynamic_allowed:false}),['none']);
  assert.deepEqual(options({levels:['invalid'],zero_allowed:'false',dynamic_allowed:'true'}),[]);
  assert.deepEqual([...levels({...target,reasoning:{}},model)],[]);
});

test('browser catalog fills only missing ordinary levels for exact, registered Codex OAuth models', async () => {
  const { withOAuthReasoning, availableReasoningLevels: levels, manualDecision, manualBinding } = await api;
  const rows = [
    { ...target, models:[model,'known','plain','other','prefix/'+model,'budget','future','duplicate'],
      reasoning:{known:{levels:['low']},plain:null} },
    { ...target, auth_id:'second', auth_index:'slot-2', runtime_status:'error', reasoning:{} },
    { ...target, provider:'other' }, { ...target, object_type:'unknown' }, { ...target, reasons:['identity_conflict'] },
    { ...target, manual_disabled:true, runtime_status:'disabled', manual_probe_available:true, manual_probe_models:[model] },
    { ...target, is_provider:true, object_type:'provider', provider_family:'codex', auth_id:'codex:apikey:123456789abc' },
  ];
  const original = structuredClone(rows);
  let reads = 0;
  const enriched = await withOAuthReasoning(rows, async () => {
    reads++;
    return {channel:'codex',models:[
      {id:model,thinking:{levels:[' LOW ','high','max','persistent'],modes:['persistent','ultra'],ignored:'private'}},
      {id:'known',thinking:{levels:['high']}}, {id:'plain',thinking:{levels:['high']}}, {id:'other'},
      {id:'unregistered',thinking:{levels:['high']}}, {id:'budget',thinking:{max:2048,zero_allowed:true,dynamic_allowed:true}},
      {id:'future',thinking:{levels:['unsupported'],max:2048}}, {id:'duplicate',thinking:{levels:['high']}}, {id:'duplicate'},
    ]};
  });
  assert.equal(reads,1);
  assert.deepEqual(rows,original,'raw targets are a reusable snapshot basis');
  assert.deepEqual([...levels(enriched[0],model)],['low','high','max']);
  assert.deepEqual([...levels(enriched[1],model)],['low','high','max']);
  assert.deepEqual([...levels(enriched[0],'known')],['low']);
  assert.equal(enriched[0].reasoning.plain,null);
  assert.equal(enriched[0].reasoning.other,null);
  for (const id of ['prefix/'+model,'unregistered','duplicate']) assert(!Object.hasOwn(enriched[0].reasoning,id));
  assert.deepEqual([...levels(enriched[0],'future')],[]);
  assert.deepEqual([...levels(enriched[0],'budget')],['minimal','low','medium','high','xhigh','max','none','auto']);
  assert(!JSON.stringify(enriched).includes('private'));
  for (let i=2;i<rows.length;i++) assert.equal(enriched[i],rows[i]);
  const config = {...manualBinding(target),models:[model],parameters:{reasoning_effort:'high'}};
  const plan = current => manualDecision(config,{target:current[0],targets:current,connected:true,fresh:true,
    questionsReady:true,backendState:'unconfigured',verified:true});
  assert.equal(plan(enriched).blocked,'');
  assert.match(plan(rows).blocked,/思考强度/);
});

test('optional catalog lookup skips resolved models and cannot grant capabilities on incomplete evidence', async () => {
  const {withOAuthReasoning,availableReasoningLevels: levels} = await api;
  const resolved = [{...target,reasoning:{[model]:null}}, {...target,reasoning:{[model]:{}}}, {...target,models:[]}];
  let reads = 0;
  await withOAuthReasoning(resolved,async () => {reads++;});
  assert.equal(reads,0);
  for (const value of [null, {channel:'other',models:[{id:model,thinking:{levels:['high']}}]},
    {channel:'codex',models:{}}, {channel:'codex',models:[{id:model,thinking:{levels:'high',max:512}}]},
    {channel:'codex',models:[{id:model,thinking:{modes:['persistent']}}]}]) {
    const [row] = await withOAuthReasoning([target],async () => value);
    assert.deepEqual([...levels(row,model)],[]);
  }
});

test('only the dedicated absent receipt and exact legacy response allow a retry', async () => {
  const {receiptOutcome: outcome, isManualRun} = await api;
  for (const error of [{status:404}, {status:404,code:'not_found',detail:'not_found: route'},
    {status:400}, {status:408}, {status:500,code:'invalid_request'}, {status:404,code:'command_not_accepted',source:'sdk'},
    {status:409,code:'blocked',outcomeUnknown:true}, {status:410}, {status:404,code:'not_found',detail:'not_found: submission receipt '},
    {status:404,code:'command_not_accepted',outcomeUnknown:true}]) assert.equal(outcome(error),'unknown');
  assert.equal(outcome({status:400,code:'invalid_request'}),'rejected');
  assert.equal(outcome({status:409,code:'blocked'}),'rejected');
  assert.equal(outcome({status:409,code:'conflict'}),'conflict');
  assert.equal(outcome({status:410,code:'gone'}),'removed');
  assert.equal(outcome({status:404,code:'not_found',detail:'not_found: submission receipt'}),'missing');
  assert.equal(outcome({status:404,code:'command_not_accepted'}),'missing');
  const run = {id:'id',source:'manual_test',config:{idempotency_key:'key'},status:'queued'};
  assert(isManualRun(run,'key','id'));
  for (const id of ['', '  ', 'wrong id', 'answer@example.test', {}, 'z'.repeat(129)]) {
    assert(!isManualRun({...run,id},'key'));
  }
  for(const patch of [{id:'wrong'},{status:'unknown'},{source:'scheduled_probe'},{config:{idempotency_key:'wrong'}}]) {
    assert(!isManualRun({...run,...patch},'key','id'));
  }
});
