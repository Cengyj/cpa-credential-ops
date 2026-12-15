const test = require('node:test');
const assert = require('node:assert/strict');
const load = () => import('../../plugin/ui/directory-index.js');

test('directory display indexes isolate snapshots, reject bad IDs and preserve every pause dependency', async () => {
  const {indexTargets, holdsPause, targetByID} = await load();
  for (const id of ['', ' ', undefined, false, 5]) assert.throws(() => indexTargets([{auth_id:id}]));
  assert.throws(() => indexTargets([{auth_id:'a'},{auth_id:'a'}]));
  const rows = indexTargets([{auth_id:'a',quality_paused:true},{auth_id:'b'}]);
  const other = indexTargets([{auth_id:'a'}]);
  assert.notEqual(targetByID(rows, 'a'),targetByID(other, 'a'));
  for (const rule of [{auth_id:'a'},{control_auth_id:'a'},{config:{judge:{mode:'llm',auth_id:'a'}}}]) {
    assert.equal(holdsPause(rule,rows),true);
    assert.equal(holdsPause(rule,other),false);
  }
  for (const rule of [{},{auth_id:'b'},{auth_id:'missing'},{judge:{mode:'manual',auth_id:'a'}}])
    assert.equal(holdsPause(rule,rows),false);
  for (const rule of [{blocked_auth_id:'b'},{action_id:'b'},{status:'awaiting_release'}])
    assert.equal(holdsPause(rule,other),true);
});
test('a display label does not authorize an incomplete provider group', async () => {
  const {indexTargets, targetGroups} = await load();
  const group = indexTargets([{auth_id:'1',provider_group_id:'east',object_type:'provider'}, {auth_id:'2',provider_group_id:'east'}]);
  const result = targetGroups(group, row=>row.object_type);
  assert.equal(result.first('east'),group[0]);
  assert.deepEqual([...result.complete()],[]);
});
test('invalid offsets, declarations, page sizes and IDs fail before publishing', async () => {
  const {readDirectory}=await import('../../plugin/ui/workspace.js');
  for(const patch of [{offset:1},{snapshot:23},{provider_directory_verified:'no'},{items:[{auth_id:' '}]},
    {items:Array.from({length:101},(_,i)=>({auth_id:String(i)})),total:101}]) {
    await assert.rejects(readDirectory('/targets','auth_id',async()=>({total:1,items:[{auth_id:'ok'}],...patch})));
  }
});

test('rule labels and counts follow target and judge changes, deletes, groups and unchanged revisions', async () => {
  const {RuleProjection} = await import('../../plugin/ui/rule-list.js');
  const {indexTargets} = await load();
  const base={auth_id:'a',auth_index:'1',object_type:'oauth',provider:'codex',email:'first@example.test'};
  const route={auth_id:'codex:apikey:000000000111',provider_group_id:'g',auth_index:'2',provider_name:'east',
    object_type:'provider',is_provider:true,provider:'codex',provider_family:'codex'};
  const rows=[
    {id:'bound',target_object_type:'oauth',enabled:true,timer_active:true,revision:5,config:{auth_id:'a',judge:{mode:'llm',auth_id:route.auth_id}}},
    {id:'group',target_group:'g',enabled:true,timer_active:true},
    {id:'unrelated',enabled:true,timer_active:false}];
  const projection=new RuleProjection(), before=indexTargets([base,route]);
  assert(projection.update(rows,before));
  const stable=projection.rows.at(-1);
  assert.equal(projection.timed,2);
  assert.equal(projection.filter('first@example','all')[0].id,'bound');
  assert.equal(projection.filter('east','timed')[0].id,'group');
  assert.equal(projection.update(structuredClone(rows),indexTargets(structuredClone(before))),false);
  const newer=indexTargets([{...base,email:'changed@example.test'},{...route,provider_name:'west',quality_paused:true}]);
  assert(projection.update(rows,newer));
  assert.equal(projection.filter('changed@','stopped')[0].id,'bound');
  assert.equal(projection.filter('west','timed')[0].id,'group');
  assert.equal(projection.timed,1);
  assert.equal(projection.rows[2],stable);
  assert(projection.update([rows[2],{...rows[1],name:'new label',timer_active:false}],newer));
  assert.equal(projection.filter('new label','manual').length,1);
  assert.equal(projection.timed,0);
  assert.equal(projection.byId.has('bound'),false);
});
