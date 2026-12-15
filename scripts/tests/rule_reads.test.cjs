const test = require('node:test');
const assert = require('node:assert/strict');
const { createHash } = require('node:crypto');
const modules = '../../plugin/ui/';
const token = i => i.toString(16).padStart(32, '0');
const row = (id, overrides) => ({ id, revision: 1, name:'示例', enabled:true, scheduling_enabled:true, status:'detecting', timer_active:true, ...overrides });
const handling = (id, owner) => ({ auth_id:id, owner_rule_id:owner, action_id:'intent', state:'attention', can_acknowledge:false });
const doc = () => ({ items:[row('a'),row('b',{handling:[handling('subject','b')]})], orphaned_handling:[handling('former','removed')] });
const bytes = text => Buffer.byteLength(text);
const params = path => new URL(path, 'https://fixture.invalid').searchParams;
const failure = (status, code) => Object.assign(Error(code), {status, code});

function packet(doc, id=1) {
  const part = JSON.stringify(doc);
  return { view:'rules-v1', snapshot:token(id), total:doc.items.length, orphaned_count:doc.orphaned_handling.length,
    digest:createHash('sha256').update(part).digest('hex'), size:bytes(part), offset:0, part };
}
function pieces() {
  const data = doc();
  data.items[0].name = '🌏'.repeat(200000);
  const first = packet(data);
  const cut = Buffer.from(first.part).subarray(0,768*1024).toString().replace(/\uFFFD$/, '');
  return [{...first,part:cut}, {...first,part:first.part.slice(cut.length),offset:bytes(cut)}];
}
async function reader() {
  if (process.env.LEGACY_RULE_DRIVER === '1') {
    const {readDirectory} = await import(modules+'workspace.js');
    return (get,current) => readDirectory('/rules','id',get,false,current);
  }
  return (await import(modules+'rule-reads.js')).readRules;
}

test('an older browser can mix live pages, a negotiated capture cannot', async () => {
  const read = await reader(), calls = [];
  const data = {items:Array.from({length:1000},(_,i)=>row(String(i).padStart(4,'0'))),orphaned_handling:[]};
  const result = await read(async path => {
    calls.push(path);
    const q = params(path), offset = Number(q.get('offset'));
    if (q.get('view') === 'rules-v1') return packet(data);
    return {offset,limit:100,total:1000,items:data.items.slice(offset,offset+100).map(r => ({...r,timer_active:!offset}))};
  });
  assert.equal(result.items.filter(r => r.timer_active).length,1000);
  assert.equal(calls.length,1);
});

test('authenticated entry, server validation, and reuse of immutable display rows', async () => {
  const read = await reader(), first = packet(doc());
  const {ruleEntry} = await import(modules+'workspace.js');
  const prior = await read(async path => { assert.equal(path,ruleEntry); return first; });
  const validated = {...first, snapshot:token(2), same_as:first.snapshot};
  delete validated.part;
  const result = await read(async path => { assert.equal(params(path).get('basis'),first.snapshot); return validated; },undefined,prior);
  assert.equal(result.items,prior.items);
  assert.equal(result.orphanedHandling,prior.orphanedHandling);
  assert.equal(result.snapshot,token(2));
  assert.ok(Object.isFrozen(result.items[1].handling[0]));
  assert.throws(()=>result.items.push({}));
  await assert.rejects(read(async()=>validated));
  for (const bad of [{same_as:token(8)},{snapshot:token(1)},{size:1},{digest:'1'.repeat(64)},{total:1},{part:''},{orphaned_count:0}]) {
    await assert.rejects(read(async()=>({...validated,...bad}),undefined,prior));
  }
});

test('byte offsets, expiry (one full retry), cancellation, and authoritative replacement',async()=>{
  const read = await reader(), [a,b] = pieces();
  const urls = [];
  const result = await read(async path => {
    urls.push(path); return urls.length === 1 ? a : b;
  });
  assert.equal(params(urls[1]).get('offset'),String(bytes(a.part)));
  assert.equal(params(urls[1]).get('snapshot'),a.snapshot);
  assert.equal(result.items[0].name.length,400000);
  for (const again of [false,true]) {
    let count=0;
    const reading = read(async path=>{
      count++;
      if (count%2===0) throw failure(409,'snapshot_expired');
      assert.equal(params(path).get('offset'),'0');
      assert.ok(!params(path).has('snapshot'));
      if (count>1) assert.ok(!params(path).has('basis'));
      return !again && count>1 ? packet(doc(),3) : {...a,snapshot:token(count+5)};
    },undefined,result);
    if (again) await assert.rejects(reading, {code:'snapshot_expired'});
    else assert.equal((await reading).snapshot,token(3));
    assert.equal(count,again ? 4 : 3);
  }
  for (const problem of [failure(429,'rate_limit'),failure(409,'conflict'),failure(403,'denied'),failure(503,'unavailable')]) {
    let n=0;
    await assert.rejects(read(async()=>{ if (++n===1) return a; throw problem; }), {status:problem.status});
    assert.equal(n,2);
  }
  let active=true,n=0;
  await assert.rejects(read(async()=>{ active=false; n++; return a; },()=>active),{name:'DiscardedRequest'});
  assert.equal(n,1);
});

