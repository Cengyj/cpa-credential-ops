const test=require('node:test');
const assert=require('node:assert/strict');
const {setTimeout:delay}=require('node:timers/promises');
const ui='../../plugin/ui/';
const token='a'.repeat(32);
const query=url=>new URL(url,'https://local.invalid').searchParams;
function page(offset,total=2000,snapshot=token){
  const n=Math.min(100,total-offset);
  return {items:Array.from({length:n},(_,i)=>({auth_id:'directory-'+String(i+offset).padStart(5,'0'),auth_index:'index-'+(i+offset)})),
    total,offset,limit:100,snapshot,provider_directory_verified:true,manual_binding_version:1};
}
async function read(get,current=()=>true,fresh=false) {
  const {readDirectory}=await import(ui+'workspace.js');
  return readDirectory('/targets','auth_id',url=>get(+query(url).get('offset'),query(url)),fresh,current,{});
}
test('bounded snapshot continuations publish every row in offset order despite reverse completions',async()=>{
  for (const total of [0,1,100,101,2000,2031,8192,8193]) {
    let active=0,peak=0;
    const finished=[],requests=[];
    const data=await read(async(offset,q)=>{
      requests.push(offset);
      assert.equal(q.get('limit'),'100');
      assert.equal(q.get('snapshot'),offset?token:null);
      assert.equal(q.get('fresh'),offset?null:'1');
      peak=Math.max(peak,++active);
      await delay(offset===100?18:1);
      active--;finished.push(offset);
      return page(offset,total);
    },undefined,true);
    assert.equal(peak,Math.min(4,Math.max(1,Math.ceil(total/100)-1)));
    assert.equal(data.items.length,total);
    assert.equal(requests.length,Math.max(1,Math.ceil(total/100)));
    if(total>500)assert.ok(finished.indexOf(200)<finished.indexOf(100));
    data.items.forEach((r,i)=>assert.equal(r.auth_index,'index-'+i));
  }
});

test('no fanout when the legacy first page cannot prove membership, width or coverage',async()=>{
  for(const remove of ['snapshot','limit','offset','provider_directory_verified','short']) {
    let busy=0,peak=0;
    const data=await read(async offset=>{
      peak=Math.max(++busy,peak);await delay(1);busy--;
      const p=page(offset,405);
      if(remove==='short')p.items=p.items.slice(0,73);
      else delete p[remove];
      return p;
    });
    assert.equal(data.items.length,405);assert.equal(peak,1);
  }
});

test('holes, short pages, duplicate IDs, protocol or privilege drift abort all queued continuations',async()=>{
  for (const change of [
    p=>p.offset++,p=>p.limit--,p=>p.total++,p=>delete p.snapshot,p=>p.snapshot='b'.repeat(32),p=>p.items.pop(),
    p=>p.items=[],p=>p.items[0].auth_id=' ',p=>p.items[0].auth_id='directory-00012',p=>p.provider_directory_verified=false,
    p=>p.manual_binding_version=2,p=>p.view='catalog-v1',p=>p.view='v2',p=>p.catalog={},p=>p.same_as=token,
    p=>p.capabilities={management_session:false},p=>p.provider_directory_reason='unavailable',
  ]) {
    const offsets=[];
    await assert.rejects(read(async offset=>{
      const p=page(offset);
      offsets.push(offset);
      if(offset===100)change(p);
      else if(offset)await delay(5);
      return p;
    }));
    await delay(7);
    assert.ok(offsets.length<=5,'continued after invalidation');
  }
});

test('a failed or superseded directory stops scheduling, one active session stays within four reads',async()=>{
  for(const status of [429,403,503,408,409]){
    const offsets=[];
    await assert.rejects(read(async offset=>{
      offsets.push(offset);
      if(offset===100)throw Object.assign(Error('blocked'),{status,code:'conflict'});
      if(offset)await delay(10);
      return page(offset);
    }),{status});
    await delay(11);
    assert.ok(offsets.length<=5);
    assert.equal(offsets.filter(i=>i===0).length,1);
  }
  let generation=0,busy=0,peak=0;
  const all=[];
  const batch=async g=>read(async offset=>{
    peak=Math.max(peak,++busy);
    await delay(offset?3:1);
    busy--;
    return page(offset,700);
  },()=>generation===g);
  for(let n=0;n<8;n++) {
    all.push(batch(++generation).then(r=>r,e=>e.name));
    await delay(3);
  }
  const results=await Promise.all(all);
  assert.deepEqual(results.slice(0,-1),Array(7).fill('DiscardedRequest'));
  assert.equal(results.at(-1).items.length,700);
  assert.equal(busy,0);assert.equal(peak,4);
});

