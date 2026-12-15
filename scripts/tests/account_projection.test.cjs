'use strict';
const test=require('node:test');
const assert=require('node:assert/strict');
const view=()=>import('../../plugin/ui/account-view.js');
const controller=()=>import('../../plugin/ui/client.js');
const token='a'.repeat(64),other='b'.repeat(64);
const rows=[
  {id:'a',revision:1,email:'First@example.test',plan_type:'pro',auth_id:'a-slot',health_status:'healthy',binding_read_error:'identity_conflict'},
  {id:'b',revision:1,email:'second@example.test',plan_type:'plus',last_job_status:'running'},
  {id:'c',revision:1,email:'third@example.test',plan_type:'team',label:'中文筛选',security_pending:true}
];

test('a failed binding is actionable even if the last inspection was healthy',async()=>{
  assert.equal((await view()).needsAttention(rows[0]),true);
});

test('one immutable account index drives every page, filter and status count',async()=>{
  const {AccountList}=await view();
  const list=new AccountList(structuredClone(rows));
  assert.deepEqual(list.totals,{all:3,attention:2,linked:1,active:1});
  assert.equal(list.filter('all',''),list.rows);
  assert.ok(Object.isFrozen(list.rows) && list.rows.every(Object.isFrozen));
  const selected=list.filter('attention',' FIrsT ');
  assert.deepEqual(selected,[rows[0]]);
  assert.equal(list.filter('attention','first'),selected);
  assert.equal(list.get('a'),selected[0]);
  assert.deepEqual(list.filter('active','PLUS'),[rows[1]]);
  assert.deepEqual(list.filter('linked','a-sloT'),[rows[0]]);
  assert.deepEqual(list.filter('all','文筛'),[rows[2]]);
  const copies=structuredClone(rows);
  copies[1].last_job_status='commit_unknown';
  const changed=new AccountList(copies,list);
  assert.equal(changed.get('a'),list.get('a'));
  assert.notEqual(changed.get('b'),list.get('b'));
  assert.equal(changed.totals.active,0);
  assert.equal(changed.totals.attention,3);
  assert.throws(()=>{list.get('a').id='other'});
  for(const invalid of [null,[null],[rows[0],rows[0]],[{id:' ',revision:1}],[{id:'z',revision:'1'}]])assert.throws(()=>new AccountList(invalid));
});

test('a short account list requires current rows, the exact request and reply proofs, and the entire count',async()=>{
  const {AccountList,readAccountPage}=await view();
  const initial=new AccountList([]);
  const first=readAccountPage({items:structuredClone(rows)},token,'',initial);
  assert.equal(first.validator,token);
  const data={same_as:token,total:3};
  assert.equal(readAccountPage(data,token,token,first),first);
  const legacy=readAccountPage({items:structuredClone(rows)},'',token,first);
  assert.equal(legacy.validator,'');
  assert.equal(legacy.get('b'),first.get('b'));
  for(const args of [
    [data,token,'',first],[data,'',token,first],[data,other,token,first],
    [data,token,other,first],[data,token,token,legacy],[data,token,token,initial],
    [{...data,total:2},token,token,first],[{...data,items:[]},token,token,first],
    [{...data,error:'conflict'},token,token,first],[{...data,same_as:other},token,token,first],
    [{items:[],same_as:''},'','',first],[{},'','',first],[{items:[]},'short','',first]
  ])assert.throws(()=>readAccountPage(...args));
  assert.equal(first.rows.length,3);
  const pending=new AccountList(first.rows.map(x=>x.id==='a'?{...x,security_pending:true}:x),first);
  assert.throws(()=>readAccountPage(data,token,token,pending));
});

test('the management client scopes negotiation and in-flight joins to the exact list request',async t=>{
  const {ManagementClient,accountValidation}=await controller();
  const calls=[];
  const name='X-Credential-Ops-Accounts';
  t.mock.method(globalThis,'fetch',(url,options)=>new Promise(resolve=>calls.push({url,headers:options.headers,
    reply(tag=''){resolve(new Response('{"items":[]}',{headers:tag?{[name]:tag}:{}}))}})));
  const c=new ManagementClient('/fixture');
  c.open('local-synthetic');
  const get=basis=>c.requestHostLogin('/accounts','GET',undefined,undefined,{accountBasis:basis});
  const reqs=[c.request('/login/accounts'),get(''),get(token),get(token),get(other),c.requestHostLogin('/jobs','GET',undefined,undefined,{accountBasis:token})];
  for(const call of calls)call.reply(call.url.endsWith('/accounts')?'accounts-v1='+token:'');
  const results=await Promise.all(reqs);
  assert.deepEqual(calls.map(c=>c.headers[name]),['accounts-v1','accounts-v1='+token,'accounts-v1='+other,undefined]);
  assert.ok(calls.every(c=>!c.url.includes(token)));
  assert.ok(typeof accountValidation==='symbol');
  assert.equal(results[0][accountValidation],token);
  assert.equal(results[5][accountValidation],undefined);
  assert.equal(JSON.stringify(results[0]),'{"items":[]}');
  const invalid=get('');
  calls.at(-1).reply('accounts-v1=bad');
  await assert.rejects(invalid);
  const old=get(token);
  calls.at(-1).reply();
  assert.equal((await old)[accountValidation],undefined);
  const stale=get(token);
  c.clear();c.open('second-synthetic');
  calls.at(-1).reply('accounts-v1='+token);
  await assert.rejects(stale,e=>e.name==='DiscardedRequest');
  const replacement=get('');
  assert.equal(calls.at(-1).headers[name],'accounts-v1');
  calls.at(-1).reply();
  await replacement;
});

test('display snapshots never retain editor secrets from either account response format',async()=>{
  const {AccountList,readAccountPage}=await view();
  const marker='synthetic-editor-only';
  const proxy='https://fixture:'+marker+'@proxy.invalid:8080';
  const item={...rows[1],proxy_url:proxy,effective_proxy_url:proxy,proxy_error:'invalid_proxy',proxy_source:'account',
    credentials:{password:marker},totp_secret:marker,security_recovery:{new_totp_secret:marker},unknown_field:marker};
  for(const tag of ['',token]){
    const data=structuredClone(item);
    const list=readAccountPage({items:[data]},tag,'',new AccountList());
    assert.ok(!JSON.stringify(list.rows).includes(marker),'editor-only fields survived in the display index');
    assert.ok(!JSON.stringify(list.filter('all','second')).includes(marker));
    assert.equal(list.get(item.id).proxy_source,'account');
    assert.equal(list.get(item.id).proxy_error,'invalid_proxy');
    assert.equal(list.get(item.id).last_job_status,'running');
    assert.ok(data.proxy_url===proxy && data.credentials.password===marker,'input is not mutated');
    if(tag)assert.equal(readAccountPage({same_as:tag,total:1},tag,tag,list),list);
    const repeat=readAccountPage({items:[{...item,proxy_url:'direct'}]},'',tag,list);
    assert.equal(repeat.get(item.id).id,item.id);
    assert.ok(!JSON.stringify(repeat.rows).includes(marker));
  }
});
