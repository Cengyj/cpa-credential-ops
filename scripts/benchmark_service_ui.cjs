// Compare exact initial UI bytes with the current UI against one identical synthetic API.
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const {spawn}=require('node:child_process');
const {once}=require('node:events');
const {createInterface}=require('node:readline');
const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const root=path.join(__dirname,'..');
const before=path.resolve(process.env.BASELINE_UI||path.join(root,'artifacts/codex-route-policy-0.32.4/context-local-final/plugin/ui'));
const out=path.resolve(process.env.UI_OUTPUT||path.join(root,'artifacts/optimization-2026-11-28/ui-benchmark.json'));
const prefix='/v0/management/plugins/credential-ops';
const wait=ms=>new Promise(resolve=>setTimeout(resolve,ms));
const median=items=>[...items].sort((a,b)=>a-b)[Math.floor(items.length/2)];
async function main(){
  const fixture=spawn(process.execPath,[path.join(__dirname,'login_ui_fixture.cjs')],{stdio:['ignore','pipe','inherit']});let browser;
  try{
    const [line]=await once(createInterface({input:fixture.stdout}),'line');const info=JSON.parse(line),origin=new URL(info.url).origin;
    assert.equal(new URL(origin).hostname,'127.0.0.1');assert(!['8317','8318'].includes(new URL(origin).port));
    const headers={Authorization:'Bearer '+info.management_key,'Content-Type':'application/json'};
    const connection=await(await fetch(origin+prefix+'/connection',{headers})).json();
    const response=await fetch(origin+prefix+'/connection',{method:'PUT',headers,body:JSON.stringify({revision:connection.revision,mode:'configure'})});assert.equal(response.status,200);
    browser=await chromium.launch({headless:true,executablePath:process.env.CHROME_PATH||'/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'});
    const report={environment:'same memory-only fixture, isolated Chromium contexts, saved browser + backend authorization',browser:browser.version(),baseline_ui:before,samples:5,results:{}};
    for(const [name,directory] of [['before',before],['after',path.join(root,'plugin/ui')]]){
      report.results[name]={};
      for(const workspace of ['login','manual','operations']){
        const entries=[];
        for(let sample=0;sample<5;sample++){
          const context=await browser.newContext({viewport:{width:1280,height:800},reducedMotion:'reduce'});
          try{
            await context.addInitScript(({key,prefix})=>{if(window===window.top)localStorage.setItem('credential-ops:management-key:'+prefix,key);},{key:info.management_key,prefix});
            const reads=[],writes=[],errors=[];
            await context.route('**/*',async route=>{
              const req=route.request(),u=new URL(req.url());assert.equal(u.origin,origin);
              if(u.pathname.startsWith(prefix+'/')){if(req.method()==='GET')reads.push(u.pathname.slice(prefix.length)+u.search);else writes.push(req.method()+' '+u.pathname);return route.continue();}
              const asset=u.pathname==='/'?'index.html':u.pathname.split('/').at(-1);
              if(['index.html','app.js','client.js','view.js','login.js','style.css','workspace.js','commands.js','conversion.js','markup.js','tasks.js','run-state.js'].includes(asset)){
                const file=path.join(directory,asset);if(fs.existsSync(file))return route.fulfill({body:fs.readFileSync(file),contentType:asset.endsWith('.js')?'text/javascript':asset.endsWith('.css')?'text/css':'text/html'});
              }
              return route.continue();
            });
            const page=await context.newPage();page.on('pageerror',e=>errors.push(e.message));const start=performance.now();
            await page.goto(origin+'/#'+workspace);
            const selector=workspace==='login'?'#account-import-open:enabled':workspace==='manual'?'#target option[value="fixture-quality-primary"]':'[data-rule-select="fixture-rule-observe"]';
            await page.locator(selector).waitFor({state:'attached'});const ready=Math.round(performance.now()-start);await page.waitForLoadState('networkidle');
            const initial=reads.length,initialPaths=reads.slice();await page.click('#refresh');await page.waitForLoadState('networkidle');const refresh=reads.length-initial;
            const entry={ready_ms:ready,entry_reads:initial,refresh_reads:refresh,entry_paths:initialPaths};
            if(sample===0){const idleStart=reads.length;await wait(5200);entry.idle_5s_reads=reads.length-idleStart;}
            assert.deepEqual(writes,[]);assert.deepEqual(errors,[]);entries.push(entry);
          }finally{await context.close();}
        }
        report.results[name][workspace]={median_ready_ms:median(entries.map(e=>e.ready_ms)),entry_reads:entries.map(e=>e.entry_reads),refresh_reads:entries.map(e=>e.refresh_reads),samples:entries};
      }
    }
    fs.mkdirSync(path.dirname(out),{recursive:true});fs.writeFileSync(out,JSON.stringify(report,null,2)+'\n');
    console.log(JSON.stringify({report:out,results:Object.fromEntries(Object.entries(report.results).map(([name,rows])=>[name,Object.fromEntries(Object.entries(rows).map(([workspace,r])=>[workspace,{median_ready_ms:r.median_ready_ms,entry_reads:r.entry_reads,refresh_reads:r.refresh_reads}]))]))},null,2));
  }finally{await browser?.close();fixture.kill('SIGTERM');}
}
main().catch(e=>{console.error(e);process.exitCode=1;});