test('corrupt negotiation, mixed protocols, invalid ownership, counts and order never downgrade',async()=>{
  const read = await reader(), first = packet(doc());
  const changes = [{view:'rules-v2'},{view:undefined,items:doc().items},{items:[]},{total:1},{orphaned_count:0},{snapshot:[]},
    {offset:1},{size:-1},{part:''},{digest:'e'.repeat(64)},{part:17},{snapshot:token(2).toUpperCase().replace('2','B')},{size:67108865}];
  for (const diff of changes) {
    let calls=0;
    await assert.rejects(read(async()=>{ calls++; return {...first,...diff}; }));
    assert.equal(calls,1);
  }
  for (const change of [d=>d.items.reverse(),d=>d.items[0].id='b',d=>d.items[1].id=' ',d=>d.items[0].timer_active=null,
    d=>d.items[1].handling[0].owner_rule_id='a',d=>d.orphaned_handling[0].auth_id='subject',
    d=>d.orphaned_handling[0].owner_rule_id='a',d=>d.items[1].handling[0].can_acknowledge='false']) {
    const data=doc(); change(data);
    await assert.rejects(read(async()=>packet(data)));
  }
  const [a,b] = pieces();
  for (const diff of [{snapshot:token(3)},{size:b.size+1},{digest:'b'.repeat(64)},{total:7},{part:''},{offset:b.offset-1},
    {view:'none'},{orphaned_count:0},{same_as:token(3)},{items:[]}]) {
    let calls=0;
    await assert.rejects(read(async()=>++calls===1 ? a : {...b,...diff}));
    assert.equal(calls,2);
  }
});

test('serial old contract consumes the first page once, rejects detectable drift and partial upgrades',async()=>{
  const read = await reader();
  const old = i => ({items:[row(String(i))],offset:i,total:3,limit:1,orphaned_handling:[]});
  for (const unsupported of [false,true]) {
    let busy=0,max=0,n=0;
    const data=await read(async path=>{
      n++;
      if (unsupported && n===1) throw failure(422,'unsupported_view');
      busy++; max=Math.max(max,busy); await Promise.resolve(); busy--;
      return old(+params(path).get('offset'));
    });
    assert.equal(max,1); assert.equal(n,unsupported?4:3);
    assert.deepEqual(data.items.map(r=>r.id),['0','1','2']);
    assert.equal(data.snapshot,undefined);
  }
  for (const bad of [{total:2},{offset:0},{items:[row('0')]},{items:[]},{orphaned_handling:[handling('z','old')]},
    {view:'rules-v1'},{part:'x'},{digest:'x'}]) {
    let n=0;
    await assert.rejects(read(async()=>{ const i=n++; return i===1 ? {...old(i),...bad} : old(i); }));
    assert.equal(n,2);
  }
});

test('admission verifies only a successful read, consumes both legacy answers once and never negotiates a retired route', async()=>{
  const {WorkspaceAdmission,ruleEntry} = await import(modules+'workspace.js');
  const read=await reader();
  for(const live of [true,false]) {
    const calls=[];
    const get=async path=>{
      calls.push(path);
      if(params(path).has('view'))throw failure(422,'unsupported_view');
      return {items:[row('one')],total:1,offset:0,limit:100,orphaned_handling:[]};
    };
    const admission=new WorkspaceAdmission('operations',ruleEntry,get,()=>live);
    if(!live){
      await assert.rejects(admission.verified,{status:422});
      assert.deepEqual(calls,[ruleEntry]);
      continue;
    }
    await admission.verified;
    const through=path=>admission.take('operations',path) || get(path);
    assert.equal(admission.take('manual',ruleEntry),undefined);
    const result=await read(through);
    assert.equal(result.items[0].id,'one');
    assert.deepEqual(calls,[ruleEntry,'/rules?limit=100&offset=0']);
    for (const path of calls) assert.equal(admission.take('operations',path),undefined);
  }
  for(const error of [failure(401,'unauthorized'),failure(403,'unsupported_view'),failure(422,'invalid_request'),failure(503,'unsupported')]){
    let calls=0;
    const admission=new WorkspaceAdmission('operations',ruleEntry,async()=>{calls++;throw error});
    await assert.rejects(admission.verified,error);
    assert.equal(calls,1);
  }
});