test('only one expiry retry, fresh intent retained, no orphaned lane issues more pages',async()=>{
  for(const repeat of [false,true]){
    let attempt=0,obsolete=0;
    const promise=read(async (offset,q)=>{
      if(!offset) {
        attempt++;
        assert.equal(q.get('fresh'),'1');
        return page(0,1400,attempt===1?token:'b'.repeat(32));
      }
      const id=q.get('snapshot');
      if(offset===100&&(repeat||id===token))throw Object.assign(Error('expired'),{status:409,code:'snapshot_expired'});
      if(id===token&&offset>400)obsolete++;
      await delay(3);
      return page(offset,1400,id);
    },undefined,true);
    if(repeat)await assert.rejects(promise,{status:409});
    else assert.equal((await promise).items.length,1400);
    await delay(8);
    assert.equal(attempt,2);
    assert.equal(obsolete,0);
  }
});

test('fresh selected-row evidence cannot contradict its display projection, capability set or verification',async()=>{
  const {readDirectory}=await import(ui+'workspace.js');
  const entries=page(0,101).items.map((row,i)=>({id:row.auth_id,p:0,i:String(i),v:'identity',e:''}));
  entries.push({id:'final',p:0,i:'100',v:'identity',e:''});
  const first={view:'catalog-v1',snapshot:token,offset:0,total:101,manual_binding_version:1,provider_directory_verified:true,
    capabilities:{management_session:true},catalog:{entries,profiles:[{provider:'codex',object_type:'oauth',models:['m'],quality_paused:false}]}};
  const prior=await readDirectory('/targets','auth_id',async()=>first,false,()=>true,{});
  const row={...prior.items[100]};delete row.email;
  const confirm={...first,catalog:undefined,snapshot:'b'.repeat(32),ordinal:100,same_as:token,target:row};
  const verify=(data,original=prior)=>readDirectory('/targets','auth_id',async()=>data,true,()=>true,{prior:original,selected:'final'});
  for (const changed of [{models:[]},{quality_paused:true},{reasoning:{m:null}},{manual_disabled:true},{provider:'other'},{auth_index:'new'},{identity_version:'other'}]) {
    await assert.rejects(verify({...confirm,target:{...row,...changed}}));
  }
  await assert.rejects(verify({...confirm,capabilities:{management_session:false}}));
  const current=await verify(confirm);
  assert.equal(current.items[100].auth_id,'final');
  const next=await verify({...confirm,same_as:current.snapshot,snapshot:'c'.repeat(32)},current);
  assert.equal(next.items[100].auth_id,'final');
  const unverified=await readDirectory('/targets','auth_id',async()=>({...first,provider_directory_verified:false}),false,()=>true,{});
  assert.equal(unverified.providerDirectoryVerified,false);
  assert.equal(unverified.items.length,101);
});

test('serial compatibility never combines conflicting page evidence, with or without a token', async () => {
  for (const tokenProvided of [true,false]) {
    const first = {provider_directory_verified:true, capabilities:{management_session:true,probes:['listed']}};
    const readTwo = (a,b) => read(async offset => {
      const row = page(offset,150);
      if (!tokenProvided) delete row.snapshot;
      row.items = row.items.slice(0,75);
      return {...row,...(offset?b:a)};
    });
    for (const diff of [
      {provider_directory_verified:false}, {provider_directory_verified:undefined},
      {capabilities:undefined}, {capabilities:{management_session:false,probes:['listed']}},
      {capabilities:{management_session:true,probes:[]}}, {provider_directory_reason:'verification_failed'},
      {limit:88}, {offset:undefined}, {manual_binding_version:2},
    ]) {
      await assert.rejects(readTwo(first,{...first,...diff}),/目录/);
    }
    const missing = {provider_directory_verified:undefined};
    const unavailable = {provider_directory_verified:false};
    await assert.rejects(readTwo(missing,{provider_directory_verified:true}),/目录/);
    await assert.rejects(readTwo(unavailable,{provider_directory_verified:true}),/目录/);
    assert.equal((await readTwo(unavailable,missing)).providerDirectoryVerified,false);
    assert.equal((await readTwo(missing,unavailable)).providerDirectoryVerified,false);
    assert.equal((await readTwo(missing,missing)).items.length,150);
    assert.equal((await readTwo(first,{...first,capabilities:{probes:['listed'],management_session:true}})).items.length,150);
  }
});

test('a catalog revalidation cannot drop a provider verification reason', async () => {
  const {readDirectory}=await import(ui+'workspace.js');
  const entries=Array.from({length:101},(_,i)=>({id:'member-'+i,p:0,i:String(i),v:'',e:''}));
  const head={view:'catalog-v1',snapshot:token,offset:0,total:101,manual_binding_version:1,provider_directory_verified:false,
    provider_directory_reason:'unconfigured',catalog:{entries,profiles:[{provider:'codex',object_type:'oauth',models:['m']}]}};
  const prior=await readDirectory('/targets','auth_id',async()=>head,false,()=>true,{});
  const previous={prior,selected:'member-0'};
  const current={...head,catalog:undefined,ordinal:0,same_as:token,snapshot:'b'.repeat(32),target:prior.items[0]};
  for (const reason of [undefined,'unavailable']) {
    await assert.rejects(readDirectory('/targets','auth_id',async()=>({...current,provider_directory_reason:reason}),true,()=>true,previous),/目录/);
  }
  assert.equal((await readDirectory('/targets','auth_id',async()=>current,true,()=>true,previous)).providerDirectoryVerified,false);
});
