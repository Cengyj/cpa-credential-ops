'use strict';
const test=require('node:test'),assert=require('node:assert/strict');
const path=require('node:path'),fs=require('node:fs');
const root=path.join(__dirname,'../../plugin/ui');
const file=name=>fs.readFileSync(path.join(root,name),'utf8');
const assets=new Set(JSON.parse(file('public_assets.json')));
const graph=(entry,slim=false)=>{
  const result=new Set(),active=new Set();
  function collect(name){
    if(active.has(name))throw Error('static import cycle: '+[...active,name].join(' => '));
    if(result.has(name))return;
    assert.ok(assets.has(name),'module outside static allowlist');
    result.add(name);active.add(name);
    const source=file(slim&&['login.js','account-view.js'].includes(name)?'host_oauth/'+name:name);
    for(const match of source.matchAll(/\bfrom\s+['"]\.\/([a-z0-9-]+\.js)['"]/g))collect(match[1]);
    active.delete(name);
  }
  collect(entry);
  return result;
};
test('manual decisions and receipts have no renderer in their dependency graph',()=>{
  for(const entry of ['manual-state.js','manual-commands.js']){
    const names=graph(entry);
    for(const name of ['view.js','evaluation.js','markup.js','rule-list.js','login.js'])assert.ok(!names.has(name),entry+' imports '+name);
    if(entry==='manual-state.js')assert.ok(![...names].some(name=>/document\.(getElementById|querySelector)/.test(file(name))));
  }
});
test('task queries do not import full evidence, editors or the target directory',()=>{
  const names=graph('tasks.js');
  for(const name of ['view.js','subjects.js','evaluation.js','directory-index.js','login.js','rule-reads.js'])assert.ok(!names.has(name),name);
});
test('static route hints equal each transitive graph minus the shared shell and preserve edition boundaries',()=>{
  const common=new Set([...file('index.html').matchAll(/rel="modulepreload" href="\.\/([a-z0-9-]+\.js)"/g)].map(m=>m[1]));
  for(const name of graph('app.js'))if(name!=='app.js')assert.ok(common.has(name),'shell import missing: '+name);
  const theme=file('theme.js');
  for(const [key,entry,slim] of [['accounts','login.js',false],['oauth','login.js',true],['quality','evaluation.js',false],['tasks','tasks.js',false]]){
    const row=theme.match(new RegExp('^    '+key+': \\[([^\\]]*)\\]', 'm'));
    assert.ok(row,'missing route manifest: '+key);
    const names=[...row[1].matchAll(/'([a-z0-9-]+\.js)'/g)].map(m=>m[1]);
    assert.equal(new Set(names).size,names.length,'duplicate hint: '+key);
    const expected=[...graph(entry,slim)].filter(n=>!common.has(n));
    assert.deepEqual(names.sort(),expected.sort(),key);
  }
});
