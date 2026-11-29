// Offline task discovery, immutable configuration, lifecycle and responsive verification.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { createInterface } = require('node:readline');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const out = path.resolve(process.env.UI_OUTPUT || 'artifacts/optimization-2026-11-28/task-center');
const records = Array.from({ length: 230 }, (_, index) => ({
  ref: 'quality_run:synthetic-' + index, id: 'synthetic-' + index, domain: 'quality', kind: 'manual_test',
  object: { id: 'synthetic-target', label: index === 0 ? '很长的模型与对象名称'.repeat(14) : `合成对象 ${String(index).padStart(3, '0')}` },
  source: index % 2 ? 'scheduled' : 'manual', status: index === 1 ? 'running' : 'completed', stage: index === 1 ? 'model' : 'finished', active: index === 1,
  created_at: new Date(Date.UTC(2026, 10, 28, 8, 0, 0) - index * 60000).toISOString(), elapsed_ms: 75000,
  progress: { completed: index === 1 ? 0 : 1, total: 1, succeeded: 0, failed: index === 1 ? 0 : 1, unknown: 0 },
  quality: { correct: 0, incorrect: 0, unknown: 1 }, summary: index === 1 ? '模型调用执行中' : '已结束，1 项失败；质量结论未知',
  needs_attention: index !== 1, allowed_actions: ['view'], href: '#manual?run=fixture-run-complete',
}));
records.push({ ref:'account_job:fixture-job-failed',id:'fixture-job-failed',domain:'accounts',kind:'login',status:'failed',active:false,
  object:{id:'fixture-failed',label:'合成登录任务'},source:'manual',summary:'登录失败；未保存凭证',needs_attention:true,allowed_actions:['view'],href:'#login?job=fixture-job-failed' });
records[0].related_refs=['quality_run:synthetic-1'];
Object.assign(records[2], { status:'cancelled', summary:'手动测试已取消', needs_attention:false,
  progress:{completed:2,total:2,succeeded:1,failed:0,unknown:0,cancelled:1} });
const batch={ref:'account_batch:synthetic-opaque-batch',id:'synthetic-opaque-batch',domain:'accounts',kind:'conversion',status:'completed',active:false,
  object:{id:'',label:'合成转换上传批次'},source:'manual',summary:'已结束，部分上传结果待核对',needs_attention:true,outcome_unknown:true,
  allowed_actions:['view'],href:'#tasks/account_batch%3Asynthetic-opaque-batch',progress:{completed:75,total:75,succeeded:25,failed:25,unknown:25}};
