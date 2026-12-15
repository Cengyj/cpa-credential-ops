const test = require('node:test');
const assert = require('node:assert/strict');
const modulePath = '../../plugin/ui/account-view.js';
const make = async () => new (await import(modulePath)).AccountTargets();
const row = (id, data) => ({auth_id:id,can_update:true,email:'same@example.test',auth_index:'i'+id,identity_version:'1',...data});
const account = {id:'synthetic',revision:1};
const directory = () => [row('one'),row('two'),row('three',{can_update:false})];

test('loading, empty, failed and restored account targets remain distinct', async()=>{
  const picker=await make();
  picker.begin();
  assert.equal(picker.phase,'loading');
  picker.fail();
  assert.equal(picker.phase,'error');
  assert.equal(picker.options.length,0);
  picker.begin();
  picker.accept([]);
  assert.equal(picker.phase,'empty');
  assert.equal(picker.allowed(''),true);
  picker.accept(directory());
  assert.equal(picker.phase,'ready');
  assert.deepEqual(picker.options.map(r=>r.id),['one','two']);
  assert.equal(picker.allowed('three'),false);
  assert.equal(picker.selected,null);
  picker.choose(picker.options[0]);
  const before=picker.selected;
  picker.begin(); picker.fail();
  assert.equal(picker.phase,'stale');
  assert.equal(picker.selected,before);
  assert.equal(picker.allowed('one'),false);
  picker.accept(directory().reverse());
  assert.equal(picker.selected,before);
  assert.equal(picker.allowed('one'),true);
});

test('a revoked or replaced target requires reselection and never falls through to create', async()=>{
  for (const revoked of [{can_update:false},{auth_index:'different'},{identity_version:'2'},{email:'changed@example.test'},{account_id:'x'}, {user_id:'x'},null]) {
    const picker=await make();
    picker.accept(directory());picker.choose(picker.options[0]);
    picker.accept(revoked ? [row('one',revoked),row('two')] : [row('two')]);
    assert.ok(picker.invalid);
    assert.equal(picker.selected.id,'one');
    assert.equal(picker.allowed('one'),false);
    assert.equal(picker.allowed(''),false);
    assert.equal(picker.allowed('two'),false);
    picker.accept(directory());
    assert.equal(picker.allowed('one'),false);
    picker.choose(picker.options[1]);
    assert.equal(picker.allowed('two'),true);
    picker.choose(null);
    assert.equal(picker.allowed(''),true);
  }
});

test('account target errors never replace a verified directory or bind another profile',async()=>{
  const picker=await make();
  picker.accept(directory());
  const options=picker.options;
  for (const input of [null,[null],[row(' ')],[row('one'),row('one')],[row('two',{can_update:'false'})]]) {
    assert.throws(()=>picker.accept(input));
    assert.equal(picker.options,options);
  }
  const {sameAccountBinding}=await import(modulePath);
  assert.ok(sameAccountBinding(account,{...account,plan_type:'other'}));
  for (const row of [null,{...account,revision:2},{...account,id:'other'},{...account,auth_id:'bound'},{...account,identity_version:'next'}]) {
    assert.equal(sameAccountBinding(account,row),false);
  }
});