const report = { environment: 'isolated synthetic fixture; no upstream or real credentials', records: records.length, checks: [], layouts: [], screenshots: [] };
const wait = ms => new Promise(resolve => setTimeout(resolve, ms));
async function main() {
  fs.mkdirSync(out, { recursive:true });
  const fixture = spawn(process.execPath, [path.join(__dirname,'login_ui_fixture.cjs')], {stdio:['ignore','pipe','inherit']});
  let browser;
  try {
    const [line] = await once(createInterface({input:fixture.stdout}), 'line');
    const { url,management_key:key } = JSON.parse(line); const origin = new URL(url).origin;
    assert.notEqual(new URL(url).port,'8318'); assert.notEqual(new URL(url).port,'8317');
    browser = await chromium.launch({headless:true,executablePath:process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'});
    const context = await browser.newContext({viewport:{width:1440,height:900},reducedMotion:'reduce',timezoneId:'Asia/Shanghai'});
    const reads=[], writes=[], errors=[]; let failTasks=false, holdTasks=null, taskRequests=0;
    await context.route('**/*', async route => {
      const request=route.request(), u=new URL(request.url()); assert.equal(u.origin,origin);
      if(u.pathname.includes('/v0/management/')) {
        if(request.method()==='GET') reads.push({path:u.pathname,query:u.search});
        else writes.push({method:request.method(),path:u.pathname});
      }
      if(u.pathname.endsWith('/tasks') || u.pathname.endsWith('/tasks/detail')) {
        taskRequests++; assert.equal(request.method(),'GET'); assert.equal(request.headers().authorization,'Bearer '+key);
        if(holdTasks) await holdTasks;
        if(failTasks) return route.fulfill({status:503,json:{code:'storage_unavailable',source:'task_query',error:'synthetic temporary failure'}});
        if(u.pathname.endsWith('/detail')) {
          if (u.searchParams.get('ref') === 'account_batch:inspection-results') {
            return route.fulfill({json:{ref:'account_batch:inspection-results',id:'inspection-results',kind:'inspection',domain:'accounts',status:'completed',
              object:{label:'合成只读巡检'},progress:{completed:2,total:2,succeeded:1,failed:1},needs_attention:true,summary:'已处理 2 / 2 项，1 项失败',
              result_page:{items:[{index:0,status:'succeeded'},{index:1,status:'failed',code:'host_read_failed'}],offset:0,limit:30,total:2}}});
          }
          if(u.searchParams.get('ref')===batch.ref){
            const offset=Number(u.searchParams.get('result_offset')||0),limit=Number(u.searchParams.get('result_limit')||50);
            assert(limit<=30);const results=Array.from({length:75},(_,index)=>({index,status:index===0?'existing':['uploaded','failed','uncertain'][index%3],...(index%3===0?{enabled:true}:{code:index%3===1?'synthetic_rejected':'synthetic_outcome_unknown'})}));
            return route.fulfill({json:{...batch,result_page:{items:results.slice(offset,offset+limit),offset,limit,total:75,has_more:offset+limit<75,next_offset:offset+limit<75?offset+limit:undefined}}});
          }
          const record=records.find(row=>row.ref===u.searchParams.get('ref'));
          return route.fulfill({status:record?200:404,json:record||{code:'not_found'}});
        }
        let rows=records.filter(row=>(!u.searchParams.get('domain')||row.domain===u.searchParams.get('domain'))&&
          (!u.searchParams.get('kind')||row.kind===u.searchParams.get('kind'))&&(!u.searchParams.get('source')||row.source===u.searchParams.get('source'))&&
          (!u.searchParams.get('q')||row.object.label.includes(u.searchParams.get('q')))&&
          (!u.searchParams.get('state')|| (u.searchParams.get('state')==='active'?row.active:u.searchParams.get('state')==='attention'?row.needs_attention:!row.active)));
        const offset=Number(u.searchParams.get('cursor')||0), limit=Number(u.searchParams.get('limit')||30);
        assert(limit<=30,'Browser requests a bounded task page');
        const page=rows.slice(offset,offset+limit),has_more=offset+limit<rows.length;
        return route.fulfill({json:{items:page,has_more,next_cursor:has_more?String(offset+limit):'',counts:{active:rows.filter(r=>r.active).length,attention:rows.filter(r=>r.needs_attention).length,total:rows.length},partial:false}});
      }
      if(u.pathname.endsWith('/runs/detail')&&u.searchParams.get('id')==='fixture-run-complete') {
        const data=await(await route.fetch()).json();
        data.config.expected_object_type='oauth';data.config.expected_auth_index='quality-fixture-primary';
        data.config.question_id='custom';data.config.question={id:'custom',kind:'custom',title:'原任务短算术题',prompt:'37 × 43 = ?'};
        data.config.prompt='37 × 43 = ?';data.config.samples=1;
        data.samples=data.samples.slice(0,1).map(sample=>({...sample,execution_status:'failed',error:'synthetic upstream HTTP 500',output:'',quality_verdict:'unknown'}));
        return route.fulfill({json:data});
      }
      if(u.pathname.endsWith('/login/accounts')) return route.fulfill({json:{items:[]}});
      return route.continue();
    });
    const page=await context.newPage(); page.on('pageerror',e=>errors.push(e.message));
    await page.goto(origin); await page.click('#login-connect'); await page.fill('#management-key',key); await page.click('#connection-form button[type=submit]');
    await page.waitForSelector('#account-import-open:enabled');
    assert.match(await page.locator('#account-empty').innerText(),/CPA 已有凭证和供应商可直接/);
    const beforeTasks=reads.length,start=performance.now();await page.evaluate(()=>{location.hash='#tasks';});await page.waitForSelector('.task-row');
    report.first_task_content_ms=Math.round(performance.now()-start); report.task_entry_requests=reads.slice(beforeTasks);
    assert.equal(await page.locator('.task-row').count(),30);assert.match(await page.locator('#tasks-counts').innerText(),/共 231 条/);
    assert.deepEqual(report.task_entry_requests.map(r=>r.path.split('/').at(-1)),['tasks']);
    const cancelled = page.locator('[data-key="' + records[2].ref + '"]');
    assert.match(await cancelled.innerText(), /已结束 2 \/ 2 · 已取消 1/);
    assert.doesNotMatch(await cancelled.innerText(), /失败/);
    await cancelled.locator('.task-title').click();
    await page.locator('#tasks-detail-content').filter({hasText:'已结束 2 / 2 · 已取消 1'}).waitFor();
    await page.locator('.task-back').click();
    await cancelled.waitFor();
    report.checks.push('List and detail display one cancelled sample separately from the other completed sample.');
    const seen=new Set();
    for(let i=0;i<8;i++){
      for(const ref of await page.locator('.task-row').evaluateAll(nodes=>nodes.map(n=>n.dataset.key))){assert(!seen.has(ref));seen.add(ref);}
      if(i<7){await page.click('#tasks-next');await page.locator('#tasks-page').filter({hasText:`第 ${i+2} 页`}).waitFor();await page.waitForFunction(()=>!document.querySelector('#tasks-list').getAttribute('aria-busy')||document.querySelector('#tasks-list').getAttribute('aria-busy')==='false');}
    }
    assert.equal(seen.size,231);assert(await page.locator('#tasks-next').isDisabled());
    report.checks.push('231 tasks discovered through eight bounded pages without duplicates or downloading answers');
    await page.selectOption('#tasks-domain','accounts');await page.locator('#tasks-counts').filter({hasText:'共 1 条'}).waitFor();
    await page.locator('.task-title').click();await page.locator('#tasks-detail-content').filter({hasText:'合成登录任务'}).waitFor();
    await page.getByRole('link',{name:'查看原任务与结果'}).click();await page.waitForSelector('#login-history-dialog[open]');
    await page.locator('#login-job-detail').filter({hasText:'登录'}).waitFor();
    await page.keyboard.press('Escape');
    await page.evaluate(()=>{location.hash='#tasks';});await page.selectOption('#tasks-domain','');await page.locator('#tasks-counts').filter({hasText:'共 231 条'}).waitFor();
    await page.selectOption('#tasks-state','active');await page.locator('#tasks-counts').filter({hasText:'共 1 条'}).waitFor();
    await page.selectOption('#tasks-state','');await page.locator('#tasks-counts').filter({hasText:'共 231 条'}).waitFor();
    await page.fill('#tasks-search','合成对象 229');await page.locator('#tasks-counts').filter({hasText:'共 1 条'}).waitFor();
    await page.fill('#tasks-search','');await page.locator('#tasks-counts').filter({hasText:'共 231 条'}).waitFor();
    report.checks.push('Server-side workspaces/status/search filters and original account detail deep link');
    const content=await page.locator('#tasks-list').innerText(); failTasks=true;await page.click('#tasks-refresh');
    await page.locator('#tasks-read-note').filter({hasText:'任务读取失败'}).waitFor();assert.equal(await page.locator('#tasks-list').innerText(),content);failTasks=false;
    await page.click('#tasks-refresh');await page.locator('#tasks-read-note').filter({hasText:'更新于'}).waitFor();
    failTasks=true;await page.locator('.task-title').first().click();
    await page.locator('#tasks-read-note').filter({hasText:'任务读取失败'}).waitFor();
    assert.doesNotMatch(await page.locator('#tasks-read-note').innerText(),/保留上次/);
    assert(await page.locator('.task-detail-heading').count()===0);failTasks=false;
    await page.click('#tasks-refresh');await page.waitForSelector('.task-detail-heading');
    await page.getByRole('link',{name:'返回后台任务',exact:false}).click();await page.locator('.task-row').first().waitFor();
    await page.evaluate(()=>{Object.defineProperty(document,'hidden',{configurable:true,value:true});document.dispatchEvent(new Event('visibilitychange'));});
    const hiddenReads=taskRequests;await wait(4500);assert.equal(taskRequests,hiddenReads);
    await page.evaluate(()=>{Object.defineProperty(document,'hidden',{configurable:true,value:false});document.dispatchEvent(new Event('visibilitychange'));});
    await wait(150); assert(taskRequests<=hiddenReads+1);
    report.checks.push('Partial read failure preserves last valid page; hidden page starts zero task polls and return merges one refresh');
    for(const theme of ['light','white','dark']){
      await page.selectOption('#theme-toggle',theme);
      for(const [width,height] of [[1440,900],[1064,650],[768,900],[390,844],[320,640]]){
        await page.setViewportSize({width,height});await wait(70);
        const layout=await page.evaluate(()=>({width:innerWidth,documentWidth:document.documentElement.scrollWidth,taskRows:document.querySelectorAll('.task-row').length}));
        assert(layout.documentWidth<=layout.width+1,`${theme} ${width} fits`);report.layouts.push({theme,width,height,...layout});
        if(width===1440||width===390||width===320){const name=`tasks-${theme}-${width}.png`;await page.screenshot({path:path.join(out,name),fullPage:false});report.screenshots.push(name);}
      }
    }
    await page.setViewportSize({width:1440,height:900});await page.selectOption('#theme-toggle','light');
    await page.locator('.task-title').first().click();await page.waitForSelector('.task-detail-heading');
    await page.locator('.task-related summary').click();assert.equal(await page.getByRole('link',{name:'查看执行记录 1'}).getAttribute('href'),'#tasks/quality_run%3Asynthetic-1');
    await page.getByRole('link',{name:'查看原任务与结果'}).click();await page.waitForSelector('#run-content:not(.hidden)');
    await page.locator('#run-meta').filter({hasText:'1 项失败'}).waitFor();
    assert.equal(await page.locator('#manual-setup h2').innerText(),'新测试草稿');
    assert.notEqual(await page.locator('#prompt').inputValue(),'37 × 43 = ?');
    const writesBeforeDraft=writes.length;await page.click('#run-load-config');
    await page.waitForFunction(()=>document.querySelector('#prompt').value==='37 × 43 = ?');
    assert.equal(writes.length,writesBeforeDraft);assert.match(await page.locator('#manual-draft-source').innerText(),/已载入/);
    await page.locator('#run-frozen').focus();await page.keyboard.press('Enter');await page.waitForSelector('#run-config-dialog[open]');
    await page.locator('.answer-test-prompt > summary').click();assert.match(await page.locator('#run-frozen-data').innerText(),/37 × 43/);
    for(const [width,height] of [[1440,650],[390,600],[320,480]]){
      await page.setViewportSize({width,height});await wait(40);
      const box=await page.locator('#run-config-dialog').boundingBox(),close=await page.locator('#run-config-done').boundingBox();
      assert(box.x>=0&&box.y>=0&&box.x+box.width<=width+1&&close.y+close.height<=height);
      const name=`frozen-config-${width}.png`;await page.screenshot({path:path.join(out,name)});report.screenshots.push(name);
    }
    await page.keyboard.press('Escape');await page.waitForSelector('#run-config-dialog',{state:'hidden'});
    await page.waitForFunction(()=>document.querySelector('#run-frozen')===document.activeElement);
    await page.setViewportSize({width:1440,height:900});await page.reload();await page.waitForSelector('#run-content:not(.hidden)');
    assert.match(await page.locator('#run-meta').innerText(),/1 项失败/);assert.equal(writes.length,writesBeforeDraft);
    const afterLeave=taskRequests;await wait(4500);assert.equal(taskRequests,afterLeave);
    report.checks.push('Immutable failed original result survives direct reload; loading its configuration only edits memory; configuration modal fits short/mobile view and Escape returns focus; other workspace makes zero task reads');
    const isolatedPage=await context.newPage();isolatedPage.on('pageerror',e=>errors.push(e.message));await isolatedPage.goto(origin+'/#tasks/quality_run%3Asynthetic-229');
    await isolatedPage.waitForSelector('.task-detail-heading');assert.match(await isolatedPage.locator('.task-detail-heading').innerText(),/229/);assert.equal(writes.length,writesBeforeDraft);
    await isolatedPage.close();report.checks.push('New tab discovers original task by server reference without sessionStorage or business POST');
    await page.goto(origin+'/#tasks/'+encodeURIComponent(batch.ref));
    await page.locator('.task-batch-results tbody tr').first().waitFor();assert.equal(await page.locator('.task-batch-results tbody tr').count(),30);
    assert.match(await page.locator('.task-batch-results').innerText(),/已存在（已核实）.*失败.*结果待核对.*已上传/s);
    assert.doesNotMatch(await page.locator('.task-batch-results tbody tr').first().innerText(),/状态待核对/);
    await page.getByRole('button',{name:'下一页结果'}).click();await page.locator('.task-batch-results nav').filter({hasText:'第 31–60 项 / 75'}).waitFor();
    await page.getByRole('button',{name:'下一页结果'}).click();await page.locator('.task-batch-results nav').filter({hasText:'第 61–75 项 / 75'}).waitFor();
    assert.equal(await page.locator('.task-batch-results tbody tr').count(),15);assert(await page.getByRole('button',{name:'下一页结果'}).isDisabled());
    await page.setViewportSize({width:390,height:844});
    assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1));
    await page.screenshot({path:path.join(out,'batch-results-390.png'),fullPage:true});report.screenshots.push('batch-results-390.png');
    report.checks.push('Fresh-tab batch reference exposes 75 persisted outcomes in three bounded GET pages, unknown result warning, no mutation key or cancel action');
    assert(await page.getByRole('columnheader',{name:'已知启用状态'}).isVisible());
    await page.goto(origin+'/#tasks/'+encodeURIComponent('account_batch:inspection-results'));
    await page.locator('.task-batch-results tbody tr').filter({hasText:'host_read_failed'}).waitFor();
    assert.match(await page.locator('.task-batch-results').innerText(),/执行成功.*失败/s);
    assert.equal(await page.getByRole('columnheader',{name:'已知启用状态'}).count(),0,
      'Read-only inspections do not claim to have enabled or disabled a credential');
    assert.equal(await page.locator('#tasks-detail-content [data-key=unknown]').count(),0);
    report.checks.push('Inspection displays each read result and diagnostic without upload-only enablement or unknown-write warning');
    await page.goto(origin+'/embedded.html');
    const frame=page.frameLocator('#fixture-plugin');
    await frame.locator('#account-import-open:enabled').waitFor();await frame.locator('html').evaluate(()=>{location.hash='#tasks';});await frame.locator('.task-row').first().waitFor();
    await page.setViewportSize({width:1064,height:650});
    await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))));
    const iframeLayout=await frame.locator('html').evaluate(n=>({width:innerWidth,documentWidth:n.scrollWidth}));
    assert(iframeLayout.documentWidth<=iframeLayout.width+1);report.layouts.push({context:'synthetic CPA iframe',...iframeLayout});
    await page.screenshot({path:path.join(out,'tasks-iframe-1064.png')});report.screenshots.push('tasks-iframe-1064.png');
    await page.locator('#fixture-plugin').evaluate(n=>n.style.display='none');await wait(100);
    await frame.locator('html').evaluate(()=>{location.hash='#manual?run=fixture-run-complete';});await wait(100);
    await page.locator('#fixture-plugin').evaluate(n=>n.style.display='block');
    await frame.locator('#run-meta').filter({hasText:'1 项失败'}).waitFor();
    report.checks.push('A domain deep link selected while its iframe is hidden opens the original result after visibility returns');
    await page.goto(origin+'/#tasks');await page.locator('.task-row').first().waitFor();
    await page.setViewportSize({width:1280,height:900});
    await page.evaluate(()=>document.documentElement.style.zoom='2');
    const zoom=await page.evaluate(()=>({width:innerWidth,documentWidth:document.documentElement.scrollWidth}));
    assert(zoom.documentWidth<=zoom.width+1);report.layouts.push({context:'CSS zoom 200% (native browser zoom not automated)',...zoom});
    await page.screenshot({path:path.join(out,'tasks-zoom-200.png')});report.screenshots.push('tasks-zoom-200.png');
    await page.evaluate(()=>document.documentElement.style.zoom='');
    const contrast=[];
    for(const theme of ['light','white','dark']){
      await page.selectOption('#theme-toggle',theme);
      contrast.push(...await page.evaluate(theme=>{
        const rgb=text=>text.match(/[\d.]+/g).slice(0,3).map(value=>Number(value)*(text.startsWith('color(')?255:1));
        const luminance=c=>c.map(v=>{v/=255;return v<=0.04045?v/12.92:((v+0.055)/1.055)**2.4;}).reduce((sum,v,i)=>sum+v*[.2126,.7152,.0722][i],0);
        const rows=[];
        for(const selector of ['.task-title','.task-state.attention','.task-row-summary','.task-row-meta']){
          const node=document.querySelector(selector),fg=rgb(getComputedStyle(node).color),bg=rgb(getComputedStyle(document.querySelector('.tasks-list')).backgroundColor);
          const a=luminance(fg),b=luminance(bg);rows.push({theme,selector,ratio:Number(((Math.max(a,b)+.05)/(Math.min(a,b)+.05)).toFixed(2))});
        }return rows;
      },theme));
    }
    assert(contrast.every(item=>item.ratio>=4.5),JSON.stringify(contrast));report.contrast=contrast;
    report.checks.push('Synthetic CPA iframe, 200% CSS zoom and task text WCAG AA contrast in all three themes');
    report.writes=writes;assert.deepEqual(writes,[]);assert.deepEqual(errors,[]);
    report.total_task_reads=taskRequests;
    fs.writeFileSync(path.join(out,'report.json'),JSON.stringify(report,null,2)+'\n');
    console.log(JSON.stringify({passed:true,checks:report.checks.length,layouts:report.layouts.length,first_task_content_ms:report.first_task_content_ms,report:path.join(out,'report.json')}));
  } finally {await browser?.close();fixture.kill('SIGTERM');}
}
main().catch(error=>{console.error(error);process.exitCode=1;});
